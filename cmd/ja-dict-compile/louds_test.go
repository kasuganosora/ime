package main

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kasuganosora/ime/core/ja"
)

func writeTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// packLouds writes an MSB-first bit stream into little-endian UInt64 words,
// padding the final word with one bits like the azooKey builder.
func packLouds(bits string) []byte {
	words := (len(bits) + 63) / 64
	out := make([]byte, words*8)
	for wi := 0; wi < words; wi++ {
		var word uint64
		for j := 0; j < 64; j++ {
			idx := wi*64 + j
			word <<= 1
			if idx >= len(bits) || bits[idx] == '1' {
				word |= 1
			}
		}
		binary.LittleEndian.PutUint64(out[wi*8:wi*8+8], word)
	}
	return out
}

func syntheticGroup(lid, rid uint16, score float32, ruby string, words ...string) []byte {
	m := len(words)
	b := make([]byte, 2+10*m)
	binary.LittleEndian.PutUint16(b[0:2], uint16(m))
	for i := range words {
		rec := b[2+10*i : 2+10*(i+1)]
		binary.LittleEndian.PutUint16(rec[0:2], lid)
		binary.LittleEndian.PutUint16(rec[2:4], rid)
		binary.LittleEndian.PutUint16(rec[4:6], 0)
		binary.LittleEndian.PutUint32(rec[6:10], math.Float32bits(score))
	}
	b = append(b, ruby...)
	for _, word := range words {
		b = append(b, '\t')
		b = append(b, word...)
	}
	return b
}

func syntheticLoudsTxt3(slots map[int][]byte) []byte {
	n := azooKeyEntriesPerShard
	header := 2 + 4*n
	total := header
	for i := 0; i < n; i++ {
		total += len(slots[i])
	}
	out := make([]byte, total)
	binary.LittleEndian.PutUint16(out[0:2], uint16(n))
	off := header
	for i := 0; i < n; i++ {
		binary.LittleEndian.PutUint32(out[2+4*i:2+4*(i+1)], uint32(off))
		copy(out[off:], slots[i])
		off += len(slots[i])
	}
	return out
}

func syntheticSlotA() []byte  { return syntheticGroup(0, 0, -10, "あ", "亜") }
func syntheticSlotAI() []byte { return syntheticGroup(0, 0, -20, "あい", "愛") }

// writeSyntheticTrie builds a trie with あ at node 2 and あい at node 3. The
// LOUDS bit stream is 10 (root marker) + 10 (node 1 has one child) + 10
// (node 2 has one child) + 0 (node 3 is a leaf).
func writeSyntheticTrie(t *testing.T, dir string) {
	t.Helper()
	writeTestFile(t, filepath.Join(dir, "charID.chid"), []byte("あい"))
	writeTestFile(t, filepath.Join(dir, "[3042].louds"), packLouds("1010100"))
	writeTestFile(t, filepath.Join(dir, "[3042].loudschars2"), []byte{0, 0, 0, 1})
	writeTestFile(t, filepath.Join(dir, "[3042]0.loudstxt3"), syntheticLoudsTxt3(map[int][]byte{
		2: syntheticSlotA(),
		3: syntheticSlotAI(),
	}))
}

func TestValidateAzooKeyTrieSynthetic(t *testing.T) {
	dir := t.TempDir()
	writeSyntheticTrie(t, dir)
	st, err := validateAzooKeyTrie(dir)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	want := trieStats{
		CharIDs: 2, TrieShards: 1, LoudsTxtShards: 1, TrieNodes: 3,
		ShardSlots: 2048, NonEmptyGroups: 2, Records: 2, EmptySlots: 2046,
	}
	if st != want {
		t.Fatalf("stats = %+v, want %+v", st, want)
	}
	tokens, ls, err := parseAzooKeyLouds(dir, 1, 1, 500)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(tokens) != 2 {
		t.Fatalf("parsed %d tokens, want 2", len(tokens))
	}
	if ls.Files != st.LoudsTxtShards || ls.GroupsTotal != st.ShardSlots ||
		ls.GroupsNonEmpty != st.NonEmptyGroups || ls.RawRecords != st.Records {
		t.Fatalf("trie/loudstxt3 stats disagree: %+v vs %+v", ls, st)
	}
}

func TestValidateAzooKeyTrieRejectsCorruption(t *testing.T) {
	shardPath := func(dir string) string {
		return filepath.Join(dir, "[3042]0.loudstxt3")
	}
	t.Run("wrong slot", func(t *testing.T) {
		dir := t.TempDir()
		writeSyntheticTrie(t, dir)
		writeTestFile(t, shardPath(dir), syntheticLoudsTxt3(map[int][]byte{
			4: syntheticSlotA(),
			3: syntheticSlotAI(),
		}))
		_, err := validateAzooKeyTrie(dir)
		if err == nil || !strings.Contains(err.Error(), "want 4") {
			t.Fatalf("wrong-slot error = %v", err)
		}
	})
	t.Run("bad padding", func(t *testing.T) {
		dir := t.TempDir()
		writeSyntheticTrie(t, dir)
		path := filepath.Join(dir, "[3042].louds")
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		b[0] &^= 1 // the lowest bit is the final one-padded bit
		writeTestFile(t, path, b)
		_, err = validateAzooKeyTrie(dir)
		if err == nil || !strings.Contains(err.Error(), "padding") {
			t.Fatalf("padding error = %v", err)
		}
	})
	t.Run("missing chars table", func(t *testing.T) {
		dir := t.TempDir()
		writeSyntheticTrie(t, dir)
		if err := os.Remove(filepath.Join(dir, "[3042].loudschars2")); err != nil {
			t.Fatal(err)
		}
		_, err := validateAzooKeyTrie(dir)
		if err == nil || !strings.Contains(err.Error(), "loudschars2") {
			t.Fatalf("missing chars error = %v", err)
		}
	})
	t.Run("bad root sentinels", func(t *testing.T) {
		dir := t.TempDir()
		writeSyntheticTrie(t, dir)
		writeTestFile(t, filepath.Join(dir, "[3042].loudschars2"), []byte{0, 1, 0, 1})
		_, err := validateAzooKeyTrie(dir)
		if err == nil || !strings.Contains(err.Error(), "sentinels") {
			t.Fatalf("root-sentinel error = %v", err)
		}
	})
	t.Run("node char id out of range", func(t *testing.T) {
		dir := t.TempDir()
		writeSyntheticTrie(t, dir)
		writeTestFile(t, filepath.Join(dir, "[3042].loudschars2"), []byte{0, 0, 0, 5})
		_, err := validateAzooKeyTrie(dir)
		if err == nil || !strings.Contains(err.Error(), "outside table") {
			t.Fatalf("char-id range error = %v", err)
		}
	})
	t.Run("duplicate char id", func(t *testing.T) {
		dir := t.TempDir()
		writeSyntheticTrie(t, dir)
		writeTestFile(t, filepath.Join(dir, "charID.chid"), []byte("ああ"))
		_, err := validateAzooKeyTrie(dir)
		if err == nil || !strings.Contains(err.Error(), "duplicate character") {
			t.Fatalf("duplicate-charID error = %v", err)
		}
	})
	t.Run("offset below header", func(t *testing.T) {
		dir := t.TempDir()
		writeSyntheticTrie(t, dir)
		b, err := os.ReadFile(shardPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		binary.LittleEndian.PutUint32(b[2:6], 0)
		writeTestFile(t, shardPath(dir), b)
		_, err = validateAzooKeyTrie(dir)
		if err == nil || !strings.Contains(err.Error(), "out of range") {
			t.Fatalf("offset error = %v", err)
		}
	})
	t.Run("offset decreases", func(t *testing.T) {
		dir := t.TempDir()
		writeSyntheticTrie(t, dir)
		b, err := os.ReadFile(shardPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		off3 := binary.LittleEndian.Uint32(b[2+4*3 : 2+4*4])
		binary.LittleEndian.PutUint32(b[2+4*5:2+4*6], off3-1)
		writeTestFile(t, shardPath(dir), b)
		_, err = validateAzooKeyTrie(dir)
		if err == nil || !strings.Contains(err.Error(), "decrease") {
			t.Fatalf("decreasing-offset error = %v", err)
		}
	})
	t.Run("unreachable ruby", func(t *testing.T) {
		dir := t.TempDir()
		writeSyntheticTrie(t, dir)
		writeTestFile(t, shardPath(dir), syntheticLoudsTxt3(map[int][]byte{
			2: syntheticGroup(0, 0, -10, "い", "伊"),
			3: syntheticSlotAI(),
		}))
		_, err := validateAzooKeyTrie(dir)
		if err == nil || !strings.Contains(err.Error(), "unreachable") {
			t.Fatalf("unreachable-ruby error = %v", err)
		}
	})
	t.Run("unmapped ruby rune", func(t *testing.T) {
		dir := t.TempDir()
		writeSyntheticTrie(t, dir)
		writeTestFile(t, shardPath(dir), syntheticLoudsTxt3(map[int][]byte{
			2: syntheticGroup(0, 0, -10, "あX", "亜"),
			3: syntheticSlotAI(),
		}))
		_, err := validateAzooKeyTrie(dir)
		if err == nil || !strings.Contains(err.Error(), "unmapped character") {
			t.Fatalf("unmapped-ruby error = %v", err)
		}
	})
	t.Run("identifier mismatch", func(t *testing.T) {
		dir := t.TempDir()
		writeSyntheticTrie(t, dir)
		for _, name := range []string{"[3042].louds", "[3042].loudschars2", "[3042]0.loudstxt3"} {
			if err := os.Rename(filepath.Join(dir, name), filepath.Join(dir, strings.Replace(name, "[3042]", "[3043]", 1))); err != nil {
				t.Fatal(err)
			}
		}
		_, err := validateAzooKeyTrie(dir)
		if err == nil || !strings.Contains(err.Error(), "file belongs to") {
			t.Fatalf("identifier error = %v", err)
		}
	})
}

func TestEscapedIdentifierForFirstRune(t *testing.T) {
	for _, tc := range []struct {
		r    rune
		want string
	}{
		{'あ', "[3042]"},
		{'ア', "[30A2]"},
		{'😀', "[D83D_DE00]"},
		{0, "[0000]"},
	} {
		if got := escapedIdentifierForFirstRune(tc.r); got != tc.want {
			t.Errorf("escapedIdentifierForFirstRune(%U) = %q, want %q", tc.r, got, tc.want)
		}
	}
}

func writeSyntheticCompileRoot(t *testing.T) (root, out string) {
	t.Helper()
	root = t.TempDir()
	writeTestFile(t, filepath.Join(root, "LICENSE"), []byte("synthetic test license"))
	writeSyntheticTrie(t, filepath.Join(root, "Dictionary", "louds"))
	cell := make([]byte, 16)
	binary.LittleEndian.PutUint32(cell[0:4], 0xFFFFFFFF) // default key -1
	binary.LittleEndian.PutUint32(cell[4:8], math.Float32bits(-10))
	// The azooKey builder manifest fixes EOS at left class 1316, so the
	// synthetic matrix needs that column to pass manifest validation.
	binary.LittleEndian.PutUint32(cell[8:12], 1316) // left connection id
	binary.LittleEndian.PutUint32(cell[12:16], math.Float32bits(-20))
	writeTestFile(t, filepath.Join(root, "Dictionary", "cb", "0.binary"), cell)
	return root, t.TempDir()
}

func syntheticCompileConfig(input, out string) config {
	return config{
		source: "azookey", input: input, out: out,
		packID:        "sora-ja-synthetic-test",
		sourceVersion: "synthetic-v1",
		archiveSHA256: strings.Repeat("a", 64),
		scale:         500,
	}
}

func TestCompileAzooKeyRequiresValidTrie(t *testing.T) {
	root, out := writeSyntheticCompileRoot(t)
	if err := compileAzooKey(syntheticCompileConfig(root, out), &bytes.Buffer{}); err != nil {
		t.Fatalf("compile synthetic pack: %v", err)
	}
	m, err := ja.ReadManifest(filepath.Join(out, "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if err := m.VerifyFiles(out); err != nil {
		t.Fatalf("verify pack files: %v", err)
	}
	d := m.Decoder
	if d.BaseEdgePenalty != 0 || d.RuneLengthPenalty != 0 ||
		d.UnlistedFixed != aUnlistedFixed || d.UnlistedPerRune != aUnlistedPerRune ||
		d.ConnUnlistedCost != 5000 || d.MaxSegmentRunes != 24 ||
		d.MaxFallbackRunes != aMaxFallbackRunes || d.MaxCandidates != 32 ||
		d.BOSRid != 0 || d.UseEOS || d.EOSLid != 1316 || !d.Calibrated {
		t.Errorf("A decoder profile changed unexpectedly: %+v", d)
	}
	for _, key := range []string{
		"trie_char_ids", "trie_shards", "trie_loudstxt3_shards", "trie_nodes",
		"trie_shard_slots", "trie_non_empty_groups", "trie_records", "trie_empty_slots",
	} {
		if _, ok := m.BuildStats[key]; !ok {
			t.Errorf("manifest missing build stat %q", key)
		}
	}
	if got := m.BuildStats["trie_shard_slots"]; got != float64(2048) {
		t.Errorf("trie_shard_slots = %v, want 2048", got)
	}
	if got := m.BuildStats["trie_non_empty_groups"]; got != float64(2) {
		t.Errorf("trie_non_empty_groups = %v, want 2", got)
	}

	// A shard whose padding is corrupted must fail validation before any
	// output pack is produced.
	loudsPath := filepath.Join(root, "Dictionary", "louds", "[3042].louds")
	b, err := os.ReadFile(loudsPath)
	if err != nil {
		t.Fatal(err)
	}
	b[0] &^= 1
	writeTestFile(t, loudsPath, b)
	badOut := t.TempDir()
	err = compileAzooKey(syntheticCompileConfig(root, badOut), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "validate azooKey trie") {
		t.Fatalf("compile accepted corrupted trie: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(badOut, "manifest.json")); !os.IsNotExist(statErr) {
		t.Fatalf("corrupted trie still wrote a manifest: %v", statErr)
	}
}

func TestValidateAzooKeyTrieRejectsMissingTrailingShard(t *testing.T) {
	// Build a valid 2048-node chain trie (nodes 1..2048 -> requires 2 shards:
	// shard 0 covering 0..2047 and shard 1 covering 2048..4095).
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "charID.chid"), []byte("あい"))
	const nodes = azooKeyEntriesPerShard // 2048
	bits := "10" + strings.Repeat("10", nodes-1) + "0"
	chars := make([]byte, nodes+1) // sentinel 0 + root 0 + 2047 edges of charID 0 ('あ')
	writeTestFile(t, filepath.Join(dir, "[3042].louds"), packLouds(bits))
	writeTestFile(t, filepath.Join(dir, "[3042].loudschars2"), chars)
	writeTestFile(t, filepath.Join(dir, "[3042]0.loudstxt3"), syntheticLoudsTxt3(map[int][]byte{
		2: syntheticSlotA(),
	}))

	// Missing shard 1 must be rejected.
	if _, err := validateAzooKeyTrie(dir); err == nil || !strings.Contains(err.Error(), ".loudstxt3 shards") {
		t.Fatalf("missing trailing shard error = %v", err)
	}

	// Adding shard 1 satisfies the expected shard count.
	writeTestFile(t, filepath.Join(dir, "[3042]1.loudstxt3"), syntheticLoudsTxt3(nil))
	st, err := validateAzooKeyTrie(dir)
	if err != nil {
		t.Fatalf("complete two-shard trie rejected: %v", err)
	}
	if st.LoudsTxtShards != 2 || st.TrieNodes != nodes {
		t.Fatalf("two-shard stats = %+v", st)
	}
}

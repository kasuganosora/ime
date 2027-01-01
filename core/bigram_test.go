package imecore

import (
	"cmp"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func loadBigramForTest(t *testing.T) *Bigram {
	t.Helper()
	path := filepath.Join("..", "dicts", "imecore_bigram.bin")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("bigram file not available: %v", err)
	}
	b, err := LoadBigram(path)
	if err != nil {
		t.Fatalf("LoadBigram(%s) failed: %v", path, err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func buildTestIMCBv2(words []string, edges [][3]int) []byte {
	maxID := len(words)
	adj := make([][][2]int, maxID+1)
	minCost := 400
	for _, e := range edges {
		adj[e[0]] = append(adj[e[0]], [2]int{e[1], e[2]})
		if e[2] < minCost {
			minCost = e[2]
		}
	}
	offsets := make([]uint32, maxID+2)
	var flatEntries []byte
	cur := uint32(0)
	for pid := 0; pid <= maxID; pid++ {
		offsets[pid] = cur
		row := adj[pid]
		slices.SortFunc(row, func(a, b [2]int) int { return cmp.Compare(a[0], b[0]) })
		for _, item := range row {
			flatEntries = binary.LittleEndian.AppendUint32(flatEntries, uint32(item[0]))
			flatEntries = binary.LittleEndian.AppendUint16(flatEntries, uint16(int16(item[1])))
			cur++
		}
	}
	offsets[maxID+1] = cur

	idWordOffs := make([]uint32, maxID+2)
	var wordBlob []byte
	type hItem struct {
		lo uint32
		id uint32
	}
	buckets := make([][]hItem, 65536)
	for i, w := range words {
		id := i + 1
		idWordOffs[id] = uint32(len(wordBlob))
		if w != "" {
			wordBlob = append(wordBlob, w...)
			h := fnv64aStr(w)
			buckets[h>>48] = append(buckets[h>>48], hItem{lo: uint32(h), id: uint32(id)})
		}
	}
	idWordOffs[maxID+1] = uint32(len(wordBlob))

	hashDir := make([]uint32, imcbHashDirLen)
	var hashEntries []byte
	hCur := uint32(0)
	for b := 0; b < 65536; b++ {
		hashDir[b] = hCur
		row := buckets[b]
		slices.SortFunc(row, func(a, z hItem) int {
			if a.lo != z.lo {
				return cmp.Compare(a.lo, z.lo)
			}
			return cmp.Compare(a.id, z.id)
		})
		for _, it := range row {
			hashEntries = binary.LittleEndian.AppendUint32(hashEntries, it.lo)
			hashEntries = binary.LittleEndian.AppendUint32(hashEntries, it.id)
			hCur++
		}
	}
	hashDir[65536] = hCur

	var out []byte
	out = append(out, []byte(imcbMagic)...)
	out = binary.LittleEndian.AppendUint32(out, imcbVersion2)
	out = binary.LittleEndian.AppendUint32(out, uint32(maxID))
	out = binary.LittleEndian.AppendUint32(out, cur)
	out = binary.LittleEndian.AppendUint16(out, 400)
	out = binary.LittleEndian.AppendUint16(out, uint16(int16(minCost)))
	out = binary.LittleEndian.AppendUint32(out, uint32(len(wordBlob)))
	for _, off := range offsets {
		out = binary.LittleEndian.AppendUint32(out, off)
	}
	out = append(out, flatEntries...)
	if pad := (4 - (len(flatEntries) % 4)) % 4; pad > 0 {
		out = append(out, make([]byte, pad)...)
	}
	for _, off := range idWordOffs {
		out = binary.LittleEndian.AppendUint32(out, off)
	}
	for _, d := range hashDir {
		out = binary.LittleEndian.AppendUint32(out, d)
	}
	out = append(out, hashEntries...)
	out = append(out, wordBlob...)
	return out
}

func TestBigramLoad(t *testing.T) {
	b := loadBigramForTest(t)
	if b.EntryCount < 1000000 {
		t.Errorf("EntryCount = %d, want >= 1000000", b.EntryCount)
	}
	if b.MaxScore() != 400 {
		t.Errorf("MaxScore() = %d, want 400", b.MaxScore())
	}
}

func TestBigramCostByIDMiss(t *testing.T) {
	b := loadBigramForTest(t)
	for _, p := range [][2]int{{1, 999999}, {0, 1}, {-1, 1}} {
		if _, ok := b.FindBigramByID(p[0], p[1]); ok {
			t.Errorf("FindBigramByID(%d,%d): expected miss", p[0], p[1])
		}
	}
	if got := b.BigramCostByID(1, 999999); got != DefaultBigramCost {
		t.Errorf("BigramCostByID miss = %v, want %v", got, DefaultBigramCost)
	}
}

func TestBigramCostString(t *testing.T) {
	b := loadBigramForTest(t)
	if !b.HasStaticVocab() {
		if got := b.BigramCost("你好", "吗"); got != DefaultBigramCost {
			t.Errorf("BigramCost unmapped = %v, want %v", got, DefaultBigramCost)
		}
	}
	if got := b.BigramCost("__nonexistent_word__", "吗"); got != DefaultBigramCost {
		t.Errorf("BigramCost unknown word = %v, want %v", got, DefaultBigramCost)
	}
}

func TestBigramV2ZeroCopyVocabForEachRightAndClose(t *testing.T) {
	words := []string{"今天", "天气", "很好", "深圳市"}
	edges := [][3]int{
		{1, 2, -120},
		{1, 3, 45},
		{2, 3, -80},
	}
	raw := buildTestIMCBv2(words, edges)
	dir := t.TempDir()
	p := filepath.Join(dir, "v2.bin")
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := LoadBigram(p)
	if err != nil {
		t.Fatalf("LoadBigram(v2): %v", err)
	}
	if !b.HasStaticVocab() {
		t.Fatal("expected HasStaticVocab() == true for IMCB v2")
	}
	for i, w := range words {
		wantID := i + 1
		if id, ok := b.WordID(w); !ok || id != wantID {
			t.Fatalf("WordID(%q) = (%d, %v), want (%d, true)", w, id, ok, wantID)
		}
		if gotW, ok := b.WordByID(wantID); !ok || gotW != w {
			t.Fatalf("WordByID(%d) = (%q, %v), want (%q, true)", wantID, gotW, ok, w)
		}
		// Redundant SetWordID matching static vocab must remain a zero-map no-op.
		b.SetWordID(w, wantID)
	}
	if b.dynWordID != nil || b.dynIDWord != nil {
		t.Fatal("expected dynWordID and dynIDWord to stay nil when SetWordID matches static IMCB v2 vocab")
	}
	if got := b.BigramCost("今天", "天气"); got != -120 {
		t.Fatalf("BigramCost(今天, 天气) = %v, want -120", got)
	}

	var seenIDs []int
	var seenCosts []float64
	b.ForEachRight(1, func(curID int, cost float64) bool {
		seenIDs = append(seenIDs, curID)
		seenCosts = append(seenCosts, cost)
		return true
	})
	if !slices.Equal(seenIDs, []int{2, 3}) || !slices.Equal(seenCosts, []float64{-120, 45}) {
		t.Fatalf("ForEachRight(1) = (%v, %v), want ([2 3], [-120 45])", seenIDs, seenCosts)
	}

	allocs := testing.AllocsPerRun(50, func() {
		_, _ = b.WordID("深圳市")
		_, _ = b.WordByID(2)
		_ = b.BigramCost("今天", "天气")
		b.ForEachRight(1, func(curID int, cost float64) bool { return true })
	})
	if allocs != 0 {
		t.Fatalf("IMCB v2 query allocs = %v, want 0", allocs)
	}

	// Idempotent Close() + post-close safety
	if err := b.Close(); err != nil {
		t.Fatalf("Close #1: %v", err)
	}
	if err := b.Close(); err != nil {
		t.Fatalf("Close #2: %v", err)
	}
	if _, ok := b.WordID("今天"); ok {
		t.Fatal("expected WordID miss after Close()")
	}
	if _, ok := b.WordByID(1); ok {
		t.Fatal("expected WordByID miss after Close()")
	}
	if _, ok := b.FindBigramByID(1, 2); ok {
		t.Fatal("expected FindBigramByID miss after Close()")
	}
}

func TestBigramLoadBadFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bad.bin")
	if err := os.WriteFile(p, []byte("NOPE"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadBigram(p); err == nil {
		t.Errorf("expected error for bad magic")
	}
	for _, buf := range [][]byte{nil, {}, []byte("IM"), []byte("IMCB")} {
		if _, err := ParseBigram(buf); err == nil {
			t.Errorf("ParseBigram(%q): expected error", buf)
		}
	}
	var nilB *Bigram
	if got := nilB.BigramCost("你", "好"); got != DefaultBigramCost {
		t.Errorf("nil BigramCost = %v, want %v", got, DefaultBigramCost)
	}
	if _, ok := nilB.FindBigramByID(1, 2); ok {
		t.Errorf("nil FindBigramByID: expected miss")
	}
	if err := nilB.Close(); err != nil {
		t.Errorf("nil Close() = %v, want nil", err)
	}
}

// Reviewed deletions leave empty IMCB v2 slots so surviving IMCD word IDs
// stay stable. A vacant slot must have neither incoming nor outgoing edges.
func checkBigramStaticVocab(t *testing.T, b *Bigram) {
	t.Helper()
	if !b.HasStaticVocab() {
		t.Fatal("expected IMCB v2 static vocabulary")
	}
	live := make([]bool, b.IDCount()+1)
	holes, edges := 0, 0
	for id := 1; id <= b.IDCount(); id++ {
		word, ok := b.WordByID(id)
		lo := binary.LittleEndian.Uint32(b.idWordOffsets[id*4:])
		hi := binary.LittleEndian.Uint32(b.idWordOffsets[(id+1)*4:])
		if hi < lo || uint64(hi) > uint64(len(b.vocabBlob)) {
			t.Fatalf("invalid vocabulary offsets at ID %d", id)
		}
		if lo == hi {
			if ok || word != "" {
				t.Fatalf("vacant ID %d resolves to %q", id, word)
			}
			holes++
			continue
		}
		if !ok || word == "" {
			t.Fatalf("nonempty ID %d did not resolve", id)
		}
		if got, found := b.WordID(word); !found || got != id {
			t.Fatalf("WordID(%q) = (%d, %v), want (%d, true)", word, got, found, id)
		}
		live[id] = true
	}
	for id := 1; id <= b.IDCount(); id++ {
		b.ForEachRight(id, func(next int, _ float64) bool {
			if !live[id] || next <= 0 || next >= len(live) || !live[next] {
				t.Fatalf("edge %d -> %d references a missing word", id, next)
			}
			edges++
			return true
		})
	}
	if edges != b.EntryCount || holes == b.IDCount() {
		t.Fatalf("invalid vocabulary or edge count: holes=%d, edges=%d, want %d", holes, edges, b.EntryCount)
	}
	t.Logf("verified %d IDs, %d empty slots and %d edges", b.IDCount(), holes, edges)
}

func TestBigramStaticVocabAndEdges(t *testing.T) {
	b := loadBigramForTest(t)
	if !b.HasStaticVocab() {
		t.Skip("requires IMCB v2")
	}
	checkBigramStaticVocab(t, b)
}

func TestBigramStagedV2FullParityAndZeroAlloc(t *testing.T) {
	v1Path := filepath.Join("..", "dicts", "imecore_bigram.bin")
	v2Path := "/tmp/perf-dicts/imecore_bigram.bin"
	if _, err := os.Stat(v1Path); err != nil {
		t.Skip("v1 bigram not present")
	}
	if _, err := os.Stat(v2Path); err != nil {
		t.Skip("staged v2 bigram not present")
	}
	b1, err := LoadBigram(v1Path)
	if err != nil {
		t.Fatalf("LoadBigram(v1): %v", err)
	}
	defer b1.Close()

	b2, err := LoadBigram(v2Path)
	if err != nil {
		t.Fatalf("LoadBigram(v2): %v", err)
	}
	defer b2.Close()

	if !b2.HasStaticVocab() {
		t.Fatal("staged IMCB v2 must have HasStaticVocab() == true")
	}
	if b1.IDCount() != b2.IDCount() || b1.EntryCount != b2.EntryCount {
		t.Fatalf("header count mismatch: v1=(%d,%d) v2=(%d,%d)", b1.IDCount(), b1.EntryCount, b2.IDCount(), b2.EntryCount)
	}
	checkBigramStaticVocab(t, b2)
	for id := 1; id <= b2.IDCount(); id++ {
		w, ok := b2.WordByID(id)
		if b1.HasStaticVocab() {
			if old, found := b1.WordByID(id); found != ok || old != w {
				t.Fatalf("vocabulary mismatch at ID %d: %q vs %q", id, old, w)
			}
		} else if !ok {
			t.Fatalf("missing ID %d in conversion from a dense v1 table", id)
		}
		var r1, r2 []int
		r1 = b1.RightValues(id)
		b2.ForEachRight(id, func(curID int, cost float64) bool {
			r2 = append(r2, curID)
			c1, ok1 := b1.FindBigramByID(id, curID)
			if !ok1 || c1 != cost {
				t.Fatalf("edge (%d -> %d) cost mismatch: v1=(%v,%v) v2=%v", id, curID, c1, ok1, cost)
			}
			return true
		})
		if !slices.Equal(r1, r2) {
			t.Fatalf("RightValues(%d) mismatch: len(v1)=%d len(v2)=%d", id, len(r1), len(r2))
		}
	}
	if b2.dynWordID != nil || b2.dynIDWord != nil {
		t.Fatal("expected zero Go maps allocated on IMCB v2")
	}
}


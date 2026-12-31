package jadict

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func sampleTokens() []Token {
	return []Token{
		{Reading: "にほんご", Surface: "日本語", Cost: 100, Lid: 0, Rid: 0, Kind: 0},
		{Reading: "ほん", Surface: "本", Cost: 5, Lid: 0, Rid: 0, Kind: 0},
		{Reading: "ほん", Surface: "ホン", Cost: 5, Lid: 1, Rid: 1, Kind: 0},
		{Reading: "ほん", Cost: 0, Lid: 0, Rid: 0, Kind: 1},
		{Reading: "ほん", Surface: "本", Cost: 5, Lid: 0, Rid: 0, Kind: 0, SpellingCorrection: true},
		{Reading: "がっこう", Surface: "学校", Cost: 50, Lid: 0, Rid: 1, Kind: 0},
		{Reading: "がっこう", Cost: 20, Lid: 1, Rid: 1, Kind: 2},
		{Reading: "テスト", Surface: "テスト", Cost: 5, Lid: 3, Rid: 3, Kind: 0},
		{Reading: "にほんご", Surface: "日本語", Cost: 99, Lid: 0, Rid: 0, Kind: 0, SpellingCorrection: true},
	}
}

var samplePOS = []string{"名詞", "動詞", "助詞", "記号"}

func writeSample(t *testing.T) (string, []byte) {
	t.Helper()
	data, err := Build(sampleTokens(), samplePOS)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	path := filepath.Join(t.TempDir(), "system.jadict")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path, data
}

func TestBuildLoadLookupAndSorting(t *testing.T) {
	path, data := writeSample(t)
	d, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	st := d.Stats()
	if st.EntryCount != len(sampleTokens()) || st.KeyCount != 4 || st.ValueCount != 5 ||
		st.POSStringCount != len(samplePOS) || st.POSPairCount != 4 ||
		st.FileSize != len(data) || st.KeyRestartCount != 1 || st.ValueRestartCount != 1 {
		t.Fatalf("stats = %+v", st)
	}
	if d.Path() != path || d.FileSize() != len(data) {
		t.Fatalf("path/size = %q/%d", d.Path(), d.FileSize())
	}
	entries := d.Lookup("ほん")
	if len(entries) != 4 {
		t.Fatalf("ほん entries = %d: %+v", len(entries), entries)
	}
	// Expected stored sort: kind1 ほん cost0, then 本(false), 本(true),
	// ホン — cost, lid, rid, kind, surface, spelling order.
	wantSurfaces := []string{"ほん", "本", "本", "ホン"}
	wantSpell := []bool{false, false, true, false}
	wantKind := []uint8{1, 0, 0, 0}
	wantLid := []int{0, 0, 0, 1}
	for i, e := range entries {
		if e.Surface != wantSurfaces[i] || e.SpellingCorrection != wantSpell[i] ||
			e.Kind != wantKind[i] || e.Lid != wantLid[i] || e.Reading != "ほん" {
			t.Fatalf("entry %d = %+v, want surface=%q spell=%v kind=%d lid=%d",
				i, e, wantSurfaces[i], wantSpell[i], wantKind[i], wantLid[i])
		}
	}
	if entries[0].POS != "名詞" || entries[0].POSRight != "名詞" || entries[0].Cost != 0 {
		t.Fatalf("kind1 entry resolved wrong: %+v", entries[0])
	}
	if entries[1].Cost != 5 || entries[1].POS != "名詞" {
		t.Fatalf("本 entry = %+v", entries[1])
	}
	if entries[3].Cost != 5 || entries[3].POS != "動詞" {
		t.Fatalf("ホン entry = %+v", entries[3])
	}
	gakkou := d.Lookup("がっこう")
	if len(gakkou) != 2 || gakkou[0].Surface != "ガッコウ" || gakkou[0].Kind != 2 ||
		gakkou[1].Surface != "学校" || gakkou[1].Cost != 50 {
		t.Fatalf("がっこう entries = %+v", gakkou)
	}
	nihongo := d.Lookup("にほんご")
	if len(nihongo) != 2 || nihongo[0].Cost != 99 || !nihongo[0].SpellingCorrection ||
		nihongo[1].Cost != 100 || nihongo[1].SpellingCorrection {
		t.Fatalf("にほんご entries = %+v", nihongo)
	}
	if d.Lookup("テスト")[0].Surface != "テスト" {
		t.Fatal("テスト lookup failed")
	}
	if got := d.Lookup("存在しない"); got != nil {
		t.Fatalf("missing key returned %+v", got)
	}
	if got := d.Lookup(""); got != nil {
		t.Fatalf("empty key returned %+v", got)
	}
	// Lookup returns freshly allocated records.
	entries[0].Surface = "MUTATED"
	if got := d.Lookup("ほん")[0].Surface; got != "ほん" {
		t.Fatalf("Lookup leaked internal state: %q", got)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if got := d.Lookup("ほん"); got != nil {
		t.Fatalf("closed dictionary returned %+v", got)
	}
}

func TestWordCostOffsetDecode(t *testing.T) {
	path, _ := writeSample(t)
	d, err := LoadWithOptions(path, Options{WordCostOffset: 5})
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Lookup("テスト"); len(got) != 1 || got[0].Cost != 0 {
		t.Fatalf("offset-decoded テスト = %+v", got)
	}
	if got := d.Lookup("にほんご")[0]; got.Cost != 94 {
		t.Fatalf("offset-decoded にほんご cost = %d", got.Cost)
	}
	if st := d.Stats(); st.WordCostOffset != 5 {
		t.Fatalf("stats offset = %d", st.WordCostOffset)
	}
	// A zero stored cost minus MinInt64 must fail rather than wrap.
	if _, err := LoadWithOptions(path, Options{WordCostOffset: math.MinInt64}); err == nil {
		t.Fatal("overflowing word offset accepted")
	}
	// Ordering remains by stored cost; decoded costs keep the same ordering.
	prev := int64(math.MinInt64)
	for _, e := range d.Lookup("ほん") {
		if e.Cost < prev {
			t.Fatalf("decoded entries out of order: %+v", d.Lookup("ほん"))
		}
		prev = e.Cost
	}
}

func TestBuildDeterministicAndPermutationInvariant(t *testing.T) {
	a, err := Build(sampleTokens(), samplePOS)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Build(sampleTokens(), samplePOS)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Fatal("Build is not deterministic")
	}
	tokens := sampleTokens()
	// Reverse input order. All sampled token sort tuples are distinct, so
	// stable sorting must still produce the same byte image.
	for i, j := 0, len(tokens)-1; i < j; i, j = i+1, j-1 {
		tokens[i], tokens[j] = tokens[j], tokens[i]
	}
	c, err := Build(tokens, samplePOS)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, c) {
		t.Fatal("equal-content token permutation changed encoded bytes")
	}
	dir := t.TempDir()
	p1, p2 := filepath.Join(dir, "1.jadict"), filepath.Join(dir, "2.jadict")
	if err := WriteFile(p1, sampleTokens(), samplePOS); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(p2, sampleTokens(), samplePOS); err != nil {
		t.Fatal(err)
	}
	b1, _ := os.ReadFile(p1)
	b2, _ := os.ReadFile(p2)
	if !bytes.Equal(b1, b2) || !bytes.Equal(b1, a) {
		t.Fatal("WriteFile output differs from Build")
	}
}

func TestRestartsWithManyKeysAndValues(t *testing.T) {
	pos := []string{"名詞"}
	var tokens []Token
	const groups = 300
	for i := 0; i < groups; i++ {
		reading := fmt.Sprintf("よみ%04d", i)
		tokens = append(tokens,
			Token{Reading: reading, Surface: fmt.Sprintf("表%04d", i), Cost: uint32(i % 200), Lid: 0, Rid: 0},
			Token{Reading: reading, Surface: fmt.Sprintf("語%04d", i), Cost: uint32((i + 1) % 200), Lid: 0, Rid: 0},
		)
	}
	data, err := Build(tokens, pos)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "many.jadict")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	st := d.Stats()
	if st.KeyCount != groups || st.ValueCount != 2*groups || st.EntryCount != 2*groups {
		t.Fatalf("stats = %+v", st)
	}
	if st.KeyRestartCount != (groups+KeyRestartStride-1)/KeyRestartStride {
		t.Fatalf("key restart count = %d", st.KeyRestartCount)
	}
	if st.ValueRestartCount != (2*groups+ValueRestartStride-1)/ValueRestartStride {
		t.Fatalf("value restart count = %d", st.ValueRestartCount)
	}
	for _, i := range []int{0, 1, 63, 64, 65, 127, 128, 255, 256, 299} {
		reading := fmt.Sprintf("よみ%04d", i)
		got := d.Lookup(reading)
		if len(got) != 2 || got[0].Reading != reading || got[1].Reading != reading {
			t.Fatalf("Lookup(%q) = %+v", reading, got)
		}
	}
}

func TestWriterRejectsInvalidTokens(t *testing.T) {
	base := sampleTokens()
	cases := []struct {
		name string
		mut  func([]Token) []Token
		pos  []string
	}{
		{"no tokens", func([]Token) []Token { return nil }, samplePOS},
		{"bad pos string", func(t []Token) []Token { return t }, []string{"ok", "bad\x00"}},
		{"no pos strings", func(t []Token) []Token { return t }, nil},
		{"empty reading", func(t []Token) []Token { t[0].Reading = ""; return t }, samplePOS},
		{"invalid utf8 reading", func(t []Token) []Token { t[0].Reading = string([]byte{0xff}); return t }, samplePOS},
		{"control reading", func(t []Token) []Token { t[0].Reading = "に\nほ"; return t }, samplePOS},
		{"empty surface", func(t []Token) []Token { t[0].Surface = ""; return t }, samplePOS},
		{"invalid utf8 surface", func(t []Token) []Token { t[0].Surface = string([]byte{0xff}); return t }, samplePOS},
		{"control surface", func(t []Token) []Token { t[0].Surface = "日\x00本"; return t }, samplePOS},
		{"negative lid", func(t []Token) []Token { t[0].Lid = -1; return t }, samplePOS},
		{"rid out of range", func(t []Token) []Token { t[0].Rid = len(samplePOS); return t }, samplePOS},
		{"cost too high", func(t []Token) []Token { t[0].Cost = MaxCost + 1; return t }, samplePOS},
		{"bad kind", func(t []Token) []Token { t[0].Kind = 3; return t }, samplePOS},
		{"unknown kind", func(t []Token) []Token { t[0].Kind = 9; return t }, samplePOS},
		{"long reading", func(t []Token) []Token { t[0].Reading = strings.Repeat("あ", 256); return t }, samplePOS},
		{"long surface", func(t []Token) []Token { t[0].Surface = strings.Repeat("あ", 256); return t }, samplePOS},
		{"only derived surfaces", func(_ []Token) []Token {
			return []Token{{Reading: "ほん", Cost: 0, Lid: 0, Rid: 0, Kind: 1}}
		}, samplePOS},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tokens := append([]Token(nil), base...)
			tokens = tc.mut(tokens)
			if _, err := Build(tokens, tc.pos); err == nil {
				t.Fatalf("invalid input accepted: %s", tc.name)
			}
		})
	}
}

func TestLoadRejectsMalformedDictionary(t *testing.T) {
	path, base := writeSample(t)
	if _, err := Load(path); err != nil {
		t.Fatalf("baseline rejected: %v", err)
	}
	h, err := parseHeader(base)
	if err != nil {
		t.Fatal(err)
	}
	putU32 := func(b []byte, off int, v uint32) { binary.LittleEndian.PutUint32(b[off:], v) }
	putU64 := func(b []byte, off int, v uint64) { binary.LittleEndian.PutUint64(b[off:], v) }
	cases := []struct {
		name string
		mut  func([]byte) []byte
	}{
		{"short header", func(b []byte) []byte { return b[:10] }},
		{"magic", func(b []byte) []byte { c := append([]byte(nil), b...); c[0] = 'X'; return c }},
		{"version", func(b []byte) []byte { c := append([]byte(nil), b...); c[4] = 2; return c }},
		{"header size", func(b []byte) []byte { c := append([]byte(nil), b...); c[6] = 64; return c }},
		{"flags", func(b []byte) []byte { c := append([]byte(nil), b...); c[8] = 1; return c }},
		{"zero entry count", func(b []byte) []byte { c := append([]byte(nil), b...); putU32(c, 0x0C, 0); return c }},
		{"zero key count", func(b []byte) []byte { c := append([]byte(nil), b...); putU32(c, 0x10, 0); return c }},
		{"zero value count", func(b []byte) []byte { c := append([]byte(nil), b...); putU32(c, 0x14, 0); return c }},
		{"zero POS count", func(b []byte) []byte { c := append([]byte(nil), b...); putU32(c, 0x18, 0); return c }},
		{"zero pair count", func(b []byte) []byte { c := append([]byte(nil), b...); putU32(c, 0x1C, 0); return c }},
		{"entry below key", func(b []byte) []byte { c := append([]byte(nil), b...); putU32(c, 0x0C, 1); return c }},
		{"key stride", func(b []byte) []byte { c := append([]byte(nil), b...); putU32(c, 0x20, 32); return c }},
		{"value stride", func(b []byte) []byte { c := append([]byte(nil), b...); putU32(c, 0x24, 128); return c }},
		{"reserved", func(b []byte) []byte { c := append([]byte(nil), b...); c[0x78] = 1; return c }},
		{"key offset", func(b []byte) []byte { c := append([]byte(nil), b...); putU64(c, 0x28, 129); return c }},
		{"key size", func(b []byte) []byte { c := append([]byte(nil), b...); putU64(c, 0x30, h.keySize-1); return c }},
		{"value offset", func(b []byte) []byte { c := append([]byte(nil), b...); putU64(c, 0x38, h.valueOff+1); return c }},
		{"token size", func(b []byte) []byte { c := append([]byte(nil), b...); putU64(c, 0x50, h.tokenSize+1); return c }},
		{"pos offset", func(b []byte) []byte { c := append([]byte(nil), b...); putU64(c, 0x58, h.posStrOff+1); return c }},
		{"pair size", func(b []byte) []byte { c := append([]byte(nil), b...); putU64(c, 0x70, h.posPairSize+1); return c }},
		{"truncated", func(b []byte) []byte { return b[:len(b)-1] }},
		{"trailing", func(b []byte) []byte { return append(append([]byte(nil), b...), 0) }},
		{"key restart token offset", func(b []byte) []byte {
			c := append([]byte(nil), b...)
			putU32(c, int(h.keyOff)+8, 1)
			return c
		}},
		{"key restart shared nonzero", func(b []byte) []byte {
			c := append([]byte(nil), b...)
			c[int(h.keyOff)+4+8*int(u32(base, int(h.keyOff)))] = 1
			return c
		}},
		{"key suffix zero", func(b []byte) []byte {
			c := append([]byte(nil), b...)
			c[int(h.keyOff)+4+8*int(u32(base, int(h.keyOff)))+1] = 0
			return c
		}},
		{"token reserved flags", func(b []byte) []byte {
			c := append([]byte(nil), b...)
			c[int(h.tokenOff)] |= 0x80
			return c
		}},
		{"token kind three", func(b []byte) []byte {
			c := append([]byte(nil), b...)
			c[int(h.tokenOff)] = (c[int(h.tokenOff)] &^ 0x0C) | (3 << 2)
			return c
		}},
		{"token pos index", func(b []byte) []byte {
			c := append([]byte(nil), b...)
			c[int(h.tokenOff)+1] = 250
			return c
		}},
		{"value restart offset", func(b []byte) []byte {
			c := append([]byte(nil), b...)
			putU32(c, int(h.valueOff)+4, 1)
			return c
		}},
		{"pos pair out of range", func(b []byte) []byte {
			c := append([]byte(nil), b...)
			binary.LittleEndian.PutUint16(c[int(h.posPairOff)+4:], 0xFFFF)
			return c
		}},
		{"entry count mismatch", func(b []byte) []byte {
			c := append([]byte(nil), b...)
			putU32(c, 0x0C, u32(c, 0x0C)+1)
			return c
		}},
	}
	dir := t.TempDir()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := tc.mut(base)
			p := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".jadict")
			if err := os.WriteFile(p, data, 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(p); err == nil {
				t.Fatalf("malformed dictionary accepted: %s", tc.name)
			}
		})
	}
}

func TestFrontEncodePrefixValue(t *testing.T) {
	// A lower-frequency value ("東京", count=1) sorted immediately after a
	// higher-frequency superstring ("東京タワー", count=2) must still encode
	// with a non-empty suffix.
	tokens := []Token{
		{Reading: "とうきょうたわー", Surface: "東京タワー", Cost: 10, Lid: 0, Rid: 0},
		{Reading: "たわー", Surface: "東京タワー", Cost: 20, Lid: 0, Rid: 0},
		{Reading: "とうきょう", Surface: "東京", Cost: 5, Lid: 0, Rid: 0},
	}
	data, err := Build(tokens, []string{"名詞"})
	if err != nil {
		t.Fatalf("Build prefix value failed: %v", err)
	}
	path := filepath.Join(t.TempDir(), "prefix.jadict")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := Load(path)
	if err != nil {
		t.Fatalf("Load prefix value failed: %v", err)
	}
	defer d.Close()
	got := d.Lookup("とうきょう")
	if len(got) != 1 || got[0].Surface != "東京" {
		t.Fatalf("Lookup(とうきょう) = %+v, want 東京", got)
	}
	gotTower := d.Lookup("とうきょうたわー")
	if len(gotTower) != 1 || gotTower[0].Surface != "東京タワー" {
		t.Fatalf("Lookup(とうきょうたわー) = %+v, want 東京タワー", gotTower)
	}
}

func TestConcurrentLookupAndClose(t *testing.T) {
	path, _ := writeSample(t)
	d, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				_ = d.Lookup("ほん")
			}
		}()
	}
	_ = d.Close()
	wg.Wait()
	if got := d.Lookup("ほん"); got != nil {
		t.Fatalf("Lookup after Close = %+v, want nil", got)
	}
}

func TestLoadRejectsInflatedCountsOnSmallStreams(t *testing.T) {
	// Ensure frontCodedStrings and parsePOSStrings reject absurd header counts
	// before pre-allocating gigabytes of slice capacity.
	if _, err := frontCodedStrings([]byte{0, 1, 'a', 0}, maxKeyCount, KeyRestartStride, make([]uint32, (maxKeyCount+KeyRestartStride-1)/KeyRestartStride), false); err == nil {
		t.Fatal("frontCodedStrings accepted tiny stream for maxKeyCount")
	}
	posBlock := make([]byte, 8)
	binary.LittleEndian.PutUint32(posBlock[0:4], 10000)
	if _, err := parsePOSStrings(posBlock, 10000); err == nil {
		t.Fatal("parsePOSStrings accepted tiny block for 10000 strings")
	}
}

func TestAppendLookupAndSearchPrefix(t *testing.T) {
	pos := []string{"名詞", "動詞"}
	var tokens []Token
	for i := 0; i < 140; i++ {
		reading := fmt.Sprintf("にほん%03d", i)
		tokens = append(tokens,
			Token{Reading: reading, Surface: fmt.Sprintf("日本%03d", i), Cost: uint32(10 + i%7), Lid: 0, Rid: 1},
			Token{Reading: reading, Cost: uint32(50 + i%5), Lid: 0, Rid: 0, Kind: 2},
		)
	}
	tokens = append(tokens,
		Token{Reading: "にほん", Surface: "日本", Cost: 5, Lid: 0, Rid: 0},
		Token{Reading: "にほんご", Surface: "日本語", Cost: 10, Lid: 0, Rid: 0},
		Token{Reading: "にっぽん", Surface: "日本", Cost: 8, Lid: 0, Rid: 0},
	)
	path := filepath.Join(t.TempDir(), "prefix_search.jadict")
	if err := WriteFile(path, tokens, pos); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	d, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	// Verify AppendLookup with includePOS=false matches Lookup except POS strings omitted.
	var dst []Entry
	dst = d.AppendLookup(dst[:0], "にほん064", false)
	full := d.Lookup("にほん064")
	if len(dst) != len(full) || len(dst) != 2 {
		t.Fatalf("AppendLookup len=%d full=%d", len(dst), len(full))
	}
	for i := range dst {
		if dst[i].Surface != full[i].Surface || dst[i].Cost != full[i].Cost || dst[i].Lid != full[i].Lid || dst[i].Rid != full[i].Rid {
			t.Fatalf("entry %d mismatch: %+v vs %+v", i, dst[i], full[i])
		}
		if dst[i].POS != "" || dst[i].POSRight != "" {
			t.Fatalf("includePOS=false still populated POS: %+v", dst[i])
		}
	}

	// Verify SearchPrefix spans across restart block boundaries accurately.
	hits := d.SearchPrefix("にほん06", 10)
	if len(hits) != 10 {
		t.Fatalf("SearchPrefix(にほん06, 10) len=%d, want 10", len(hits))
	}
	for i, h := range hits {
		wantReading := fmt.Sprintf("にほん06%d", i)
		if h.Reading != wantReading || len(h.Entries) != 2 {
			t.Fatalf("hit %d = %+v, want reading=%q with 2 entries", i, h, wantReading)
		}
	}
	if got := d.SearchPrefix("にほんご", 5); len(got) != 1 || got[0].Reading != "にほんご" {
		t.Fatalf("SearchPrefix exact key = %+v", got)
	}
	if got := d.SearchPrefix("そんざいしない", 5); len(got) != 0 {
		t.Fatalf("SearchPrefix miss = %+v", got)
	}

	// Verify Close releases file mapping so file can be removed immediately (critical on Windows).
	if err := d.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("os.Remove after Close failed (leaked mmap/handle?): %v", err)
	}
}

func TestFastVerifyHotColdCacheAndHighUnicodeKeys(t *testing.T) {
	pos := []string{"名詞", "記号"}
	var tokens []Token
	// Exceed hotValueCacheLimit (4096) so both hotValues and coldValCache paths run.
	const total = hotValueCacheLimit + 250
	for i := 0; i < total; i++ {
		reading := fmt.Sprintf("ことば%05d", i)
		tokens = append(tokens, Token{
			Reading: reading,
			Surface: fmt.Sprintf("言葉%05d", i),
			Cost:    uint32(10 + (i % 50)),
			Lid:     0,
			Rid:     0,
		})
	}
	// Include keys with >= U+E000 (fullwidth '！' U+FF01) and supplementary plane
	// emoji (U+1F600) to verify UTF-16 vs UTF-8 ordering fallback.
	tokens = append(tokens,
		Token{Reading: "！てすと", Surface: "！テスト", Cost: 5, Lid: 1, Rid: 1},
		Token{Reading: "😀えもじ", Surface: "😀絵文字", Cost: 6, Lid: 1, Rid: 1},
	)
	path := filepath.Join(t.TempDir(), "fast_cache.jadict")
	if err := WriteFile(path, tokens, pos); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	strict, err := LoadWithOptions(path, Options{WordCostOffset: 5, FastVerify: false})
	if err != nil {
		t.Fatalf("strict Load: %v", err)
	}
	defer strict.Close()
	fast, err := LoadWithOptions(path, Options{WordCostOffset: 5, FastVerify: true})
	if err != nil {
		t.Fatalf("fast Load: %v", err)
	}
	defer fast.Close()

	if strict.Stats() != fast.Stats() {
		t.Fatalf("stats mismatch: strict=%+v fast=%+v", strict.Stats(), fast.Stats())
	}
	// Verify hot value, cold value (miss -> hit), restart boundary, and high-Unicode keys.
	probes := []string{
		"ことば00000",
		"ことば00064",
		"ことば04095",
		"ことば04096",
		fmt.Sprintf("ことば%05d", total-1),
		"！てすと",
		"😀えもじ",
		"そんざいしない",
	}
	for _, key := range probes {
		want := strict.Lookup(key)
		for round := 0; round < 2; round++ {
			got := fast.Lookup(key)
			if len(got) != len(want) {
				t.Fatalf("Lookup(%q) round %d len=%d want %d", key, round, len(got), len(want))
			}
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("Lookup(%q)[%d] = %+v want %+v", key, i, got[i], want[i])
				}
			}
		}
	}
	// Verify SearchPrefix matches across strict/fast including high-Unicode prefix.
	for _, pfx := range []string{"ことば0410", "！", "😀"} {
		want := strict.SearchPrefix(pfx, 10)
		got := fast.SearchPrefix(pfx, 10)
		if len(got) != len(want) || len(got) == 0 {
			t.Fatalf("SearchPrefix(%q) got=%d want=%d", pfx, len(got), len(want))
		}
		for i := range want {
			if got[i].Reading != want[i].Reading || len(got[i].Entries) != len(want[i].Entries) || got[i].Entries[0] != want[i].Entries[0] {
				t.Fatalf("SearchPrefix(%q)[%d] mismatch: %+v vs %+v", pfx, i, got[i], want[i])
			}
		}
	}
	// Concurrent cold cache reads must be race-free.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				k := fmt.Sprintf("ことば%05d", hotValueCacheLimit+(i+id)%200)
				if res := fast.Lookup(k); len(res) != 1 {
					t.Errorf("concurrent Lookup(%q) failed", k)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestAppendCommonPrefixesAndLowestCostWithBOS(t *testing.T) {
	pos := []string{"名詞", "助詞", "動詞語幹", "接尾辞"}
	var tokens []Token

	// Populate >220 keys under prefix "とう" so target "とうきょう" sits past the old 160-key cutoff.
	for i := 0; i < 210; i++ {
		reading := fmt.Sprintf("とうあ%03d", i)
		tokens = append(tokens, Token{
			Reading: reading,
			Surface: fmt.Sprintf("東亜%03d", i),
			Cost:    4500 + uint32(i),
			Lid:     0,
			Rid:     0,
		})
	}
	tokens = append(tokens,
		// Core prefix chain for AppendCommonPrefixes equivalence testing.
		Token{Reading: "と", Surface: "と", Cost: 800, Lid: 1, Rid: 1},
		Token{Reading: "とう", Surface: "塔", Cost: 2200, Lid: 0, Rid: 0},
		Token{Reading: "とうき", Surface: "陶器", Cost: 2600, Lid: 0, Rid: 0},
		Token{Reading: "とうきょう", Surface: "東京", Cost: 500, Lid: 0, Rid: 0},
		Token{Reading: "とうきょうえき", Surface: "東京駅", Cost: 700, Lid: 0, Rid: 0},
		Token{Reading: "とうきょうと", Surface: "東京都", Cost: 750, Lid: 0, Rid: 0},
		// Dangling sokuon stem and spelling-correction entry must be skipped by prefix predictors.
		Token{Reading: "とうっ", Surface: "問うっ", Cost: 50, Lid: 0, Rid: 0},
		Token{Reading: "とうきょうざ", Surface: "東京座", Cost: 40, Lid: 0, Rid: 0, SpellingCorrection: true},
		// Bound verb stem: tiny raw emission Cost (30), but high BOS transition penalty on Lid=2.
		Token{Reading: "とうずれ", Surface: "問うずれ", Cost: 30, Lid: 2, Rid: 2},
		// Suffix with forbidden BOS transition on Lid=3.
		Token{Reading: "とうめい", Surface: "透明", Cost: 20, Lid: 3, Rid: 3},
		// High-Unicode (>= U+E000) and supplementary plane emoji keys for UTF-16 ordering safety.
		Token{Reading: "！", Surface: "！", Cost: 100, Lid: 0, Rid: 0},
		Token{Reading: "！てすと", Surface: "！テスト", Cost: 120, Lid: 0, Rid: 0},
		Token{Reading: "😀", Surface: "😀", Cost: 100, Lid: 0, Rid: 0},
		Token{Reading: "😀えもじ", Surface: "😀絵文字", Cost: 110, Lid: 0, Rid: 0},
	)

	path := filepath.Join(t.TempDir(), "prefix_bos.jadict")
	if err := WriteFile(path, tokens, pos); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	d, err := LoadWithOptions(path, Options{WordCostOffset: 100, FastVerify: true})
	if err != nil {
		t.Fatalf("LoadWithOptions: %v", err)
	}
	defer d.Close()

	// 1. Verify AppendCommonPrefixes matches individual AppendLookup bit-for-bit.
	testTexts := []string{
		"とうきょうえきまえでまちあわせ",
		"！てすとちゅう",
		"😀えもじにゅうりょく",
		"そんざいしないよみ",
		"",
	}
	var gotEntries []Entry
	var gotSpans []CommonPrefixSpan
	for _, text := range testTexts {
		for _, includePOS := range []bool{false, true} {
			gotEntries, gotSpans = d.AppendCommonPrefixes(gotEntries[:0], gotSpans[:0], text, 16, includePOS)

			runes := []rune(text)
			maxR := len(runes)
			if maxR > 16 {
				maxR = 16
			}
			var wantSpans []CommonPrefixSpan
			var wantEntries []Entry
			for rl := 1; rl <= maxR; rl++ {
				sub := string(runes[:rl])
				start := len(wantEntries)
				wantEntries = d.AppendLookup(wantEntries, sub, includePOS)
				if len(wantEntries) > start {
					wantSpans = append(wantSpans, CommonPrefixSpan{
						RuneLen: rl,
						ByteLen: len(sub),
						Start:   start,
						End:     len(wantEntries),
					})
				}
			}
			if len(gotSpans) != len(wantSpans) {
				t.Fatalf("AppendCommonPrefixes(%q, pos=%v) spans=%d want %d", text, includePOS, len(gotSpans), len(wantSpans))
			}
			for i := range wantSpans {
				if gotSpans[i] != wantSpans[i] {
					t.Fatalf("AppendCommonPrefixes(%q) span[%d]=%+v want %+v", text, i, gotSpans[i], wantSpans[i])
				}
			}
			if len(gotEntries) != len(wantEntries) {
				t.Fatalf("AppendCommonPrefixes(%q) entries=%d want %d", text, len(gotEntries), len(wantEntries))
			}
			for i := range wantEntries {
				if gotEntries[i] != wantEntries[i] {
					t.Fatalf("AppendCommonPrefixes(%q) entry[%d]=%+v want %+v", text, i, gotEntries[i], wantEntries[i])
				}
			}
		}
	}

	// 2. Verify SearchPrefixLowestCostWithBOS scans past 160 keys, filters sokuon/spelling/forbidden BOS,
	// and demotes bound stems with high BOS transition cost.
	// Lid=0 (名詞): BOS=50; Lid=1 (助詞): BOS=5000; Lid=2 (動詞語幹): BOS=9500; Lid=3 (接尾辞): BOS=32767 (forbidden).
	bosCosts := []int64{50, 5000, 9500, 32767}
	minBOS := int64(50)
	best := d.SearchPrefixLowestCostWithBOS("とう", 5, bosCosts, minBOS)
	if len(best) == 0 {
		t.Fatal("SearchPrefixLowestCostWithBOS returned empty")
	}
	// Exact match "とう" must be excluded (longer continuations only), sokuon "とうっ",
	// SpellingCorrection "とうきょうざ", and forbidden BOS "とうめい" must be excluded,
	// and "東京" (500-100 + 50 = 450) must rank #0 ahead of bound stem "問うずれ" (30-100 + 9500 = 9430)!
	if best[0].Surface != "東京" {
		t.Fatalf("SearchPrefixLowestCostWithBOS[0] = %+v, want 東京", best[0])
	}
	for _, e := range best {
		if e.Reading == "とう" || e.Reading == "とうっ" || e.SpellingCorrection || e.Surface == "透明" {
			t.Fatalf("unexpected filtered token in SearchPrefixLowestCostWithBOS: %+v", e)
		}
	}

	// Without BOS array, raw lowest cost still finds entries past key #160 and filters sokuon/spelling.
	rawBest := d.SearchPrefixLowestCost("とう", 5)
	foundTokyo := false
	for _, e := range rawBest {
		if e.Reading == "とう" || e.Reading == "とうっ" || e.SpellingCorrection {
			t.Fatalf("unexpected filtered token in SearchPrefixLowestCost: %+v", e)
		}
		if e.Surface == "東京" {
			foundTokyo = true
		}
	}
	if !foundTokyo {
		t.Fatalf("SearchPrefixLowestCost missed 東京 past 160-key cutoff: %+v", rawBest)
	}
}


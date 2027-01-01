package imecore

import (
	"encoding/binary"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAssocRepeatGuardAcrossBoundary(t *testing.T) {
	brute := func(a, b string) bool {
		k := len([]rune(a))
		all := []rune(a + b)
		for size := 1; size <= 4; size++ {
			for start := max(k-3*size+1, 0); start < k && start+3*size <= len(all); start++ {
				part := string(all[start : start+size])
				if strings.Repeat(part, 3) == string(all[start:start+3*size]) {
					return true
				}
			}
		}
		return false
	}
	verify := func(a, b string) {
		t.Helper()
		g := repeatGuard(a)
		if got, want := g.blocks(b), brute(a, b); got != want {
			t.Fatalf("boundary %q + %q = %v want %v", a, b, got, want)
		}
	}
	for _, p := range [][2]string{{"我刚", "刚刚"}, {"快看", "看看"}, {"哈哈哈", "一声"}, {"么么", "么"}, {"你", "好你好你好"}, {"来来来", "往往"}, {"听说", "啊啊啊"}, {"啊啊", "啊啊啊"}} {
		verify(p[0], p[1])
	}
	rng := rand.New(rand.NewSource(320))
	alphabet := []rune("甲乙𠀀")
	for i := 0; i < 10000; i++ {
		text := make([]rune, 2+rng.Intn(24))
		for j := range text {
			text[j] = alphabet[rng.Intn(len(alphabet))]
		}
		j := 1 + rng.Intn(len(text)-1)
		verify(string(text[:j]), string(text[j:]))
	}
}

func TestAssocEvidenceRequiresExactAttestedBigram(t *testing.T) {
	raw := buildMinimalIMCAv2ForTest()
	old, err := ParseAssocTable(raw)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	raw = buildMinimalIMCAv2ForTest()
	binary.LittleEndian.PutUint32(raw[28:], imcaFlagUTF8Sorted|imcaFlagAttestedSingles)
	table, err := ParseAssocTable(raw)
	if err != nil {
		t.Fatal(err)
	}
	defer table.Close()
	const prev = "随手记录"
	var absent *AssocTable
	if old.allowsStandalone(prev, prev, "后", 2000) || absent.allowsStandalone(prev, prev, "后", 2000) ||
		table.allowsStandalone(prev, "记录", "后", 2000) || table.allowsStandalone(prev, prev, "后", 0) ||
		table.allowsStandalone(prev, prev, "啊", 1000) || table.allowsStandalone(prev, prev, "等为", 1000) ||
		!table.allowsStandalone(prev, prev, "后", 2000) {
		t.Fatal("standalone eligibility is not limited to an exact attested edge")
	}
	d := NewDict()
	e := Entry{Word: "后", RawCost: 500}
	if d.assocNextOK(prev, "后", e) || !d.assocNextAllowed(prev, "后", e, true) ||
		d.assocNextAllowed("今后", "后", e, true) || d.assocNextAllowed("后", "后", e, true) ||
		d.assocNextAllowed(prev, "后", Entry{Word: "后", RawCost: assocMaxNextCost + 1}, true) {
		t.Fatal("standalone evidence changed an unrelated filter")
	}
}

func TestAssocFallbackGuard(t *testing.T) {
	rows := []assocScored{
		{word: "计算机", score: 4001},
		{word: "计算器", score: 4002},
		{word: "计算所", score: 4003},
		{word: "计算中", score: 4004},
		{word: "新", score: 4005},
		{word: "低", score: 1800},
	}
	var r assocRankState
	if r.fallbackCannotEnter("今天", rows, 4) || !r.fallbackCannotEnter("今天", rows, 3) || r.fallbackCannotEnter("的", rows, 3) {
		t.Fatal("invalid diversification or conversation bound")
	}
	r.model = &AssocRanker{}
	r.mode = AssocRankShadow
	r.scale, r.limit, r.window = 100, 500, 3
	if r.fallbackCannotEnter("今天", rows, 3) {
		t.Fatal("truncated shadow")
	}
	r.mode = AssocRankEnabled
	if !r.fallbackCannotEnter("今天", rows, 3) {
		t.Fatal("missed safe window")
	}
	r.window = 4
	if r.fallbackCannotEnter("今天", rows, 3) {
		t.Fatal("truncated scoring window")
	}
	r.window = 0
	if r.fallbackCannotEnter("今天", rows, 3) {
		t.Fatal("truncated unbounded scoring")
	}
	r.topPairOnly = true
	r.limit = 3000
	if r.fallbackCannotEnter("今天", rows, 3) {
		t.Fatal("unbounded correction")
	}
}

func TestAssocRankWindow(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := filepath.Join("..", "dicts")
	if _, err := os.Stat(filepath.Join(dir, "imecore_dict.bin")); os.IsNotExist(err) {
		t.Skip("public dictionary not installed")
	}
	cfg := DefaultConfig()
	cfg.DisablePersonalization = true
	e := NewEngine(cfg)
	defer e.Close()
	if _, err := e.LoadDataDir(dir); err != nil {
		t.Fatal(err)
	}
	const prev = "今天"
	baseline := e.Associate(prev)
	if e.SetAssocRankWindow(-1) == nil || e.SetAssocRankWindow(1) == nil {
		t.Fatal("bad window")
	}
	if err := e.SetAssocRankWindow(6); err != nil {
		t.Fatal(err)
	}
	if err := e.SetAssocRankMode(AssocRankShadow); err != nil {
		t.Fatal(err)
	}
	rows := e.ExtractAssocSamples(prev)
	if len(rows) <= 6 || !slices.Equal(baseline, e.Associate(prev)) || e.AssocRankStatus().ScoredRows != 2*uint64(len(rows)) {
		t.Fatal("shadow window")
	}
	if err := e.SetAssocRankBlend(200, 1500); err != nil {
		t.Fatal(err)
	}
	if err := e.SetAssocRankMode(AssocRankEnabled); err != nil {
		t.Fatal(err)
	}
	checkRows := func(n int) []Candidate {
		t.Helper()
		before := e.AssocRankStatus().ScoredRows
		got := e.Associate(prev)
		if delta := e.AssocRankStatus().ScoredRows - before; delta != uint64(n) || len(got) != len(baseline) {
			t.Fatalf("window scored %d, expected %d", delta, n)
		}
		return got
	}
	got := checkRows(6)
	before := e.AssocRankStatus().ScoredRows
	protected := e.Associate("的")
	if e.AssocRankStatus().ScoredRows != before || len(protected) == 0 || protected[0].Word != "时候" {
		t.Fatal("manual priority not preserved")
	}
	if len(got) > 0 && got[0].Score < rows[6].BaseScore {
		t.Fatal("crossed untouched boundary")
	}
	if err := e.SetAssocRankWindow(0); err != nil {
		t.Fatal(err)
	}
	full := checkRows(len(rows))
	if err := e.SetAssocRankWindow(len(rows) + 1); err != nil || !slices.Equal(full, checkRows(len(rows))) {
		t.Fatal("large window changed original policy")
	}
	e.SetAssocRankTopPairOnly(true)
	if err := e.SetAssocRankBlend(100, 1e6); err != nil {
		t.Fatal(err)
	}
	checkRows(2)
}

func TestAssocBiCacheMatchesTable(t *testing.T) {
	table, err := ParseAssocTable(buildMinimalIMCAv2ForTest())
	if err != nil {
		t.Fatal(err)
	}
	defer table.Close()
	var c assocBiCache
	for _, a := range []string{"今天", "天气", "今天", "不存在", "", "天气"} {
		for _, b := range []string{"天气", "很好", "预报", "不存在", ""} {
			if got := c.score(table, a, b); got != table.BigramScore(a, b) {
				t.Fatalf("%s/%s score = %d", a, b, got)
			}
		}
	}
	if c.score(nil, "天气", "预报") != 0 {
		t.Fatal("nil fallback")
	}
	c.reset()
	if len(c.scores) != 0 || c.key != "" || c.overflow {
		t.Fatal("cache retained mapped strings")
	}
}

func TestAssocBiCacheFirstMatchAndOverflow(t *testing.T) {
	for _, n := range []int{3, 64, 65, 100} {
		// Legacy row with repeated first successor followed by the remaining words.
		raw := []byte(imcaMagic)
		for _, v := range []uint32{1, uint32(n + 1), uint32(n + 1), 0, 0} {
			raw = binary.LittleEndian.AppendUint32(raw, v)
		}
		word := func(i int) string { return fmt.Sprintf("w%03d", i) }
		for i := 0; i <= n; i++ {
			raw = append(raw, 4)
			raw = append(raw, word(i)...)
		}
		for i := 0; i < n+3; i++ {
			var off uint32
			if i >= 2 {
				off = uint32(n + 1)
			}
			raw = binary.LittleEndian.AppendUint32(raw, off)
		}
		for i := 0; i <= n; i++ {
			raw = binary.LittleEndian.AppendUint32(raw, uint32(max(i, 1)+1))
			raw = binary.LittleEndian.AppendUint16(raw, uint16(2000-i))
		}
		tbl, err := ParseAssocTable(raw)
		if err != nil {
			t.Fatal(err)
		}
		var c assocBiCache
		for i := 0; i <= n+1; i++ {
			if got := c.score(tbl, word(0), word(i)); got != tbl.BigramScore(word(0), word(i)) {
				t.Fatalf("n=%d i=%d got=%d", n, i, got)
			}
		}
		if c.overflow != (n > 64) || len(c.scores) > 64 {
			t.Fatal("overflow guard")
		}
		c.reset()
		if err := tbl.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

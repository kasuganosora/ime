package imecore

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestAssocRankFeatureLayout(t *testing.T) {
	if AssocFeatureVersion != 1 || NewDict().assocRankCost("未登录") != 1400 {
		t.Fatal("unexpected version or missing cost")
	}
	got := assocRankFeatures("谢谢", "呀", 1023, 1400, 1234, 65535, true, true)
	want := [16]float32{1, .5, 1400.0 / 2046, 1234.0 / 65535, 1, 0, 1, 1, 1.0 / 6, 2.0 / 6, 1, 1, 1, 1, 0, 1}
	if got != want {
		t.Fatalf("features = %v, want %v", got, want)
	}
	long := assocRankFeatures("一二三四五六七", "一二三四五六七", 0, 0, 0, 0, false, false)
	if long != [16]float32{0: 1, 8: 1, 9: 1} {
		t.Fatalf("length cap and absence = %v", long)
	}
	for _, prev := range []string{"你好", "您好", "谢谢", "请问", "麻烦"} {
		for _, word := range []string{"的", "了", "吗", "呢", "吧", "啊", "呀"} {
			x := assocRankFeatures(prev, word, 0, 0, 0, 0, false, true)
			if x[10] != 1 || x[11] != 1 || x[6] != 0 || x[7] != 1 {
				t.Fatalf("unexpected flags for %s/%s: %v", prev, word, x)
			}
		}
	}
	x := assocRankFeatures("老师", "着", 0, 0, 0, 0, true, false)
	if x[10] != 0 || x[11] != 0 || x[6] != 1 || x[7] != 0 {
		t.Fatalf("runtime-only flags leaked into IMAR: %v", x)
	}
}

func TestAssocRankShadowAndExport(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := filepath.Join("..", "dicts")
	if _, err := os.Stat(filepath.Join(dir, "imecore_dict.bin")); os.IsNotExist(err) {
		t.Skip("public dictionary not installed")
	}
	model, err := LoadAssocRanker(filepath.Join(dir, "imecore_assoc_rank.bin"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.MaxCandidates = 5
	e := NewEngine(cfg)
	defer e.Close()
	if _, err := e.LoadDataDir(dir); err != nil {
		t.Fatal(err)
	}
	if s := e.AssocRankStatus(); s.Mode != AssocRankOff || !s.Loaded || s.ScoredRows != 0 || s.Diagnostic != "" {
		t.Fatalf("default status %+v", s)
	}
	seenKinds := map[string]bool{}
	var beyondLimit, merged, varied, changedScore bool
	var count uint64
	for _, prev := range []string{"今天", "中国", "天气", "你好", "软件", "在", "中央人民政府", "无此天气"} {
		e.SetAssocRankMode(AssocRankOff)
		baseline := e.Associate(prev)
		if e.AssocRankStatus().ScoredRows != count {
			t.Fatal("off mode scored candidates")
		}
		e.SetAssocRankMode(AssocRankShadow)
		rows := e.ExtractAssocSamples(prev)
		count += uint64(len(rows))
		if len(rows) < len(baseline) {
			t.Fatalf("export lost candidates for %s", prev)
		}
		beyondLimit = beyondLimit || len(rows) > cfg.MaxCandidates
		seen := map[string]bool{}
		replay := make([]assocScored, len(rows))
		for i, row := range rows {
			if seen[row.Word] || row.OriginalIndex != i || !row.Scored || len(row.Sources) == 0 {
				t.Fatalf("unexpected export %s[%d]: %+v", prev, i, row)
			}
			seen[row.Word] = true
			merged = merged || len(row.Sources) > 1
			phrase := false
			best := math.Inf(-1)
			for _, s := range row.Sources {
				seenKinds[s.Kind] = true
				if s.Prev == "" || s.RawWord == "" {
					t.Fatalf("empty source: %+v", s)
				}
				phrase = phrase || s.Kind == "phrase"
				best = max(best, s.Score)
			}
			bi := e.assoc.BigramScore(prev, row.Word)
			_, _, joined := e.dict.LookupWordMeta(prev + row.Word)
			x := row.Features
			if row.BaseScore != best || row.MainHit != (bi != 0) || (x[12] != 0) != row.MainHit || x[3] != float32(bi)/65535 ||
				(x[6] != 0) != phrase || (x[7] != 0) != joined || x[4] != 0 || x[5] != 0 || x[13] != 0 || x[14] != 0 {
				t.Fatalf("feature/source mismatch for %s: %+v", prev, row)
			}
			if i > 0 && (row.BaseScore > rows[i-1].BaseScore || row.BaseScore == rows[i-1].BaseScore && row.Word <= rows[i-1].Word) {
				t.Fatalf("unstable rule order for %s", prev)
			}
			if got := model.Score(&x); got != row.ModelScore {
				t.Fatalf("model score = %v, export = %v", got, row.ModelScore)
			}
			varied = varied || row.ModelScore != rows[0].ModelScore
			replay[i] = assocScored{word: row.Word, score: row.BaseScore}
		}
		diversifyAssocRanked(replay, cfg.MaxCandidates)
		if len(baseline) != min(len(rows), cfg.MaxCandidates) {
			t.Fatal("display limit changed")
		}
		for i, c := range baseline {
			if replay[i].word != c.Word || replay[i].score != c.Score {
				t.Fatalf("%s[%d] failed rule replay", prev, i)
			}
		}
		if got := e.Associate(prev); !slices.Equal(got, baseline) {
			t.Fatalf("shadow changed %s", prev)
		}
		count += uint64(len(rows))
		if e.AssocRankStatus().ScoredRows != count {
			t.Fatalf("shadow did not score the whole pool for %s", prev)
		}
		e.SetAssocRankMode(AssocRankEnabled)
		for i, r := range rows {
			delta := float64(r.ModelScore) - float64(rows[0].ModelScore)
			score := r.BaseScore + max(-100.0, min(100.0, delta))
			replay[i] = assocScored{word: r.Word, score: score, cost: -score}
			changedScore = changedScore || score != r.BaseScore
		}
		sortAssocCandidates(replay)
		diversifyAssocRanked(replay, cfg.MaxCandidates)
		enabled := e.Associate(prev)
		if len(enabled) != len(baseline) {
			t.Fatalf("model changed the display count for %s", prev)
		}
		for i, c := range enabled {
			if replay[i].word != c.Word || replay[i].score != c.Score {
				t.Fatalf("%s[%d] model replay mismatch", prev, i)
			}
		}
		count += uint64(len(rows))
		e.SetAssocRankMode(AssocRankOff)
		if got := e.Associate(prev); !slices.Equal(got, baseline) {
			t.Fatalf("disable did not restore %s", prev)
		}
	}
	if !beyondLimit || !merged || !varied || !changedScore {
		t.Fatal("missing full-pool, merged or nonconstant real IMAR coverage")
	}
	for _, kind := range []string{"phrase", "conversation", "imca", "imcb"} {
		if !seenKinds[kind] {
			t.Errorf("missing real source %s", kind)
		}
	}
	t.Logf("public IMAR scored %d rows across export, shadow and enabled runs", count)
}

func TestAssocRankPublicWeightReplacement(t *testing.T) {
	const model = "imecore_assoc_rank.bin"
	weights, err := os.ReadFile(filepath.Join("..", "dicts", model))
	if os.IsNotExist(err) {
		t.Skip("public IMAR not installed")
	}
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.WriteFile(filepath.Join(dir, "imecore_dict.bin"), buildRichIMCDv1Fixture(), 0600); err != nil {
		t.Fatal(err)
	}
	e := NewEngine(DefaultConfig())
	defer e.Close()
	e.SetAssocRankMode(AssocRankShadow)
	snapshot := func() []AssocSample {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, model), weights, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := e.LoadDataDir(dir); err != nil {
			t.Fatal(err)
		}
		rows := e.ExtractAssocSamples("你")
		if len(rows) != 2 || !rows[0].Scored || !rows[1].Scored {
			t.Fatalf("model not active: %+v", e.AssocRankStatus())
		}
		return rows
	}
	before := snapshot()
	base := e.Associate("你")
	// Flip only the final layer, including its bias, in the temporary copy.
	for i := len(weights) - 4*(assocH2+1); i < len(weights); i += 4 {
		weights[i+3] ^= 0x80
	}
	after := snapshot()
	if before[0].ModelScore == 0 && before[1].ModelScore == 0 {
		t.Fatal("zero scores do not test replacement")
	}
	for i := range before {
		if before[i].ModelScore != -after[i].ModelScore || before[i].Features != after[i].Features {
			t.Fatalf("replacement failed: %+v -> %+v", before[i], after[i])
		}
	}
	if !slices.Equal(base, e.Associate("你")) {
		t.Fatal("shadow weight replacement altered rules")
	}
}

// Construct two valid IMAR files differing only in the sign of the output.
// Their only active path is the candidate cost feature.
func assocRankFixture(sign float32) []byte {
	b := []byte("IMAR")
	for _, h := range []uint32{1, 16, 32, 16} {
		b = binary.LittleEndian.AppendUint32(b, h)
	}
	for i := 0; i < 1089; i++ {
		var v float32
		switch i {
		case 2, 16*32 + 32:
			v = 1
		case 16*32 + 32 + 32*16 + 16:
			v = sign
		}
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(v))
	}
	return b
}

func TestAssocRankReloadFallbackAndProtection(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	write := func(name string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("imecore_dict.bin", buildRichIMCDv1Fixture())
	e := NewEngine(DefaultConfig())
	defer e.Close()
	load := func() {
		t.Helper()
		if _, err := e.LoadDataDir(dir); err != nil {
			t.Fatal(err)
		}
		if e.AssocRankStatus().ScoredRows != 0 {
			t.Fatal("load did not reset counter")
		}
	}
	e.SetAssocRankMode(AssocRankEnabled)
	load()
	if s := e.AssocRankStatus(); s.Loaded || !strings.Contains(s.Diagnostic, "missing") {
		t.Fatalf("missing model status %+v", s)
	}
	baseline := e.Associate("你")
	// The phrase score cap ties the two rows, so UTF-8 order wins.
	if len(baseline) != 2 || baseline[0].Word != "哈" || baseline[1].Word != "好" {
		t.Fatalf("missing model lost rule order: %v", baseline)
	}
	path := "imecore_assoc_rank.bin"
	write(path, assocRankFixture(-1))
	load()
	e.SetAssocRankMode(AssocRankShadow)
	rows := e.ExtractAssocSamples("你")
	if len(rows) != 2 || !rows[0].Scored || rows[0].ModelScore != -rows[0].Features[2] {
		t.Fatalf("negative model: %v", rows)
	}
	if got := e.Associate("你"); !slices.Equal(got, baseline) {
		t.Fatal("shadow order changed")
	}
	e.SetAssocRankMode(AssocRankEnabled)
	if err := e.SetAssocRankBlend(1e6, 2000); err != nil {
		t.Fatal(err)
	}
	if got := e.Associate("你"); got[0].Word != "好" || got[0].Score != baseline[1].Score+2000 {
		t.Fatalf("expected bounded swap: %v", got)
	}
	write(path, assocRankFixture(1))
	load()
	positive := e.ExtractAssocSamples("你")
	if len(positive) != 2 || positive[0].ModelScore != -rows[0].ModelScore || positive[0].Features != rows[0].Features || rows[0].Word != "哈" || rows[0].Sources[0].RawWord != "哈" {
		t.Fatalf("wrong replacement or stale memory: %+v", positive)
	}
	if got := e.Associate("你"); got[0].Word != "哈" {
		t.Fatal("replacement did not restore first word")
	}
	if err := e.SetAssocRankBlend(0, 100); err != nil || !slices.Equal(e.Associate("你"), baseline) {
		t.Fatal("zero blend changed scores")
	}
	e.SetAssocRankBlend(1e6, 2000)
	if e.SetAssocRankBlend(math.NaN(), 1) == nil || e.SetAssocRankBlend(1, math.Inf(1)) == nil || e.SetAssocRankMode(99) == nil {
		t.Fatal("invalid controls accepted")
	}
	unmodified := e.ExtractAssocSamples("你")
	guard := func(prev2 string) {
		t.Helper()
		e.SetAssocRankMode(AssocRankOff)
		want := e.AssociateWithContext(prev2, "你")
		e.SetAssocRankMode(AssocRankEnabled)
		before := e.AssocRankStatus().ScoredRows
		if got := e.AssociateWithContext(prev2, "你"); len(want) == 0 || !slices.Equal(got, want) || e.AssocRankStatus().ScoredRows != before {
			t.Fatalf("protected path scored or changed %q: %v -> %v", prev2, want, got)
		}
	}
	guard("今天")
	e.LearnPinyin("哈", "ha")
	guard("")
	e.UserDict().LearnWithContext("你", "新词", []string{"xin", "ci"})
	guard("")
	if !assocHasAny(e.Associate("你"), 3, "新词") {
		t.Fatal("missing personal continuation")
	}
	if got := e.ExtractAssocSamples("你"); !reflect.DeepEqual(got, unmodified) {
		t.Fatal("export included user data")
	}
	for _, bad := range [][]byte{[]byte("IMAR"), assocRankFixture(float32(math.NaN())), assocRankFixture(float32(math.Inf(1)))} {
		write(path, bad)
		load()
		if s := e.AssocRankStatus(); s.Loaded || s.Diagnostic == "" {
			t.Fatalf("invalid model status %+v", s)
		}
		cfg := e.Config()
		cfg.DisablePersonalization = true
		e.SetConfig(cfg)
		if !slices.Equal(e.Associate("你"), baseline) {
			t.Fatal("corrupt model changed rules")
		}
		if got := e.ExtractAssocSamples("你"); len(got) != 2 || got[0].Scored || got[0].Features != rows[0].Features {
			t.Fatalf("invalid model export: %+v", got)
		}
	}
}

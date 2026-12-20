package imecore

// mlp_rerank_test.go — 基于 Engine.mlp 与 dicts/ 预编译词典的 MLP 重排集成差异测试与性能冒烟。

import (
	"math"
	"sort"
	"testing"
	"time"
)

func wordsOf(cands []Candidate) []string {
	out := make([]string, len(cands))
	for i, c := range cands {
		out[i] = c.Word
	}
	return out
}

func diffIndices(on, off []Candidate) []int {
	n := len(on)
	if len(off) < n {
		n = len(off)
	}
	var idx []int
	for i := 0; i < n; i++ {
		if on[i].Word != off[i].Word {
			idx = append(idx, i)
		}
	}
	return idx
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func convertBothStates(eng *Engine, in string) (off, on []Candidate) {
	eng.SetRerankEnabled(false)
	off = eng.Convert(in)
	eng.SetRerankEnabled(true)
	on = eng.Convert(in)
	return off, on
}

func loadRealEngineWithMLP(t *testing.T) *Engine {
	t.Helper()
	p := rerankModelFile(t)
	eng := loadRealEngine(t)
	if !eng.Stats().HasMLP {
		if err := eng.LoadMLP(p); err != nil {
			t.Fatalf("eng.LoadMLP(%s): %v", p, err)
		}
	}
	eng.SetRerankEnabled(true)
	return eng
}

// TestRerankConvertOrderDifferWithModelOnOff 核心集成断言（dicts/ 预编译词典）：
// 同一 Engine 在重排 ON/OFF 两态下，beijingdaxue 输出顺序必须真实不同，
// 同时 top-1 锁定基线「北京大学」，尾部候选分数证明 MLP 覆盖写生效。
func TestRerankConvertOrderDifferWithModelOnOff(t *testing.T) {
	eng := loadRealEngineWithMLP(t)
	defer eng.SetRerankEnabled(false)

	off, on := convertBothStates(eng, "beijingdaxue")
	if len(on) == 0 || len(off) == 0 {
		t.Fatalf("beijingdaxue: on=%d off=%d, want both non-empty", len(on), len(off))
	}
	if len(on) != len(off) {
		t.Fatalf("beijingdaxue: len(on)=%d != len(off)=%d", len(on), len(off))
	}

	diffs := diffIndices(on, off)
	if len(diffs) == 0 {
		t.Fatalf("Convert(beijingdaxue) identical with rerank ON/OFF: MLP is NOT participating; on=%v", wordsOf(on))
	}
	if diffs[0] == 0 {
		t.Fatalf("top-1 changed with rerank ON/OFF: on=%q off=%q", on[0].Word, off[0].Word)
	}
	if len(diffs) < 1 {
		t.Errorf("on/off diff count = %d, want >= 1 (diffs=%v)", len(diffs), diffs)
	}
	if on[0].Word != "北京大学" || off[0].Word != "北京大学" {
		t.Fatalf("top-1 mismatch: on=%q off=%q, want 北京大学", on[0].Word, off[0].Word)
	}
	if on[2].Word != "背景大学" || off[2].Word != "北京大雪" {
		t.Errorf("anchor idx2 mismatch: on=%q off=%q, want 背景大学 / 北京大雪", on[2].Word, off[2].Word)
	}
	if math.IsNaN(on[2].Score) || math.IsInf(on[2].Score, 0) || on[2].Score == off[2].Score {
		t.Fatalf("idx2 score evidence failed: on=%v off=%v", on[2].Score, off[2].Score)
	}
	if off[2].Score <= 0 || math.Abs(on[2].Score) > 2000 {
		t.Fatalf("idx2 score magnitude out of band: on=%v off=%v", on[2].Score, off[2].Score)
	}

	shared := 0
	offSet := make(map[string]bool, len(off))
	for _, c := range off {
		offSet[c.Word] = true
	}
	for _, c := range on {
		if offSet[c.Word] {
			shared++
		}
	}
	if shared < len(on)/2 {
		t.Errorf("shared candidate ratio = %d/%d, want >= 1/2", shared, len(on))
	}
}

func TestRerankConvertOrderDifferMultiInputs(t *testing.T) {
	eng := loadRealEngineWithMLP(t)
	defer eng.SetRerankEnabled(false)

	cases := []struct {
		in        string
		wantDiff  bool
		wantTopOn string
	}{
		{"beijingdaxue", true, "北京大学"},
		{"wodeshili", true, "我的实力"},
		{"nihao", true, "你好"},
		{"zhongguo", true, "中国"},
		{"rengongzhineng", true, "人工智能"},
	}
	differCount := 0
	for _, c := range cases {
		off, on := convertBothStates(eng, c.in)
		if len(on) == 0 || len(off) == 0 {
			t.Fatalf("%s: empty candidates", c.in)
		}
		diffs := diffIndices(on, off)
		hasDiff := len(diffs) > 0
		if hasDiff != c.wantDiff {
			t.Errorf("%s: hasDiff=%v (diffs=%v), want %v", c.in, hasDiff, diffs, c.wantDiff)
			continue
		}
		if on[0].Word != off[0].Word || on[0].Word != c.wantTopOn {
			t.Errorf("%s: top-1 on=%q off=%q, want %q", c.in, on[0].Word, off[0].Word, c.wantTopOn)
		}
		if hasDiff {
			differCount++
		}
	}
	if differCount < 2 {
		t.Fatalf("only %d inputs differed, want >= 2", differCount)
	}
}

func TestStandardRegressionsTop1WithRerankOn(t *testing.T) {
	eng := loadRealEngineWithMLP(t)
	defer eng.SetRerankEnabled(false)

	for _, c := range []struct{ in, want string }{
		{"nihao", "你好"},
		{"jintiantianqihenhao", "今天天气很好"},
		{"beijingdaxue", "北京大学"},
		{"rengongzhineng", "人工智能"},
	} {
		got := eng.Convert(c.in)
		if len(got) == 0 || got[0].Word != c.want {
			t.Errorf("Convert(%q) rerank ON = %+v, want %q", c.in, wordsOf(got), c.want)
		}
		for i, cand := range got {
			if math.IsNaN(cand.Score) || math.IsInf(cand.Score, 0) {
				t.Fatalf("Convert(%q)[%d].Score = %v, want finite", c.in, i, cand.Score)
			}
		}
	}
}

func TestRerankConvertDeterminism(t *testing.T) {
	eng := loadRealEngineWithMLP(t)
	defer eng.SetRerankEnabled(false)

	for _, in := range []string{"beijingdaxue", "wodeshili", "nihao", "shuru"} {
		eng.SetRerankEnabled(true)
		a := wordsOf(eng.Convert(in))
		b := wordsOf(eng.Convert(in))
		if !equalStrings(a, b) {
			t.Fatalf("%s (rerank ON): nondeterministic: %v vs %v", in, a, b)
		}
		eng.SetRerankEnabled(false)
		c := wordsOf(eng.Convert(in))
		e := wordsOf(eng.Convert(in))
		if !equalStrings(c, e) {
			t.Fatalf("%s (rerank OFF): nondeterministic: %v vs %v", in, c, e)
		}
	}
}

var smokeBenchInputs = []string{
	"jintiantianqihenhao",
	"woshishurufadeshili",
	"rengongzhinengdezuoyong",
	"beijingdaxuedexuesheng",
	"zhongguorenmingongheguo",
	"shenmeshihounengwancheng",
	"tianqiyubaoshishizhun",
	"xianzaijidianzhongle",
	"qingshuruniandexingming",
	"wangluoanquanyanshi",
}

func TestRerankAllStandardInputsFinite(t *testing.T) {
	eng := loadRealEngineWithMLP(t)
	defer eng.SetRerankEnabled(false)

	for _, enabled := range []bool{true, false} {
		eng.SetRerankEnabled(enabled)
		for _, in := range smokeBenchInputs {
			for _, c := range eng.Convert(in) {
				if math.IsNaN(c.Score) || math.IsInf(c.Score, 0) {
					t.Fatalf("enabled=%v Convert(%q) word=%q Score=%v", enabled, in, c.Word, c.Score)
				}
			}
		}
	}
}

func TestRerankOffPathKeepsBaselineSemantics(t *testing.T) {
	eng := loadRealEngineWithMLP(t)
	defer eng.SetRerankEnabled(false)

	eng.SetRerankEnabled(false)
	off := eng.Convert("beijingdaxue")
	if len(off) == 0 {
		t.Fatal("beijingdaxue: empty in OFF mode")
	}
	var fullScores []float64
	for i, c := range off {
		if c.Score <= 0 {
			t.Errorf("OFF idx%d word=%q Score=%v, want > 0", i, c.Word, c.Score)
		}
		if c.Full {
			fullScores = append(fullScores, c.Score)
		}
	}
	if !sort.SliceIsSorted(fullScores, func(i, j int) bool { return fullScores[i] > fullScores[j] }) {
		t.Errorf("OFF full scores not descending: %v", fullScores)
	}

	eng.SetRerankEnabled(true)
	on := eng.Convert("beijingdaxue")
	if on[2].Score == off[2].Score {
		t.Fatalf("on[2].Score == off[2].Score == %v: ON/OFF indistinguishable", on[2].Score)
	}
}

const smokeMaxRatio = 10.0

func runEngineBatch(eng *Engine, inputs []string) (time.Duration, int) {
	start := time.Now()
	total := 0
	for _, in := range inputs {
		total += len(eng.Convert(in))
	}
	return time.Since(start), total
}

func TestRerankPerfSmokeGate(t *testing.T) {
	eng := loadRealEngineWithMLP(t)
	defer eng.SetRerankEnabled(false)

	eng.SetRerankEnabled(true)
	runEngineBatch(eng, smokeBenchInputs)
	eng.SetRerankEnabled(false)
	runEngineBatch(eng, smokeBenchInputs)

	const rounds = 3
	bestOn, bestOff := time.Duration(math.MaxInt64), time.Duration(math.MaxInt64)
	candOn, candOff := 0, 0
	for r := 0; r < rounds; r++ {
		eng.SetRerankEnabled(true)
		tOn, cOn := runEngineBatch(eng, smokeBenchInputs)
		if tOn < bestOn {
			bestOn, candOn = tOn, cOn
		}
		eng.SetRerankEnabled(false)
		tOff, cOff := runEngineBatch(eng, smokeBenchInputs)
		if tOff < bestOff {
			bestOff, candOff = tOff, cOff
		}
	}

	if candOn == 0 || candOff == 0 || candOn != candOff {
		t.Fatalf("candidate totals differ: on=%d off=%d", candOn, candOff)
	}
	ratio := float64(bestOn) / float64(bestOff)
	t.Logf("perf smoke: rerank ON = %v, OFF = %v, ratio = %.3fx (threshold %.1fx, batch=%d candidates)",
		bestOn, bestOff, ratio, smokeMaxRatio, candOn)
	if ratio >= smokeMaxRatio {
		t.Fatalf("rerank slowdown = %.3fx (ON=%v OFF=%v) >= %.1fx", ratio, bestOn, bestOff, smokeMaxRatio)
	}
}

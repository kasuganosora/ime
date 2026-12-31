package imecore

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	stressEngOnce sync.Once
	stressEng     *Engine
	stressEngErr  error
)

func loadStressEngine(tb testing.TB) *Engine {
	tb.Helper()
	stressEngOnce.Do(func() {
		dir := filepath.Join("..", "dicts")
		if _, err := os.Stat(filepath.Join(dir, "imecore_dict.bin")); err != nil {
			stressEngErr = err
			return
		}
		eng := NewEngine(DefaultConfig())
		if _, err := eng.LoadDataDir(dir); err != nil {
			stressEngErr = err
			return
		}
		stressEng = eng
	})
	if stressEngErr != nil || stressEng == nil {
		tb.Skipf("real dicts unavailable: %v", stressEngErr)
	}
	return stressEng
}

func loadSharedDictEngine(tb testing.TB) *Engine {
	tb.Helper()
	if t, ok := tb.(*testing.T); ok {
		return loadRealEngine(t)
	}
	return loadStressEngine(tb)
}

func BenchmarkConvertShort(b *testing.B) {
	eng := loadSharedDictEngine(b)
	queries := []string{"nihao", "zhongguo", "woshi", "shijian", "xiexie"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = eng.Convert(queries[i%len(queries)])
	}
}

func BenchmarkConvertMedium(b *testing.B) {
	eng := loadSharedDictEngine(b)
	queries := []string{"beijingdaxue", "rengongzhineng", "tianqiyubao", "zhongguorenmin", "shenmeshihou"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = eng.Convert(queries[i%len(queries)])
	}
}

func BenchmarkConvertLongSentence(b *testing.B) {
	eng := loadSharedDictEngine(b)
	queries := []string{
		"jintiantianqihenhao",
		"womenyiqiqubeijingdaxue",
		"jintiantianqihenhaowomenyiqiquwan",
		"zhonghuarenmingongheguo",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = eng.Convert(queries[i%len(queries)])
	}
}

func BenchmarkConvertAdversarial(b *testing.B) {
	eng := loadSharedDictEngine(b)
	queries := []string{
		"xianxianganxianxiangan",
		"zhzhzhzhzhzhzhzh",
		"aaaaaaaaaaaaaaaaaaaa",
		"jintiantianqihenhaowomenyiqiqugongyuanwanba",
		"changchangzhangzhangshangshang",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = eng.Convert(queries[i%len(queries)])
	}
}

func BenchmarkSessionTyping(b *testing.B) {
	eng := loadSharedDictEngine(b)
	sess := eng.NewSession()
	input := "jintiantianqihenhao"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sess.Reset()
		for j := 0; j < len(input); j++ {
			sess.PushKey(input[j])
		}
		_ = sess.State()
	}
}

func BenchmarkConvertParallel(b *testing.B) {
	eng := loadSharedDictEngine(b)
	queries := []string{
		"nihao", "zhongguo", "beijingdaxue", "rengongzhineng",
		"tianqiyubao", "jintiantianqihenhao", "zhongguorenmin", "shenmeshihou",
	}
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		idx := 0
		for pb.Next() {
			_ = eng.Convert(queries[idx%len(queries)])
			idx++
		}
	})
}

func TestStressAdversarialInputs(t *testing.T) {
	eng := loadSharedDictEngine(t)
	cases := []struct {
		name  string
		input string
	}{
		{"ambiguous_xian", strings.Repeat("xian", 10)},
		{"ambiguous_an", strings.Repeat("angan", 10)},
		{"repeated_a", strings.Repeat("a", 64)},
		{"repeated_zh", strings.Repeat("zh", 32)},
		{"repeated_sh", strings.Repeat("sh", 32)},
		{"fuzzy_chain", "zongguorenmingongheguobeijingdaxuerengongzhineng"},
		{"long_sentence_60", "jintiantianqihenhaowomenyiqiqubeijingdaxuekanfengjinghaobuhao"},
		{"max_128_chars", strings.Repeat("nihao", 25) + "nih"},
		{"invalid_gibberish", strings.Repeat("vqx", 40)},
		{"many_apostrophes", strings.Repeat("a'", 40)},
		{"single_initials", "zgrnghgbdxrgznjttqhh"},
	}

	for _, tc := range cases {
		start := time.Now()
		cands := eng.Convert(tc.input)
		dur := time.Since(start)
		t.Logf("%-20s len=%3d cands=%2d dur=%v", tc.name, len(tc.input), len(cands), dur.Round(time.Microsecond))
		if dur > stressAdversarialBudget {
			t.Errorf("%s took %v (> %v)", tc.name, dur, stressAdversarialBudget)
		}
	}
}

func TestStressConcurrentConvertLearnSession(t *testing.T) {
	eng := loadSharedDictEngine(t)

	// Seed a separate Engine copy or test with UserDict pressure on a lightweight engine + real engine.
	// On real engine, test concurrent read/session/convert + latency percentiles.
	queries := []string{
		"nihao", "zhongguo", "beijingdaxue", "rengongzhineng",
		"tianqiyubao", "jintiantianqihenhao", "zhongguorenmin",
		"shenmeshihou", "womenshi", "xianggang", "shanghaishizhongxin",
	}

	const workers = 8
	const itersPerWorker = 100
	latencies := make([][]time.Duration, workers)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		latencies[w] = make([]time.Duration, 0, itersPerWorker)
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			sess := eng.NewSession()
			for i := 0; i < itersPerWorker; i++ {
				q := queries[(id*7+i)%len(queries)]
				t0 := time.Now()
				sess.SetInput(q)
				st := sess.State()
				if len(st.Candidates) == 0 {
					t.Errorf("worker %d query %q got 0 candidates", id, q)
				}
				if i%5 == 0 && len(st.Candidates) > 0 {
					sess.PageNext()
					sess.Backspace()
				}
				sess.Reset()
				latencies[id] = append(latencies[id], time.Since(t0))
			}
		}(w)
	}
	wg.Wait()

	all := make([]time.Duration, 0, workers*itersPerWorker)
	for _, ls := range latencies {
		all = append(all, ls...)
	}
	sort.Slice(all, func(i, j int) bool { return all[i] < all[j] })
	p50 := all[len(all)*50/100]
	p95 := all[len(all)*95/100]
	p99 := all[len(all)*99/100]
	maxLat := all[len(all)-1]
	t.Logf("concurrent (%d workers x %d ops): p50=%v p95=%v p99=%v max=%v",
		workers, itersPerWorker,
		p50.Round(time.Microsecond), p95.Round(time.Microsecond),
		p99.Round(time.Microsecond), maxLat.Round(time.Microsecond))
}

func TestStressLargeUserDictWithRerank(t *testing.T) {
	eng := NewEngine(DefaultConfig())
	eng.AddWord("你好", []string{"ni", "hao"}, 95, SourceSys)
	eng.AddWord("中国", []string{"zhong", "guo"}, 95, SourceSys)
	eng.AddWord("北京", []string{"bei", "jing"}, 95, SourceSys)
	mlpPath := filepath.Join("..", "dicts", "imecore_rerank.bin")
	if _, err := os.Stat(mlpPath); err == nil {
		_ = eng.LoadMLP(mlpPath)
	}

	// Simulate 10,000 learned user words (heavy long-term user).
	for i := 0; i < 10000; i++ {
		w := fmt.Sprintf("词%d", i)
		eng.Learn(w, []string{"ni", "hao"})
	}

	start := time.Now()
	const N = 200
	for i := 0; i < N; i++ {
		_ = eng.Convert("nihao")
	}
	avg := time.Since(start) / N
	t.Logf("10k UserDict Convert(nihao) avg=%v", avg.Round(time.Microsecond))
	if avg > 10*time.Millisecond {
		t.Errorf("10k UserDict Convert too slow: avg=%v (> 10ms)", avg)
	}
}

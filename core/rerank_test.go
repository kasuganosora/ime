package imecore

// rerank_test.go — MLP 层内重排器与 Engine.mlp 生命周期单元测试：
//   1) Engine.LoadMLP 加载与失败降级（无全局状态污染）；
//   2) MLP 分数覆盖写与降序重排；
//   3) 层内 top-1 保护门回退语义；
//   4) SetRerankEnabled / UnloadMLP 切换；
//   5) 多 Engine / 多 goroutine 并发重排（-race 验证）。

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func rerankModelFile(t *testing.T) string {
	t.Helper()
	p := filepath.Join("..", "dicts", "imecore_rerank.bin")
	if _, err := os.Stat(p); err != nil {
		t.Skip("imecore_rerank.bin not available")
	}
	return p
}

func loadMLPForTest(t *testing.T) *RerankMLP {
	t.Helper()
	m, err := LoadMLP(rerankModelFile(t))
	if err != nil {
		t.Fatalf("LoadMLP: %v", err)
	}
	return m
}

func TestEngineLoadMLPAndDegrade(t *testing.T) {
	p := rerankModelFile(t)
	eng := NewEngine(DefaultConfig())
	eng.AddWord("你好", []string{"ni", "hao"}, 98, SourceSys)
	eng.AddWord("您好", []string{"ni", "hao"}, 90, SourceSys)

	// 未加载 MLP：传统正分数
	base := eng.Convert("nihao")
	if len(base) == 0 || base[0].Word != "你好" || base[0].Score <= 0 {
		t.Fatalf("baseline nihao = %+v, want 你好 with traditional positive score", base)
	}
	if eng.Stats().HasMLP {
		t.Fatal("HasMLP should be false before LoadMLP")
	}

	// 加载成功：排序键被 MLP 覆盖写
	if err := eng.LoadMLP(p); err != nil {
		t.Fatalf("LoadMLP: %v", err)
	}
	if !eng.Stats().HasMLP {
		t.Fatal("HasMLP should be true after LoadMLP")
	}
	on := eng.Convert("nihao")
	if len(on) == 0 || on[0].Word != "你好" {
		t.Fatalf("rerank on nihao = %+v, want 你好", on)
	}
	if on[0].Score == base[0].Score {
		t.Fatalf("rerank on Score = %v, want MLP output distinct from traditional score %v", on[0].Score, base[0].Score)
	}

	// SetRerankEnabled(false) 关闭重排但不卸载权重
	eng.SetRerankEnabled(false)
	if !eng.Stats().HasMLP {
		t.Fatal("HasMLP should stay true when rerank disabled")
	}
	off := eng.Convert("nihao")
	if len(off) == 0 || off[0].Score <= 0 {
		t.Fatalf("rerank disabled Score = %v, want traditional positive score", off)
	}

	// 注入坏路径失败：自动清空模型并优雅降级
	eng.SetRerankEnabled(true)
	if err := eng.LoadMLP(filepath.Join("..", "dicts", "no-such-model.bin")); err == nil {
		t.Fatal("LoadMLP on missing file should return error")
	}
	if eng.Stats().HasMLP {
		t.Fatal("HasMLP should be false after failed LoadMLP")
	}
	degraded := eng.Convert("nihao")
	if len(degraded) == 0 || degraded[0].Word != "你好" || degraded[0].Score <= 0 {
		t.Fatalf("degraded Convert = %+v, want baseline positive score", degraded)
	}
}

func TestRerankLayerReordersByMLPScore(t *testing.T) {
	m := loadMLPForTest(t)
	list := []Candidate{
		{Word: "优", Pinyin: "you", Score: 5.0, Src: SourceSys},
		{Word: "劣", Pinyin: "lie", Score: 3.9, Src: SourceSys},
		{Word: "中", Pinyin: "zhong", Score: 3.8, Src: SourceSys},
	}
	feats := []FeatEntry{
		{Word: "优", Pinyin: "you", Src: SourceSys, RuneCount: 1, SylCount: 1, RawCost: 454, PathCosts: []int{454}},
		{Word: "劣", Pinyin: "lie", Src: SourceSys, RuneCount: 1, SylCount: 1, RawCost: 2046, PathCosts: []int{2046}},
		{Word: "中", Pinyin: "zhong", Src: SourceSys, RuneCount: 1, SylCount: 1, RawCost: 500, PathCosts: []int{500}},
	}
	if !rerankLayer(list, feats, m) {
		t.Fatal("rerankLayer returned false, want active")
	}
	if list[0].Word != "优" {
		t.Fatalf("top = %q, want 优", list[0].Word)
	}
	if list[1].Word != "中" || list[2].Word != "劣" {
		t.Fatalf("tail = [%q %q], want frequency-monotonic [中(cost=500) 劣(cost=2046)]", list[1].Word, list[2].Word)
	}
	if list[1].Score == 3.9 {
		t.Fatalf("score of 中 = %v, want overwritten MLP score", list[1].Score)
	}
}

func TestRerankTop1ProtectionGate(t *testing.T) {
	m := loadMLPForTest(t)
	list := []Candidate{
		{Word: "罕", Pinyin: "han", Score: 5.0, Src: SourceSys, Aligned: true},
		{Word: "优", Pinyin: "han", Score: 4.0, Src: SourceSys, Aligned: true},
		{Word: "中", Pinyin: "han", Score: 3.0, Src: SourceSys, Aligned: true},
	}
	feats := []FeatEntry{
		{Word: "罕", Pinyin: "han", Src: SourceSys, RuneCount: 1, SylCount: 1, RawCost: 2046, PathCosts: []int{2046}},
		{Word: "优", Pinyin: "han", Src: SourceSys, RuneCount: 1, SylCount: 1, RawCost: 454, PathCosts: []int{454}, UserCount: 32},
		{Word: "中", Pinyin: "han", Src: SourceSys, RuneCount: 1, SylCount: 1, RawCost: 900, PathCosts: []int{900}},
	}
	if rerankLayer(list, feats, m) {
		t.Fatal("rerankLayer should roll back when MLP changes top-1 across a >0.35 Viterbi margin")
	}
	if list[0].Word != "罕" || list[1].Word != "优" || list[2].Word != "中" {
		t.Fatalf("gate must restore baseline order, got [%q %q %q]", list[0].Word, list[1].Word, list[2].Word)
	}
	if list[0].Score != 5.0 || list[1].Score != 4.0 || list[2].Score != 3.0 {
		t.Fatalf("gate must restore traditional scores, got %v/%v/%v", list[0].Score, list[1].Score, list[2].Score)
	}
}

func TestRerankMultiEngineIsolationAndRaceSafety(t *testing.T) {
	p := rerankModelFile(t)

	engOn := testSessionEngine()
	if err := engOn.LoadMLP(p); err != nil {
		t.Fatalf("engOn.LoadMLP: %v", err)
	}
	engOff := testSessionEngine()

	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				if id%2 == 0 {
					engOn.Learn("自定义", []string{"zi", "ding", "yi"})
					got := engOn.Convert("nihao")
					if len(got) == 0 || got[0].Word != "你好" {
						t.Errorf("engOn Convert mismatch: %+v", got)
					}
				} else {
					got := engOff.Convert("nihao")
					if len(got) == 0 || got[0].Word != "你好" || got[0].Score <= 0 {
						t.Errorf("engOff Convert mismatch (leaked global state?): %+v", got)
					}
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestRegressionTopsUnchangedWithRerank(t *testing.T) {
	m := loadMLPForTest(t)
	d := testDict()
	for _, c := range []struct{ in, want string }{
		{"nihao", "你好"}, {"nihaoma", "你好吗"}, {"zhongguo", "中国"},
		{"jintian", "今天"}, {"kuaile", "快乐"}, {"hulue", "忽略"},
	} {
		got := ConvertWithMLP(c.in, d, nil, m)
		if len(got) == 0 || got[0].Word != c.want {
			top := ""
			if len(got) > 0 {
				top = got[0].Word
			}
			t.Errorf("%s top = %q, want %s", c.in, top, c.want)
		}
	}
}

package imecore

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

var (
	realEngOnce sync.Once
	realEng     *Engine
	realEngErr  error
)

func loadRealEngine(t *testing.T) *Engine {
	t.Helper()
	realEngOnce.Do(func() {
		dir := filepath.Join("..", "dicts")
		if _, err := os.Stat(filepath.Join(dir, "imecore_dict.bin")); err != nil {
			realEngErr = err
			return
		}
		eng := NewEngine(DefaultConfig())
		if _, err := eng.LoadDataDir(dir); err != nil {
			realEngErr = err
			return
		}
		realEng = eng
	})
	if realEngErr != nil {
		t.Skipf("dicts not available: %v", realEngErr)
	}
	return realEng
}

func TestNativeDictLoadAndBigramMapping(t *testing.T) {
	eng := loadRealEngine(t)
	st := eng.Stats()
	if st.DictEntries < 3000000 {
		t.Fatalf("loaded entries = %d, want >= 3000000", st.DictEntries)
	}
	if st.MaxSyl < 10 {
		t.Fatalf("maxSyl = %d, want >= 10", st.MaxSyl)
	}

	bg := eng.Dict().Bigram()
	for _, p := range [][2]string{
		{"中国", "人民"},
		{"人民", "共和国"},
		{"天气", "预报"},
		{"今天", "天气"},
		{"北京", "大学"},
	} {
		if c := bg.BigramCost(p[0], p[1]); c >= DefaultBigramCost {
			t.Errorf("BigramCost(%q, %q) = %v, want cheaper than fallback %v", p[0], p[1], c, DefaultBigramCost)
		}
	}
}

func TestRealDictCoreRegressions(t *testing.T) {
	eng := loadRealEngine(t)
	for _, c := range []struct{ in, want string }{
		{"nihao", "你好"},
		{"zhongguo", "中国"},
		{"jintian", "今天"},
		{"beijingdaxue", "北京大学"},
		{"tianqiyubao", "天气预报"},
		{"rengongzhineng", "人工智能"},
		{"jintiantianqihenhao", "今天天气很好"},
		{"zhongguorenmin", "中国人民"},
		{"chongqing", "重庆"},
	} {
		got := eng.Convert(c.in)
		if len(got) == 0 || got[0].Word != c.want {
			top := ""
			if len(got) > 0 {
				top = got[0].Word
			}
			t.Errorf("Convert(%q) top = %q, want %q", c.in, top, c.want)
		}
	}

	sess := eng.NewSession()
	sess.SetInput("jintiantianqi")
	idx := -1
	for i, c := range sess.AllCandidates() {
		if c.Word == "今天" {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Fatal("real dict session missing prefix candidate 今天")
	}
	r1 := sess.Select(idx)
	if !r1.Handled || r1.Done {
		t.Fatalf("partial select result = %+v", r1)
	}
	st := sess.State()
	if st.CommittedPrefix != "今天" || st.RawKeys != "tianqi" || len(st.Candidates) == 0 || st.Candidates[0].Word != "天气" {
		t.Fatalf("after partial select state = %+v", st)
	}
	r2 := sess.SelectOnPage(0)
	if !r2.Handled || !r2.Done || r2.Committed != "今天天气" {
		t.Fatalf("final commit = %+v, want 今天天气", r2)
	}
}

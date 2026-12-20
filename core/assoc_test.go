package imecore

import "testing"

func loadDictsEngine(t *testing.T) *Engine {
	t.Helper()
	return loadRealEngine(t)
}

func assocWords(cands []Candidate, n int) []string {
	if n > len(cands) {
		n = len(cands)
	}
	out := make([]string, n)
	for i := 0; i < n; i++ {
		out[i] = cands[i].Word
	}
	return out
}

func assocHasAny(cands []Candidate, n int, want ...string) bool {
	got := assocWords(cands, n)
	for _, w := range want {
		for _, g := range got {
			if g == w {
				return true
			}
		}
	}
	return false
}

func assocHasNone(cands []Candidate, n int, bad ...string) bool {
	got := assocWords(cands, n)
	for _, w := range bad {
		for _, g := range got {
			if g == w {
				return false
			}
		}
	}
	return true
}

func TestAssociateNextWordQuality(t *testing.T) {
	eng := loadDictsEngine(t)

	cases := []struct {
		prev    string
		wantAny []string
		reject  []string
	}{
		{"今天", []string{"的", "上午", "下午", "是"}, []string{"有雨滴", "早上八", "有雨"}},
		{"我们", []string{"的", "要", "可以"}, nil},
		{"中国", []string{"的", "人民", "特色"}, nil},
		{"谢谢", []string{"你", "大家", "你们", "您"}, []string{"谢"}},
		{"你好", []string{"吗", "啊", "呀"}, []string{"大的", "好"}},
		{"会议", []string{"的", "上", "精神"}, nil},
		{"数据", []string{"显示", "库"}, []string{"库的"}},
		{"手机", []string{"的", "短信", "应用"}, nil},
		{"明天", []string{"的"}, []string{"早上八"}},
		{"和", []string{"其他", "发展"}, []string{"谐", "平", "尚"}},
		{"了", []string{"一些", "自己", "许多"}, []string{"解"}},
		{"问题", []string{"的", "是"}, nil},
		{"可以", []string{"通过", "在", "说", "用"}, []string{"吗"}},
		{"软件", []string{"开发", "的"}, []string{"园"}},
		{"晚上", []string{"的", "在"}, nil},
		{"就", []string{"一定", "进一步"}, []string{"业"}},
		{"都", []string{"非常", "十分"}, nil},
		{"也", []string{"逐渐", "提出"}, nil},
		{"我", []string{"们"}, nil},
	}
	for _, tc := range cases {
		got := eng.Associate(tc.prev)
		if len(got) == 0 {
			t.Errorf("Associate(%q) returned no candidates", tc.prev)
			continue
		}
		if len(tc.wantAny) > 0 && !assocHasAny(got, 8, tc.wantAny...) {
			t.Errorf("Associate(%q) top8=%v, want one of %v", tc.prev, assocWords(got, 8), tc.wantAny)
		}
		if len(tc.reject) > 0 && !assocHasNone(got, 8, tc.reject...) {
			t.Errorf("Associate(%q) top8=%v, reject %v", tc.prev, assocWords(got, 8), tc.reject)
		}
	}
}

func TestAssociateIndependentEval(t *testing.T) {
	eng := loadDictsEngine(t)
	// Independent next-word checks written for this engine.
	items := []struct {
		prev string
		want []string
	}{
		{"今天", []string{"的", "上午", "下午"}},
		{"我们", []string{"的", "要"}},
		{"中国", []string{"的", "人民"}},
		{"谢谢", []string{"你们", "你", "大家"}},
		{"会议", []string{"的", "上"}},
		{"数据", []string{"显示", "库"}},
		{"手机", []string{"的", "短信"}},
		{"天气", []string{"预报", "变化"}},
		{"北京", []string{"市", "大学"}},
		{"上海", []string{"市"}},
		{"项目", []string{"的", "建设"}},
		{"软件", []string{"开发", "的"}},
		{"因为", []string{"他们", "我们"}},
		{"如果", []string{"没有", "我们"}},
		{"可以", []string{"通过", "在", "说", "用"}},
		{"没有", []string{"任何", "什么", "人"}},
		{"我", []string{"们"}},
		{"公司", []string{"的"}},
	}

	tri := eng.AssociateWithContext("今天", "天气")
	if len(tri) == 0 {
		t.Fatal("AssociateWithContext(今天, 天气) returned no candidates")
	}
	if !assocHasAny(tri, 8, "预报", "很好", "好") {
		t.Errorf("今天+天气 top8=%v, want a weather continuation", assocWords(tri, 8))
	}
	if len(tri) > 0 && tri[0].Word != "预报" && tri[0].Word != "很好" {
		t.Errorf("今天+天气 top1=%q, want 预报 or 很好", tri[0].Word)
	}
	ku := eng.AssociateWithContext("数据", "库")
	if !assocHasNone(ku, 8, "尔", "什", "洛") {
		t.Errorf("trigram 数据+库 top8=%v, reject place-name fragments", assocWords(ku, 8))
	}
	if !assocHasAny(ku, 8, "的", "建设", "系统") {
		t.Errorf("数据+库 top8=%v, want a database continuation", assocWords(ku, 8))
	}
	if len(ku) > 0 && ku[0].Word == "存" {
		t.Errorf("数据+库 top1=%q, 存 belongs to 库存 rather than 数据库", ku[0].Word)
	}
	women := eng.AssociateWithContext("因为", "我")
	if len(women) == 0 || women[0].Word != "们" {
		t.Errorf("因为+我 top=%v, want 们 first", assocWords(women, 8))
	}
	soft := eng.Associate("软件")
	dev, park := -1, -1
	for i, c := range soft {
		if c.Word == "开发" {
			dev = i
		}
		if c.Word == "园" {
			park = i
		}
	}
	if dev < 0 || dev >= 8 {
		t.Errorf("软件 top8=%v, want 开发", assocWords(soft, 8))
	}
	if park >= 0 && park < dev {
		t.Errorf("软件 ranked 园 ahead of 开发: %v", assocWords(soft, 8))
	}
	hit5 := 0
	for _, item := range items {
		got := eng.Associate(item.prev)
		if assocHasAny(got, 8, item.want...) {
			hit5++
			continue
		}
		t.Errorf("assoc %q top8=%v, want one of %v", item.prev, assocWords(got, 8), item.want)
	}
	if hit5*100/len(items) < 80 {
		t.Fatalf("association top-8 hit %d/%d, want >= 80%%", hit5, len(items))
	}
}

func TestAssociationLearnsWithinAttestedCandidates(t *testing.T) {
	base := loadDictsEngine(t)
	// Share the immutable dictionary but keep the feedback local to this test.
	e := NewEngine(DefaultConfig())
	e.dict, e.assoc = base.dict, base.assoc
	before := e.Associate("天气")
	if candidateRank(before, "变化") < 2 {
		t.Fatalf("expected 变化 below the first suggestion: %v", assocWords(before, 5))
	}
	for i := 0; i < 10; i++ {
		e.LearnPinyin("变化", "bian hua")
		e.LearnPinyin("自定义测试短语", "zi ding yi ce shi duan yu")
	}
	after := e.Associate("天气")
	if after[0].Word != "变化" || candidateRank(after, "自定义测试短语") != 0 {
		t.Fatalf("unexpected personalized results: %v", assocWords(after, 5))
	}
}

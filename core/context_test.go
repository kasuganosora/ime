package imecore

import (
	"strings"
	"testing"
)

func TestContextWordsSegmentsHostPrecedingText(t *testing.T) {
	eng := loadDictsEngine(t)
	prev2, prev1 := eng.ContextWords("今天天气很好")
	if prev2 != "天气" || prev1 != "很好" {
		t.Fatalf("ContextWords(今天天气很好) = (%q, %q), want (天气, 很好)", prev2, prev1)
	}
	prev2, prev1 = eng.ContextWords("请问，今天天气")
	if prev2 != "今天" || prev1 != "天气" {
		t.Fatalf("ContextWords(请问，今天天气) = (%q, %q), want (今天, 天气)", prev2, prev1)
	}
	prev2, prev1 = eng.ContextWords("")
	if prev2 != "" || prev1 != "" {
		t.Fatalf("empty context = (%q, %q)", prev2, prev1)
	}
}

func TestSessionHostContextAssociationAndRerank(t *testing.T) {
	eng := loadDictsEngine(t)

	idle := eng.NewSession()
	idle.SetContext("com.example.editor", "今天天气很好")
	st := idle.State()
	if !st.Associating || len(st.Candidates) == 0 {
		t.Fatalf("idle host context should start association, got %+v", st)
	}
	if !assocHasAny(idle.AllCandidates(), 8, "的", "呀", "啊", "吧", "了") {
		t.Fatalf("association after 很好 top8=%v", assocWords(idle.AllCandidates(), 8))
	}

	plain := eng.NewSession()
	plain.SetInput("shi")
	plainTop := assocWords(plain.AllCandidates(), 8)

	ctx := eng.NewSession()
	ctx.SetContext("com.example.editor", "我们")
	ctx.SetInput("shi")
	ctxTop := assocWords(ctx.AllCandidates(), 8)
	if strings.Join(plainTop, " ") == strings.Join(ctxTop, " ") {
		t.Fatalf("preceding 我们 should rerank shi candidates, both=%v", plainTop)
	}

	none := eng.ConvertWithContext("shi", "")
	withPrev := eng.ConvertWithContext("shi", "我们今天")
	if strings.Join(assocWords(none, 8), " ") == strings.Join(assocWords(withPrev, 8), " ") {
		t.Fatalf("ConvertWithContext should segment preceding text and change ranking")
	}
	if none[0].Word != "是" {
		t.Fatalf("Convert(shi) top1=%q, want 是", none[0].Word)
	}
	for _, prev := range []string{"我们", "今天天气很好", "很好"} {
		got := eng.ConvertWithContext("shi", prev)
		top := assocWords(got, 8)
		if !assocHasAny(got, 8, "是") {
			t.Fatalf("ConvertWithContext(shi, %q) top8=%v, 是 dropped out", prev, top)
		}
		if !assocHasNone(got, 8, "屎") {
			t.Fatalf("ConvertWithContext(shi, %q) top8=%v, 屎 entered top 8", prev, top)
		}
		if got[0].Word != "是" {
			t.Fatalf("ConvertWithContext(shi, %q) top1=%q, want 是", prev, got[0].Word)
		}
	}
}

func TestAssociateWithoutHostContextUnchangedByEmptySetContext(t *testing.T) {
	eng := loadDictsEngine(t)
	base := assocWords(eng.Associate("今天"), 8)

	sess := eng.NewSession()
	sess.SetContext("com.example.editor", "")
	sess.SetInput("jintian")
	res := sess.SelectOnPage(0)
	if !res.Done || res.Committed != "今天" {
		t.Fatalf("commit 今天 = %+v", res)
	}
	if st := sess.State(); st.Associating || st.Composing || len(sess.AllCandidates()) != 0 {
		t.Fatalf("commit should end without association, got %+v", st)
	}
	if len(base) == 0 {
		t.Fatal("Associate(今天) returned no candidates")
	}
}

func TestFocusRestoresAssociationAndBoundariesClearIt(t *testing.T) {
	s := loadDictsEngine(t).NewSession()
	const text = "今天天气很好"
	for i := 0; i < 2; i++ {
		s.SetContext("editor", text)
		if st := s.State(); !st.Associating || len(st.Candidates) == 0 {
			t.Fatalf("focus %d: no association for %q", i, text)
		}
		s.Reset()
	}
	for _, boundary := range []string{"", "。", "，", " ", "\n", "！"} {
		s.SetContext("editor", text)
		after := text + boundary
		if boundary == "" {
			after = ""
		}
		s.SetContext("editor", after)
		if st := s.State(); st.Composing || len(st.Candidates) != 0 {
			t.Errorf("stale candidates after %q: %+v", after, st)
		}
	}
}

func TestMultiSyllableAttestedContextPromotion(t *testing.T) {
	eng := loadDictsEngine(t)
	for _, tc := range []struct{ keys, prev, want string }{
		{"biancheng", "学习", "编程"},
		{"youyong", "去", "游泳"},
		{"huifu", "数据", "恢复"},
		{"renshi", "公司", "人事"},
	} {
		got := eng.ConvertWithContext(tc.keys, tc.prev)
		if len(got) == 0 || got[0].Word != tc.want {
			t.Errorf("ConvertWithContext(%q, %q) top = %v, want %s", tc.keys, tc.prev, assocWords(got, 5), tc.want)
		}
	}
}


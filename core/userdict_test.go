package imecore

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestCapacityKeepsFrequentAndPinnedWords(t *testing.T) {
	u := NewUserDict()
	if u.SetCapacity(0) || !u.SetCapacity(3) {
		t.Fatal("invalid capacity handling")
	}
	now := time.Unix(1700000000, 0)
	u.now = func() time.Time { return now }
	u.SetPinned("好", []string{"hao"}, true)
	for i := 0; i < 4; i++ {
		u.Learn("你", []string{"ni"})
	}
	now = now.Add(time.Hour)
	long := []string{"zi", "ding", "yi"}
	u.LearnWithContext("测试", "自定义", long)
	u.Learn("我", []string{"wo"})
	if u.Len() != 3 || u.WordCount("你") != 4 || u.MaxSyl() != 1 || u.WordCount("自定义") != 0 {
		t.Fatalf("expected the cold word to be evicted, got %+v", u.words)
	}
	if len(u.Lookup(long, false))+len(u.Lookup([]string{"zi", "ding", "y"}, true))+
		len(u.LookupCont(long[:1]))+len(u.continuations("测试"))+len(u.byInitials) != 0 || u.byInput["zidingyi"] != nil {
		t.Fatal("stale index after eviction")
	}
	now = now.Add(21 * 24 * time.Hour)
	u.Learn("我", []string{"wo"})
	u.Learn("他", []string{"ta"})
	if u.WordCount("你") != 0 || !u.IsPinned("好", []string{"hao"}) {
		t.Fatal("old high frequency entry should eventually age out")
	}
	if !u.SetCapacity(1) || u.Len() != 1 || !u.IsPinned("好", []string{"hao"}) {
		t.Fatal("pin should survive shrinking")
	}
	u.Learn("他", []string{"ta"})
	if u.WordCount("他") != 0 || u.SetPinned("他", []string{"ta"}, true) {
		t.Fatal("an unrelated pin must be protected")
	}
	if !u.SetPinned("号", []string{"hao"}, true) || !u.IsPinned("号", []string{"hao"}) || u.Len() != 1 {
		t.Fatal("replacing a pin on the same reading should work at capacity")
	}
}

func TestUserDictLRUAndReadingDeletion(t *testing.T) {
	u := NewUserDict()
	u.SetCapacity(2)
	u.Learn("长", []string{"chang"})
	u.Learn("长", []string{"zhang"})
	u.Learn("大", []string{"da"})
	if len(u.Lookup([]string{"chang"}, false)) != 0 || len(u.Lookup([]string{"zhang"}, false)) != 1 {
		t.Fatal("expected oldest reading to expire")
	}
	u.Learn("长", []string{"chang"})
	u.Learn("长", []string{"zhang"})
	if !u.Delete("长", []string{"zhang"}) || u.WordCount("长") != 1 || u.Delete("长", []string{"zhang"}) {
		t.Fatal("deletion must be limited to the selected reading")
	}
}

func TestShortMemoryAndHalfLife(t *testing.T) {
	u := NewUserDict()
	now := time.Unix(1700000000, 0)
	u.now = func() time.Time { return now }
	py := []string{"shi"}
	u.Learn("诗", py)
	u.Learn("诗", py)
	u.Learn("时", py)
	if got := Convert("shi", nil, u); got[0].Word != "时" {
		t.Fatalf("most recent selection should win briefly: %+v", got)
	}
	now = now.Add(recentWindow)
	if got := Convert("shi", nil, u); got[0].Word != "诗" {
		t.Fatalf("frequency should win after the recent bonus expires: %+v", got)
	}
	now = now.Add(frequencyHalfLife)
	if u.WordCount("诗") != 2 || u.effectiveCount("诗") != 1 {
		t.Fatal("ranking weight should halve without changing the lifetime count")
	}
	now = now.Add(frequencyHalfLife)
	u.Learn("时", py)
	now = now.Add(recentWindow)
	if got := Convert("shi", nil, u); got[0].Word != "时" {
		t.Fatalf("old selections should lose influence: %+v", got)
	}
}

func TestSessionLearnsContextAndRespectsPins(t *testing.T) {
	e := testSessionEngine()
	s := e.NewSession()
	s.SetContext("editor", "今天")
	s.SetInput("nihao")
	idx := candidateRank(s.AllCandidates(), "您好") - 1
	if got := s.Select(idx); got.Committed != "您好" {
		t.Fatalf("select: %+v", got)
	}
	e.LearnPinyin("你好", "ni hao")
	cfg := e.Config()
	cfg.MaxCandidates = 1
	e.SetConfig(cfg)
	if got := e.Convert("nihao"); len(got) != 1 || got[0].Word != "你好" {
		t.Fatalf("neutral: %+v", got)
	}
	if got := e.ConvertWithContext("nihao", "今天"); len(got) != 1 || got[0].Word != "您好" {
		t.Fatalf("with context: %+v", got)
	}
	if got := e.Associate("今天"); len(got) != 1 || got[0].Word != "您好" {
		t.Fatalf("pair not suggested: %+v", got)
	}
	if got := e.Associate("天气"); candidateRank(got, "您好") != 0 {
		t.Fatalf("unrelated context: %+v", got)
	}
	s.Reset()
	s.SetContext("editor", "今天")
	if got := s.Select(0); got.Committed != "您好" || e.UserDict().WordCount("您好") != 2 {
		t.Fatalf("association feedback: %+v", got)
	}
	e.UserDict().SetPinned("拟好", []string{"ni", "hao"}, true)
	if got := e.ConvertWithContext("ni'hao", "今天"); len(got) != 1 || got[0].Word != "拟好" || got[0].Src != SourceUser {
		t.Fatalf("pin lost under truncation: %+v", got)
	}
	cfg.EnableAssoc = false
	e.SetConfig(cfg)
	if len(e.Associate("今天")) != 0 {
		t.Fatal("disabled associations must stay off")
	}
}

func TestBoundedHanContext(t *testing.T) {
	u := NewUserDict()
	for _, prev := range []string{"foo@example.com", "整段文字超过八个汉字", "测试！"} {
		u.LearnWithContext(prev, "词", []string{"ci"})
		if len(u.continuations(prev)) != 0 {
			t.Fatalf("unexpected context %q", prev)
		}
	}
	for i := 0; i < maxContexts+2; i++ {
		u.LearnWithContext(fmt.Sprintf("词%c", '一'+i), "词", []string{"ci"})
	}
	if len(u.byContext) != maxContexts {
		t.Fatalf("got %d contexts", len(u.byContext))
	}
	u.Delete("词", []string{"ci"})
	if len(u.byContext) > 0 {
		t.Fatal("dangling context")
	}
}

func TestManageHighlightedWordAcrossPages(t *testing.T) {
	e := testSessionEngine()
	s := e.NewSession()
	s.SetPageSize(2)
	if s.ProcessKey(keyDelete, false, true).Handled {
		t.Fatal("idle Ctrl+Delete intercepted")
	}
	s.SetInput("nihao")
	s.PageNext()
	s.ProcessKey(keyDown, false, false)
	st := s.State()
	c := st.Candidates[st.Highlighted]
	py := strings.Fields(c.Pinyin)
	if !c.Full || st.Page != 1 || st.Highlighted != 1 {
		t.Fatalf("fixture: %+v", st)
	}
	if r := s.ProcessKey(keyUp, false, true); !r.Handled || r.Done || !s.CandidatePinned(0) || s.State().Candidates[0].Word != c.Word {
		t.Fatalf("pin failed: %+v", s.State())
	}
	if e.UserDict().WordCount(c.Word) != 0 {
		t.Fatal("pin fabricated a selection")
	}
	s.ProcessKey(keyDown, false, true)
	if s.CandidatePinned(0) || e.UserDict().Len() != 0 {
		t.Fatal("unpin should remove a pin-only word")
	}
	e.Learn(c.Word, py)
	s.SetInput("nihao")
	s.ProcessKey(keyUp, false, true)
	s.ProcessKey(keyDown, false, true)
	if e.UserDict().WordCount(c.Word) != 1 {
		t.Fatal("unpin lost history")
	}
	s.ProcessKey(keyDelete, false, true)
	if e.UserDict().Len() != 0 || candidateRank(s.AllCandidates(), c.Word) == 0 || s.State().RawKeys != "nihao" {
		t.Fatal("forget should preserve the system entry and preedit")
	}
}

func TestLearningStopsAtRawInputAndPunctuation(t *testing.T) {
	for _, sep := range []uint32{',', keyReturn, 'A'} {
		e := testSessionEngine()
		s := e.NewSession()
		s.SetContext("editor", "今天")
		if sep == keyReturn {
			s.SetInput("abc")
		}
		s.ProcessKey(sep, false, false)
		s.SetInput("nihao")
		s.Select(0)
		if got := e.UserDict().continuations("今天"); len(got) != 0 {
			t.Fatalf("learned across %q: %+v", sep, got)
		}
	}
}

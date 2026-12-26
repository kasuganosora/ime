package imecore

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func testSessionEngine() *Engine {
	eng := NewEngine(DefaultConfig())
	for _, w := range []struct {
		word, py string
		score    float64
	}{
		{"今", "jin", 70}, {"天", "tian", 80}, {"气", "qi", 75},
		{"今天", "jin tian", 95}, {"天气", "tian qi", 92},
		{"很", "hen", 85}, {"好", "hao", 90}, {"很好", "hen hao", 90},
		{"你", "ni", 95}, {"你好", "ni hao", 98}, {"您好", "ni hao", 90},
		{"拟好", "ni hao", 60}, {"倪好", "ni hao", 55}, {"你号", "ni hao", 50},
		{"泥嚎", "ni hao", 45}, {"妮好", "ni hao", 40},
	} {
		eng.AddWord(w.word, strings.Fields(w.py), w.score, SourceSys)
	}
	return eng
}

func TestSessionKeystrokeAndCommit(t *testing.T) {
	eng := testSessionEngine()
	sess := eng.NewSession()

	if sess.PushKey('1') {
		t.Fatal("digit key should not be consumed as pinyin")
	}
	if sess.Backspace() {
		t.Fatal("backspace on empty session should return false")
	}

	for _, ch := range []byte("nihao") {
		if !sess.PushKey(ch) {
			t.Fatalf("PushKey(%q) returned false", ch)
		}
	}
	st := sess.State()
	if !st.Composing || st.RawKeys != "nihao" || st.Preedit != "ni'hao" {
		t.Fatalf("unexpected state: %+v", st)
	}
	if len(st.Candidates) == 0 || st.Candidates[0].Word != "你好" {
		t.Fatalf("top candidate = %+v, want 你好", st.Candidates)
	}

	res := sess.SelectOnPage(0)
	if !res.Handled || !res.Done || res.Committed != "你好" {
		t.Fatalf("SelectOnPage(0) = %+v, want committed 你好", res)
	}
	if sess.State().Composing {
		t.Fatal("session should be idle after full commit")
	}
}

func TestSessionPartialSelectionAndBackspaceUndo(t *testing.T) {
	eng := testSessionEngine()
	sess := eng.NewSession()
	sess.SetInput("jintiantianqi")

	all := sess.AllCandidates()
	prefixIdx := -1
	for i, c := range all {
		if c.Word == "今天" {
			prefixIdx = i
			break
		}
	}
	if prefixIdx < 0 {
		t.Fatalf("expected prefix candidate 今天 in %+v", all)
	}

	res := sess.Select(prefixIdx)
	if !res.Handled || res.Done {
		t.Fatalf("partial select should keep composing, got %+v", res)
	}
	st := sess.State()
	if st.CommittedPrefix != "今天" || st.RawKeys != "tianqi" {
		t.Fatalf("after partial select state = %+v", st)
	}
	if len(st.Candidates) == 0 || st.Candidates[0].Word != "天气" {
		t.Fatalf("remaining top candidate = %+v, want 天气", st.Candidates)
	}

	// 删除完剩余按键后再按一次 Backspace，应把「今天」回退为 jintian。
	for i := 0; i < len("tianqi"); i++ {
		if !sess.Backspace() {
			t.Fatalf("backspace %d returned false", i)
		}
	}
	if !sess.Backspace() {
		t.Fatal("expected backspace to undo partial selection 今天")
	}
	st = sess.State()
	if st.CommittedPrefix != "" || st.RawKeys != "jintian" {
		t.Fatalf("after undo partial select state = %+v", st)
	}

	// 再次完整走完部分选词 -> 全部上屏 -> 自动学习。
	sess.SetInput("jintiantianqi")
	for i, c := range sess.AllCandidates() {
		if c.Word == "今天" {
			sess.Select(i)
			break
		}
	}
	finalRes := sess.SelectOnPage(0)
	if !finalRes.Handled || !finalRes.Done || finalRes.Committed != "今天天气" {
		t.Fatalf("final commit = %+v, want 今天天气", finalRes)
	}
	if eng.Stats().UserWords == 0 {
		t.Fatal("expected committed phrase 今天天气 to be learned into UserDict")
	}
}

func TestSessionPaginationAndCommitRaw(t *testing.T) {
	eng := testSessionEngine()
	sess := eng.NewSession()
	sess.SetPageSize(3)
	sess.SetInput("nihao")

	st0 := sess.State()
	if st0.TotalPages < 2 || len(st0.Candidates) != 3 {
		t.Fatalf("expected >=2 pages of size 3, got %+v", st0)
	}
	if sess.PagePrev() {
		t.Fatal("PagePrev on page 0 should return false")
	}
	if !sess.PageNext() {
		t.Fatal("PageNext should succeed")
	}
	st1 := sess.State()
	if st1.Page != 1 || len(st1.Candidates) == 0 {
		t.Fatalf("page 1 state = %+v", st1)
	}
	if st1.Candidates[0].Word == st0.Candidates[0].Word {
		t.Fatal("page 1 should show different candidates than page 0")
	}

	raw := sess.CommitRaw()
	if raw != "nihao" || sess.State().Composing {
		t.Fatalf("CommitRaw = %q, composing=%v", raw, sess.State().Composing)
	}
}

func TestUserDictSaveAndLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user.tsv")

	eng1 := NewEngine(DefaultConfig())
	eng1.AddWord("你好", []string{"ni", "hao"}, 98, SourceSys)
	eng1.LearnPinyin("自定义词", "zi ding yi ci")
	eng1.LearnPinyin("您好", "ni hao")
	eng1.LearnPinyin("您好", "ni hao")
	if err := eng1.SaveUserDict(path); err != nil {
		t.Fatalf("SaveUserDict: %v", err)
	}

	eng2 := NewEngine(DefaultConfig())
	eng2.AddWord("你好", []string{"ni", "hao"}, 98, SourceSys)
	n, err := eng2.LoadUserDict(path)
	if err != nil {
		t.Fatalf("LoadUserDict: %v", err)
	}
	if n != 2 {
		t.Fatalf("loaded user words = %d, want 2", n)
	}
	got := eng2.Convert("nihao")
	if len(got) == 0 || got[0].Word != "您好" || got[0].Src != SourceUser {
		t.Fatalf("after reload nihao = %+v, want user 您好", got)
	}
	got2 := eng2.Convert("zidingyi")
	if len(got2) == 0 || got2[0].Word != "自定义词" {
		t.Fatalf("after reload zidingyi = %+v, want 自定义词", got2)
	}
}

func TestEngineConcurrentSessions(t *testing.T) {
	eng := testSessionEngine()
	var wg sync.WaitGroup
	inputs := []string{"nihao", "jintian", "jintiantianqi", "tianqi"}
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			sess := eng.NewSession()
			for i := 0; i < 40; i++ {
				in := inputs[(id+i)%len(inputs)]
				sess.SetInput(in)
				st := sess.State()
				if len(st.Candidates) > 0 {
					sess.SelectOnPage(0)
				}
				sess.Reset()
			}
		}(g)
	}
	wg.Wait()
}

func TestSessionRejectsLeadingApostrophe(t *testing.T) {
	eng := testSessionEngine()
	sess := eng.NewSession()

	if sess.PushKey('\'') {
		t.Fatal("PushKey('\\'') when not composing should return false")
	}
	if sess.State().Composing {
		t.Fatal("leading apostrophe should not start composition")
	}
	for _, ch := range []byte("ni'hao") {
		if !sess.PushKey(ch) {
			t.Fatalf("PushKey(%q) returned false during composition", ch)
		}
	}
	if st := sess.State(); !st.Composing || st.RawKeys != "ni'hao" {
		t.Fatalf("unexpected state after ni'hao: %+v", st)
	}
}

func TestSessionDoesNotLearnWhenAnyPartIsRaw(t *testing.T) {
	eng := NewEngine(DefaultConfig())
	eng.AddWord("好", []string{"hao"}, 95, SourceSys)
	sess := eng.NewSession()

	// Prefix part is a raw fallback ("qzx"), followed by a real candidate ("好").
	sess.mu.Lock()
	sess.committed = []committedPart{{word: "qzx", syls: []string{"qzx"}, rawKeys: "qzx", src: SourceRaw}}
	sess.rawKeys = "hao"
	sess.refreshLocked()
	sess.mu.Unlock()

	res := sess.SelectOnPage(0)
	if !res.Done || res.Committed != "qzx好" {
		t.Fatalf("unexpected SelectOnPage result: %+v", res)
	}
	if got := eng.Stats().UserWords; got != 0 {
		t.Fatalf("UserWords = %d, want 0 (must not learn phrases containing SourceRaw)", got)
	}
}

func TestSessionCommitEndsWithoutAssociation(t *testing.T) {
	eng := loadRealEngine(t)
	sess := eng.NewSession()
	sess.SetContext("imecore-test", "")
	for _, ch := range "nihaoa" {
		if !sess.PushKey(byte(ch)) {
			t.Fatalf("PushKey(%q) returned false", ch)
		}
	}
	res := sess.SelectOnPage(0)
	if !res.Done || res.Committed != "你好啊" {
		t.Fatalf("commit 你好啊 = %+v", res)
	}
	st := sess.State()
	if st.Associating || st.Composing || len(st.Candidates) != 0 {
		t.Fatalf("commit should end the session, got %+v", st)
	}

	sess.SetContext("imecore-test", "你好啊")
	st = sess.State()
	if st.Associating || st.Composing || len(st.Candidates) != 0 {
		t.Fatalf("host context after commit reopened association: %+v", st)
	}

	if !sess.PushKey('n') {
		t.Fatal("letter should start a new composition")
	}
	st = sess.State()
	if st.Associating || st.RawKeys != "n" {
		t.Fatalf("after letter state = %+v", st)
	}
}

func TestUserDictRejectsControlDelimiters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user.tsv")
	u := NewUserDict()
	u.Learn("正常词", []string{"zheng", "chang", "ci"})
	u.Learn("bad\tword", []string{"bad"})
	u.Learn("bad\nword", []string{"bad"})
	u.Learn("bad\rword", []string{"bad"})
	u.Learn("bad\x00word", []string{"bad"})

	if u.Len() != 1 {
		t.Fatalf("UserDict.Len() = %d, want 1", u.Len())
	}
	if err := u.SaveFile(path); err != nil {
		t.Fatalf("SaveFile: %v", err)
	}
	u2 := NewUserDict()
	n, err := u2.LoadFile(path)
	if err != nil || n != 1 {
		t.Fatalf("LoadFile = (%d, %v), want (1, nil)", n, err)
	}
}

func TestSetContextKeepsPageWhenUnchanged(t *testing.T) {
	eng := testSessionEngine()
	sess := eng.NewSession()
	sess.SetPageSize(2)
	sess.SetContext("imecore-test", "前文")
	sess.SetInput("nihao")
	if !sess.PageNext() {
		t.Fatal("expected a second candidate page")
	}
	page1 := sess.State()
	if page1.Page != 1 || len(page1.Candidates) == 0 {
		t.Fatalf("after PageNext state = %+v", page1)
	}

	sess.SetContext("imecore-test", "前文")
	kept := sess.State()
	if kept.Page != 1 || kept.Candidates[0].Word != page1.Candidates[0].Word {
		t.Fatalf("unchanged context reset page: got %+v want page 1 starting with %s", kept, page1.Candidates[0].Word)
	}

	sess.SetContext("imecore-test", "新的前文")
	changed := sess.State()
	if changed.Page != 0 {
		t.Fatalf("changed context should refresh from page 0, got %+v", changed)
	}
}

func TestSessionAppIDModesPrivateAndCorrected(t *testing.T) {
	eng := NewEngine(DefaultConfig())
	eng.AddWord("你好", []string{"ni", "hao"}, 98, SourceSys)
	eng.AddWord("中国", []string{"zhong", "guo"}, 100, SourceSys)
	sess := eng.NewSession()

	// Private/incognito mode suppresses UserDict learning.
	sess.SetPrivate(true)
	if !sess.IsPrivate() {
		t.Fatal("expected IsPrivate() == true")
	}
	sess.SetInput("nihao")
	if res := sess.SelectOnPage(0); !res.Done || res.Committed != "你好" {
		t.Fatalf("commit in private mode: %+v", res)
	}
	if eng.Stats().UserWords != 0 {
		t.Fatalf("private session recorded %d user words, want 0", eng.Stats().UserWords)
	}
	// SetAppID preserves self-tracked s.preceding from the previous commit.
	sess.SetAppID("terminal")
	if sess.preceding != "你好" || sess.appID != "terminal" {
		t.Fatalf("SetAppID clobbered preceding=%q appID=%q", sess.preceding, sess.appID)
	}

	sess.SetPrivate(false)
	sess.SetModes(true, true, true)
	fw, ap, trad := sess.Modes()
	if !fw || !ap || !trad {
		t.Fatalf("Modes() = (%v, %v, %v), want all true", fw, ap, trad)
	}
	sess.SetInput("zhongguo")
	if got := sess.State().Candidates[0].Word; got != "中國" {
		t.Fatalf("SetModes traditional candidate = %q, want 中國", got)
	}

	// CandidateCorrected inspects typo correction flag on the displayed page.
	sess.SetModes(false, false, false)
	sess.SetInput("nihoa")
	found := false
	st := sess.State()
	for i, c := range st.Candidates {
		if c.Word == "你好" && sess.CandidateCorrected(i) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected corrected candidate 你好 for nihoa in %+v", st.Candidates)
	}
}

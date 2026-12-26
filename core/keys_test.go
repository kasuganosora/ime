package imecore

import "testing"

func press(t *testing.T, s *Session, key uint32) SelectResult {
	t.Helper()
	result := s.ProcessKey(key, false, false)
	if !result.Handled {
		t.Fatalf("unhandled key %#x, state %+v", key, s.State())
	}
	return result
}

func TestEditInPlaceAndRawCommit(t *testing.T) {
	s := testSessionEngine().NewSession()
	s.SetInput("niho")
	press(t, s, keyLeft)
	press(t, s, 'a')
	if st := s.State(); st.RawKeys != "nihao" || st.PreeditCursor != len("ni'ha") || st.Candidates[0].Word != "你好" {
		t.Fatalf("insert: %+v", st)
	}
	press(t, s, keyHome)
	press(t, s, keyDelete)
	press(t, s, 'n')
	press(t, s, keyRight)
	press(t, s, 'x')
	press(t, s, keyBackspace)
	press(t, s, '\'')
	press(t, s, keyEnd)
	if st := s.State(); st.Preedit != "ni'hao" || st.PreeditCursor != len(st.Preedit) {
		t.Fatalf("edited preedit: %+v", st)
	}
	if res := press(t, s, keyReturn); !res.Done || res.Committed != "ni'hao" || s.State().Composing {
		t.Fatalf("enter: %+v", res)
	}
}

func TestPartialSelectionCaretAndUndo(t *testing.T) {
	s := testSessionEngine().NewSession()
	s.SetInput("jintiantianqi")
	r := s.Select(candidateRank(s.AllCandidates(), "今天") - 1)
	if !r.Handled || r.Done {
		t.Fatal(r)
	}
	press(t, s, keyHome)
	if st := s.State(); st.PreeditCursor != len("今天") || st.Preedit != "今天tian'qi" {
		t.Fatal(st)
	}
	press(t, s, keyBackspace)
	if st := s.State(); st.RawKeys != "jintiantianqi" || st.CommittedPrefix != "" || st.PreeditCursor != len("jin'tian") {
		t.Fatal(st)
	}
}

func TestCandidateNavigationAndSelection(t *testing.T) {
	s := testSessionEngine().NewSession()
	s.SetPageSize(2)
	s.SetInput("nihao")
	press(t, s, keyDown)
	press(t, s, keyDown)
	if st := s.State(); st.Page != 1 || st.Highlighted != 0 {
		t.Fatal(st)
	}
	press(t, s, keyUp)
	if st := s.State(); st.Page != 0 || st.Highlighted != 1 {
		t.Fatal(st)
	}
	press(t, s, keyTab)
	press(t, s, keyBackTab)
	if st := s.State(); st.Page != 0 || st.Highlighted != 0 {
		t.Fatal(st)
	}
	press(t, s, keyDown)
	want := s.State().Candidates[1].Word
	if res := press(t, s, ' '); !res.Done || res.Committed != want {
		t.Fatal(res)
	}
	s.SetInput("nihao")
	press(t, s, keyDown)
	press(t, s, keyEscape)
	for _, key := range []uint32{keyUp, keyTab, keyLeft, keyHome, keyDelete, keyReturn, ' ', keyEscape} {
		if s.ProcessKey(key, false, false).Handled {
			t.Errorf("idle key %#x intercepted", key)
		}
	}
}

func TestPunctuationWidthAndShortcuts(t *testing.T) {
	s := testSessionEngine().NewSession()
	other := testSessionEngine().NewSession()
	for _, tc := range []struct {
		key  uint32
		want string
	}{
		{'"', "“"}, {'"', "”"}, {'\'', "‘"}, {'\'', "’"}, {'<', "《"}, {'>', "》"}, {'^', "……"}, {'_', "——"}, {'\\', "、"},
	} {
		if r := press(t, s, tc.key); !r.Done || r.Committed != tc.want {
			t.Fatal(r)
		}
	}
	if s.ProcessKey('c', false, true).Handled {
		t.Fatal("Ctrl+C intercepted")
	}
	s.SetInput("nihao")
	if r := press(t, s, ','); r.Committed != "你好，" || s.State().Composing {
		t.Fatal(r)
	}
	if s.ProcessKey('3', false, false).Handled || s.ProcessKey('.', false, false).Handled {
		t.Fatal("decimal point converted")
	}
	s.SetContext("editor", "3")
	if s.ProcessKey('.', false, false).Handled {
		t.Fatal("host decimal converted")
	}
	if !s.ProcessKey('.', false, true).Handled || s.ProcessKey(',', false, false).Handled {
		t.Fatal("ASCII punctuation mode")
	}
	if press(t, other, ',').Committed != "，" {
		t.Fatal("punctuation leaked across sessions")
	}
	if !s.ProcessKey(' ', true, false).Handled {
		t.Fatal("width toggle")
	}
	for _, ch := range "７Ａ　" {
		key := uint32(ch - 0xfee0)
		if ch == '　' {
			key = ' '
		}
		if got := press(t, s, key).Committed; got != string(ch) {
			t.Errorf("got %q want %q", got, ch)
		}
	}
}

func TestDismissAssociationWithoutStealingEditorKeys(t *testing.T) {
	for _, key := range []uint32{keyEscape, keyLeft, keyReturn, keyBackspace} {
		s := loadRealEngine(t).NewSession()
		s.SetContext("editor", "今天")
		if !s.State().Associating {
			t.Fatal("expected suggestions")
		}
		if r := s.ProcessKey(key, false, false); r.Handled != (key == keyEscape) || r.Done {
			t.Fatal(r)
		}
		s.SetContext("editor", "今天")
		if s.State().Composing {
			t.Fatal("same context reopened dismissed suggestions")
		}
	}
}

func TestTemporaryEnglishAndAddresses(t *testing.T) {
	e := testSessionEngine()
	for _, word := range []string{"OpenAI", "Go123", "https://example.org/a", "www.example.org", "user@example.com", "iPhone"} {
		s := e.NewSession()
		got := ""
		for _, r := range word + " " {
			res := s.ProcessKey(uint32(r), false, false)
			if !res.Handled {
				got += string(r)
			} else {
				got += res.Committed
			}
		}
		if got != word+" " || s.State().Composing {
			t.Errorf("input %q became %q, state %+v", word, got, s.State())
		}
		press(t, s, 'n')
		if s.State().RawKeys != "n" {
			t.Fatalf("did not resume pinyin after %s", word)
		}
	}
	if e.Stats().UserWords != 0 {
		t.Fatal("learned an address")
	}
}

func TestDefaultPageSelectsAllNineSlots(t *testing.T) {
	for _, cfg := range []Config{DefaultConfig(), {}} {
		e := NewEngine(cfg)
		for i, r := range "诗时十是石师失市试室识食" {
			e.AddWord(string(r), []string{"shi"}, float64(100-i), SourceSys)
		}
		s := e.NewSession()
		s.SetInput("shi")
		st := s.State()
		if st.PageSize != 9 || len(st.Candidates) != 9 || st.TotalPages != 2 {
			t.Fatalf("first page: %+v", st)
		}
		if got := press(t, s, '9'); !got.Done || got.Committed != st.Candidates[8].Word {
			t.Fatalf("ninth choice: %+v", got)
		}
		s.SetInput("shi")
		press(t, s, keyPageDown)
		st = s.State()
		if len(st.Candidates) != 3 || s.ProcessKey('9', false, false).Handled {
			t.Fatalf("unexpected selection on short page: %+v", st)
		}
		if got := press(t, s, '3'); got.Committed != st.Candidates[2].Word {
			t.Fatalf("last choice: %+v", got)
		}
	}
}

func TestKeypadSmartTimeAndCtrlShiftF(t *testing.T) {
	e := NewEngine(DefaultConfig())
	e.AddWord("中国", []string{"zhong", "guo"}, 100, SourceSys)
	e.AddWord("等于", []string{"deng", "yu"}, 95, SourceSys)
	s := e.NewSession()

	// Ctrl+Shift+F toggles Simplified/Traditional dynamically during composition.
	s.SetInput("zhongguo")
	if !s.ProcessKey('F', true, true).Handled {
		t.Fatal("Ctrl+Shift+F should be handled")
	}
	if _, _, trad := s.Modes(); !trad {
		t.Fatal("expected traditional mode after Ctrl+Shift+F")
	}
	if got := s.State().Candidates[0].Word; got != "中國" {
		t.Fatalf("traditional candidate = %q, want 中國", got)
	}
	if !s.ProcessKey('f', true, true).Handled {
		t.Fatal("Ctrl+Shift+f should toggle back")
	}
	if got := press(t, s, keyKPSpace).Committed; got != "中国" {
		t.Fatalf("KP_Space commit = %q, want 中国", got)
	}

	// Smart time, port, ratio, and exponentiation punctuation after ASCII and keypad digits.
	for _, expr := range []string{"12:30", "127.0.0.1:8080", "2^10"} {
		for _, r := range expr {
			if s.ProcessKey(uint32(r), false, false).Handled {
				t.Fatalf("smart number expression %q intercepted at %q", expr, r)
			}
		}
	}
	if s.ProcessKey(keyKP0+3, false, false).Handled || s.ProcessKey('.', false, false).Handled {
		t.Fatal("keypad digit did not protect following decimal point")
	}
	if s.ProcessKey(keyKP0+1, false, false).Handled || s.ProcessKey(':', false, false).Handled {
		t.Fatal("keypad digit did not protect following colon")
	}
	if s.ProcessKey(keyKPDecimal, false, false).Handled {
		t.Fatal("idle KP_Decimal should pass through in half-width mode")
	}

	// Keypad selection & operator commit during active composition.
	s.SetInput("dengyu")
	if got := press(t, s, keyKP0+1).Committed; got != "等于" {
		t.Fatalf("KP_1 select = %q, want 等于", got)
	}
	s.SetInput("dengyu")
	if got := press(t, s, keyKPAdd).Committed; got != "等于+" || s.State().Composing {
		t.Fatalf("KP_Add during composition = %q, composing=%v", got, s.State().Composing)
	}
	s.SetInput("dengyu")
	if got := press(t, s, keyKP0).Committed; got != "等于0" || s.State().Composing {
		t.Fatalf("KP_0 during composition = %q, composing=%v", got, s.State().Composing)
	}
}

func TestTempEnglishDomainsSchemesAndBackspace(t *testing.T) {
	e := testSessionEngine()
	for _, word := range []string{
		"GitHub.com",
		"Node.js",
		"README.md",
		"John@example.com",
		"C++",
		"C#",
		"mailto:dev@example.org",
		"ssh://git@github.com/repo",
		"ftp://files.example.com/pub",
	} {
		s := e.NewSession()
		got := ""
		for _, r := range word + " " {
			res := s.ProcessKey(uint32(r), false, false)
			if !res.Handled {
				got += string(r)
			} else {
				got += res.Committed
			}
		}
		if got != word+" " || s.State().Composing {
			t.Errorf("input %q became %q, state %+v", word, got, s.State())
		}
	}

	// Backspace mid-URL preserves latinAddress so typing the corrected suffix stays ASCII.
	s := e.NewSession()
	buf := ""
	for _, r := range "https://exampel" {
		res := s.ProcessKey(uint32(r), false, false)
		if !res.Handled {
			buf += string(r)
		} else {
			buf += res.Committed
		}
	}
	for i := 0; i < 2; i++ {
		if s.ProcessKey(keyBackspace, false, false).Handled {
			t.Fatal("host Backspace inside latinAddress should not be eaten")
		}
		buf = buf[:len(buf)-1]
	}
	for _, r := range "le.com " {
		res := s.ProcessKey(uint32(r), false, false)
		if !res.Handled {
			buf += string(r)
		} else {
			buf += res.Committed
		}
	}
	if buf != "https://example.com " || s.State().Composing {
		t.Fatalf("URL after Backspace repair = %q, state %+v", buf, s.State())
	}
	press(t, s, 'n')
	if s.State().RawKeys != "n" {
		t.Fatal("did not resume pinyin after URL space")
	}

	// Deleting the entire single-letter capital with Backspace immediately exits latinWord.
	s2 := e.NewSession()
	if s2.ProcessKey('N', false, false).Handled {
		t.Fatal("capital N should pass through")
	}
	if s2.ProcessKey(keyBackspace, false, false).Handled {
		t.Fatal("Backspace after N should pass through")
	}
	press(t, s2, 'n')
	if s2.State().RawKeys != "n" {
		t.Fatal("deleting single uppercase char should immediately restore pinyin")
	}
}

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

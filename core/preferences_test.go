//go:build linux

package imecore

import (
	"os"
	"testing"
)

func TestPreferencesFile(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p, err := LoadPreferences()
	if err != nil || p != DefaultPreferences() || p.PageSize != 9 {
		t.Fatalf("first launch: %+v, %v", p, err)
	}
	p.PageSize, p.Traditional, p.Learn = 5, true, false
	if err := p.Save(); err != nil {
		t.Fatal(err)
	}
	path, err := preferencesFile()
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("expected private settings: %v, %v", info, err)
	}
	bad := p
	bad.PageSize = 10
	if bad.Save() == nil {
		t.Fatal("invalid page size saved")
	}
	bad = p
	bad.English, bad.ShiftSwitch, bad.CtrlSpaceSwitch = true, false, false
	if bad.Save() == nil {
		t.Fatal("accepted an English default with no way to switch to Chinese")
	}
	if got, err := LoadPreferences(); err != nil || got != p {
		t.Fatalf("valid settings overwritten: %+v, %v", got, err)
	}
	if err := os.WriteFile(path, []byte(`{"fuzzy":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	want := DefaultPreferences()
	want.Fuzzy = false
	if got, err := LoadPreferences(); err != nil || got != want {
		t.Fatalf("missing keys should keep defaults: %+v, %v", got, err)
	}
	for _, input := range []string{`{"page_size":0}`, `{"fuzzy":`} {
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := LoadPreferences(); err == nil || got != DefaultPreferences() {
			t.Fatalf("invalid data: %+v, %v", got, err)
		}
	}
}

func TestPreferencesInSession(t *testing.T) {
	e := NewEngine(DefaultConfig())
	e.dict = testDict()
	s := e.NewSession()
	p := DefaultPreferences()
	p.Traditional, p.FullWidth, p.PageSize = true, true, 1
	p.ASCIIPunctuation = true
	p.Learn = false
	s.ApplyPreferences(p)
	if got := s.ProcessKey('7', false, false).Committed; got != "７" {
		t.Fatalf("full width: %q", got)
	}
	if s.ProcessKey(',', false, false).Handled {
		t.Fatal("width setting overrode the separate punctuation setting")
	}
	s.ProcessKey(' ', true, false)
	s.ApplyPreferences(p)
	if s.ProcessKey('7', false, false).Handled {
		t.Fatal("focus change undid a manual width toggle")
	}
	s.SetInput("zhongguo")
	st := s.State()
	if st.PageSize != 1 || len(st.Candidates) != 1 || st.Candidates[0].Word != "中國" {
		t.Fatalf("displayed candidates: %+v", st)
	}
	if got := s.SelectOnPage(0).Committed; got != "中國" || e.UserDict().Len() != 0 {
		t.Fatalf("learning disabled: %q, %d entries", got, e.UserDict().Len())
	}
	p.Learn = true
	s.ApplyPreferences(p)
	s.SetContext("test", "中國")
	if s.preceding != "中国" {
		t.Fatalf("host context: %q", s.preceding)
	}
	s.SetInput("zhongguo")
	s.SelectOnPage(0)
	if e.UserDict().WordCount("中国") != 1 || e.UserDict().WordCount("中國") != 0 {
		t.Fatal("script conversion split learning history")
	}
}

func TestPreferencesDisablePersonalization(t *testing.T) {
	e := NewEngine(DefaultConfig())
	e.dict = testDict()
	s := e.NewSession()
	p := DefaultPreferences()
	p.Personalize, p.Association, p.Abbreviations = false, false, false
	p.VMode = false
	p.TypoCorrection, p.Fuzzy, p.Rerank = false, false, false
	s.ApplyPreferences(p)
	e.LearnPinyin("您好", "ni hao")
	e.LearnPinyin("您好", "ni hao")
	if got := e.Convert("nihao"); len(got) == 0 || got[0].Word != "你好" {
		t.Fatalf("learned word reranked when disabled: %v", got)
	}
	e.UserDict().SetPinned("您好", []string{"ni", "hao"}, true)
	if got := e.Convert("nihao"); len(got) == 0 || got[0].Word != "您好" {
		t.Fatalf("explicit pin ignored: %v", got)
	}
	cfg := e.Config()
	if cfg.EnableAssoc || cfg.EnableFuzzy || cfg.EnableTypoCorrection || cfg.EnableRerank || !cfg.DisableAbbreviations || !cfg.DisableVMode {
		t.Fatalf("switches did not reach decoder: %+v", cfg)
	}
}

func TestPreferencesPinyinOrder(t *testing.T) {
	cands := []Candidate{
		{Word: "先", Pinyin: "xian", Src: SourceUser, Full: true, Aligned: true, ConsumedChars: 4},
		{Word: "线", Pinyin: "xian", Src: SourceSys, Full: true, Aligned: true, ConsumedChars: 4},
		{Word: "西安", Pinyin: "xi an", Src: SourceSys, Full: true, Aligned: true, ConsumedChars: 4},
		{Word: "现", Pinyin: "xian", Src: SourceSys, Full: true, Aligned: true, ConsumedChars: 4},
		{Word: "西", Pinyin: "xi", Src: SourceSys, ConsumedChars: 2},
		{Word: "下", Pinyin: "xia", Src: SourceSys, ConsumedChars: 3},
	}
	preferLongPinyin(cands)
	for i, word := range []string{"先", "西安", "线", "现", "下", "西"} {
		if cands[i].Word != word || (i > 0 && cands[i].Score >= cands[i-1].Score) {
			t.Fatalf("unexpected candidate order or scores: %+v", cands)
		}
	}
}

func TestPreferencesPreserveManualTraditionalToggle(t *testing.T) {
	e := NewEngine(DefaultConfig())
	e.dict = testDict()
	s := e.NewSession()
	p := DefaultPreferences()
	s.ApplyPreferences(p)
	if !s.ProcessKey('F', true, true).Handled {
		t.Fatal("Ctrl+Shift+F not handled")
	}
	// Re-applying unchanged preferences (e.g. on focus-in) must preserve the runtime toggle.
	s.ApplyPreferences(p)
	s.SetInput("zhongguo")
	if got := s.State().Candidates[0].Word; got != "中國" {
		t.Fatalf("focus ApplyPreferences overwrote manual traditional toggle: %q", got)
	}
	// Changing the default in preferences.json updates the session script.
	p.Traditional = true
	s.ApplyPreferences(p)
	p.Traditional = false
	s.ApplyPreferences(p)
	s.SetInput("zhongguo")
	if got := s.State().Candidates[0].Word; got != "中国" {
		t.Fatalf("updated preference default did not apply: %q", got)
	}
}

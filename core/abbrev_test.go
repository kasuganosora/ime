package imecore

import "testing"

func TestInitialAbbreviations(t *testing.T) {
	eng := loadRealEngine(t)

	cases := []struct {
		keys string
		want []string
	}{
		{"wcnm", []string{"我操你妈", "我草泥马"}},
		{"bjdx", []string{"北京大学"}},
		{"nh", []string{"你好"}},
	}
	for _, tc := range cases {
		cands := eng.Convert(tc.keys)
		if len(cands) == 0 {
			t.Fatalf("Convert(%q) returned no candidates", tc.keys)
		}
		if !cands[0].Full || cands[0].ConsumedChars != len(tc.keys) {
			t.Fatalf("Convert(%q) top = %+v, want a full abbreviation candidate", tc.keys, cands[0])
		}
		got := map[string]bool{}
		for _, c := range cands {
			got[c.Word] = true
		}
		for _, word := range tc.want {
			if !got[word] {
				t.Errorf("Convert(%q) missing %s, top=%v", tc.keys, word, abbrevWords(cands, 8))
			}
		}
	}

	if got := eng.Convert("nihao"); len(got) == 0 || got[0].Word != "你好" {
		t.Fatalf("full pinyin nihao changed: %+v", got)
	}
}

func TestSessionAbbreviationCommit(t *testing.T) {
	eng := loadRealEngine(t)
	sess := eng.NewSession()
	sess.SetInput("wcnm")
	st := sess.State()
	if len(st.Candidates) == 0 {
		t.Fatal("wcnm produced no candidates")
	}
	res := sess.SelectOnPage(0)
	if !res.Done || res.Committed == "" {
		t.Fatalf("wcnm commit = %+v", res)
	}
	if st = sess.State(); st.Composing || st.Associating {
		t.Fatalf("abbreviation commit should end the session, got %+v", st)
	}
}

func TestUserDictInitialAbbreviation(t *testing.T) {
	eng := NewEngine(DefaultConfig())
	eng.AddWord("测试缩写", []string{"ce", "shi", "suo", "xie"}, 10, SourceSys)
	eng.Learn("测试缩写", []string{"ce", "shi", "suo", "xie"})
	cands := eng.Convert("cssx")
	if len(cands) == 0 || cands[0].Word != "测试缩写" {
		t.Fatalf("Convert(cssx) = %v, want 测试缩写", abbrevWords(cands, 4))
	}
}

func abbrevWords(cands []Candidate, n int) []string {
	if n > len(cands) {
		n = len(cands)
	}
	out := make([]string, n)
	for i := 0; i < n; i++ {
		out[i] = cands[i].Word
	}
	return out
}

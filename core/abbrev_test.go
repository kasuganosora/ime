package imecore

import "testing"

func TestInitialAbbreviations(t *testing.T) {
	eng := loadRealEngine(t)

	cases := []struct {
		keys string
		want []string
	}{
		{"bjdt", []string{"北京地铁", "北京电台"}},
		{"bjdx", []string{"北京大学"}},
		{"nh", []string{"你好"}},
		{"srf", []string{"输入法"}},
		{"sruf", []string{"输入法"}},
		{"shrfa", []string{"输入法"}},
		{"zly", []string{"张靓颖"}},
		{"zhly", []string{"张靓颖"}},
		{"nhao", []string{"你好"}},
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

func TestMixedAbbreviationMatchesReadings(t *testing.T) {
	eng := NewEngine(DefaultConfig())
	eng.AddWord("输入法", []string{"shu", "ru", "fa"}, 100, SourceSys)
	eng.AddWord("张靓颖", []string{"zhang", "liang", "ying"}, 90, SourceSys)
	eng.AddWord("你好", []string{"ni", "hao"}, 80, SourceSys)
	eng.AddWord("北京地铁", []string{"bei", "jing", "di", "tie"}, 70, SourceSys)

	cases := []struct {
		keys string
		want string
	}{
		{"srf", "输入法"},
		{"sruf", "输入法"},
		{"shrfa", "输入法"},
		{"zly", "张靓颖"},
		{"zhly", "张靓颖"},
		{"bjdt", "北京地铁"},
		{"nhao", "你好"},
	}
	for _, tc := range cases {
		cands := eng.Convert(tc.keys)
		if len(cands) == 0 || cands[0].Word != tc.want {
			t.Fatalf("Convert(%q) = %v, want %s", tc.keys, abbrevWords(cands, 4), tc.want)
		}
		if cands[0].Pinyin == "" {
			t.Fatalf("Convert(%q) candidate has empty reading", tc.keys)
		}
	}

	// 混拼只接受读音前缀对得上的词，不能靠把简拼展开成别的全拼来凑。
	if got := eng.Convert("sruf"); len(got) != 1 || got[0].Word != "输入法" {
		t.Fatalf("Convert(sruf) = %v, want only 输入法", abbrevWords(got, 4))
	}
	if got := eng.Convert("nihao"); len(got) == 0 || got[0].Word != "你好" {
		t.Fatalf("full pinyin nihao changed: %+v", got)
	}
}

func TestReviewedAbbreviationRemovals(t *testing.T) {
	eng := loadRealEngine(t)
	for _, c := range eng.Convert("wcnm") {
		if c.Word == "我操你妈" || c.Word == "我草泥马" {
			t.Errorf("removed abbreviation candidate returned: %s", c.Word)
		}
	}
}

func TestSessionAbbreviationCommit(t *testing.T) {
	eng := loadRealEngine(t)
	sess := eng.NewSession()
	sess.SetInput("bjdt")
	st := sess.State()
	if len(st.Candidates) == 0 {
		t.Fatal("bjdt produced no candidates")
	}
	res := sess.SelectOnPage(0)
	if !res.Done || res.Committed == "" {
		t.Fatalf("bjdt commit = %+v", res)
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

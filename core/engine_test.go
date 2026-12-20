package imecore

import (
	"strings"
	"testing"
)

func testDict() *Dict {
	d := NewDict()
	add := func(word, py string, freq float64) {
		d.Add(word, strings.Fields(py), freq, SourceSys)
	}
	add("你", "ni", 100)
	add("好", "hao", 100)
	add("吗", "ma", 60)
	add("我", "wo", 100)
	add("是", "shi", 100)
	add("在", "zai", 90)
	add("这", "zhe", 92)
	add("的", "de", 100)
	add("中", "zhong", 88)
	add("国", "guo", 80)
	add("中国", "zhong guo", 92)
	add("你好", "ni hao", 98)
	add("您好", "ni hao", 90)
	add("你好吗", "ni hao ma", 75)
	add("今天", "jin tian", 80)
	add("时间", "shi jian", 84)
	add("苹果", "ping guo", 82)
	add("快乐", "kuai le", 80)
	add("西安", "xi an", 85)
	add("先", "xian", 85)
	add("女", "nv", 80)
	add("忽略", "hu lue", 78)
	return d
}

func TestConvertSentenceNotLastWord(t *testing.T) {
	d := testDict()
	got := Convert("woshi", d, nil)
	if len(got) == 0 || got[0].Word != "我是" {
		t.Fatalf("woshi top = %+v, want 我是", got)
	}
}

func TestConvertFourSyllableSentenceBeatsPrefix(t *testing.T) {
	d := testDict()
	got := Convert("wozaizhede", d, nil)
	if len(got) == 0 || got[0].Word != "我在这的" {
		t.Fatalf("wozaizhede top = %+v, want 我在这的", got)
	}
}

func TestExactSentenceBeatsFuzzyScelWord(t *testing.T) {
	d := testDict()
	d.Add("我司", []string{"wo", "si"}, 22, SourcePhrase)
	got := Convert("woshi", d, nil)
	if len(got) == 0 || got[0].Word != "我是" {
		t.Fatalf("woshi top = %+v, want 我是", got)
	}
}

func TestConvertKnownPhrases(t *testing.T) {
	d := testDict()
	for _, c := range []struct{ in, want string }{
		{"nihao", "你好"},
		{"nihaoma", "你好吗"},
		{"zhongguo", "中国"},
		{"jintian", "今天"},
		{"kuaile", "快乐"},
		{"hulue", "忽略"},
	} {
		got := Convert(c.in, d, nil)
		if len(got) == 0 || got[0].Word != c.want {
			t.Errorf("%s top = %+v, want %s", c.in, got, c.want)
		}
	}
}

func TestConvertPartialPinyin(t *testing.T) {
	d := testDict()
	for _, in := range []string{"nih", "niha"} {
		got := Convert(in, d, nil)
		if len(got) == 0 || got[0].Word != "你好" {
			t.Errorf("%s top = %+v, want 你好", in, got)
		}
	}
}

func TestContinuationWhenLastSyllableNotExtendable(t *testing.T) {
	d := testDict()
	u := NewUserDict()
	u.Learn("人工智能", []string{"ren", "gong", "zhi", "neng"})

	got := Convert("rengong", d, u)
	if len(got) == 0 || got[0].Word != "人工智能" {
		t.Fatalf("rengong = %+v, want 人工智能", got)
	}
	got = Convert("ping", d, nil)
	if len(got) == 0 || got[0].Word != "苹果" {
		t.Fatalf("ping = %+v, want 苹果", got)
	}
}

func TestConvertFuzzyAndCorrection(t *testing.T) {
	d := testDict()
	d.Add("湖南", []string{"hu", "nan"}, 85, SourceSys)
	d.Add("人民", []string{"ren", "min"}, 85, SourceSys)
	d.Add("房间", []string{"fang", "jian"}, 85, SourceSys)
	d.Add("成功", []string{"cheng", "gong"}, 85, SourceSys)
	d.Add("水流", []string{"shui", "liu"}, 85, SourceSys)
	d.Add("春天", []string{"chun", "tian"}, 85, SourceSys)

	for _, c := range []struct{ in, want string }{
		{"zongguo", "中国"},
		{"funan", "湖南"},
		{"lenmin", "人民"},
		{"fanjian", "房间"},
		{"zhognguo", "中国"},
		{"zhomgguo", "中国"},
		{"shueiliou", "水流"},
		{"chuentian", "春天"},
		{"cengong", "成功"},
	} {
		got := Convert(c.in, d, nil)
		if len(got) == 0 || got[0].Word != c.want {
			t.Errorf("%s top = %+v, want %s", c.in, got, c.want)
		}
	}
}

func TestEngineFuzzyToggle(t *testing.T) {
	cfg := DefaultConfig()
	cfg.EnableFuzzy = false
	cfg.EnableTypoCorrection = false
	eng := NewEngine(cfg)
	eng.AddWord("中国", []string{"zhong", "guo"}, 92, SourceSys)

	got := eng.Convert("zongguo")
	for _, c := range got {
		if c.Word == "中国" {
			t.Fatalf("fuzzy disabled should not match zongguo -> 中国, got %+v", got)
		}
	}
	cfg.EnableFuzzy = true
	eng.SetConfig(cfg)
	got = eng.Convert("zongguo")
	if len(got) == 0 || got[0].Word != "中国" {
		t.Fatalf("fuzzy enabled should match zongguo -> 中国, got %+v", got)
	}
}

func TestSeparatorsAndUmlaut(t *testing.T) {
	d := testDict()
	if got := Convert("xi'an", d, nil); len(got) == 0 || got[0].Word != "西安" {
		t.Fatalf("xi'an = %+v, want 西安", got)
	}
	if got := Convert("ni hao", d, nil); len(got) == 0 || got[0].Word != "你好" {
		t.Fatalf("ni hao = %+v, want 你好", got)
	}
	if got := Convert("nü", d, nil); len(got) == 0 || got[0].Word != "女" {
		t.Fatalf("nü = %+v, want 女", got)
	}
}

func TestNoDuplicateCandidateWords(t *testing.T) {
	d := NewDict()
	d.Add("门当户对", []string{"men", "dan", "hu", "dui"}, 24, SourcePhrase)
	d.Add("门当户对", []string{"meng", "dang", "hu", "dui"}, 24, SourcePhrase)
	got := Convert("mengdanghudui", d, nil)
	cnt := 0
	for _, c := range got {
		if c.Word == "门当户对" {
			cnt++
		}
	}
	if cnt != 1 {
		t.Fatalf("门当户对 appeared %d times", cnt)
	}
}

func TestUserWordOutranksSystemAndLRU(t *testing.T) {
	d := testDict()
	u := NewUserDict()
	u.Learn("你好", []string{"ni", "hao"})
	u.Learn("您好", []string{"ni", "hao"})
	got := Convert("nihao", d, u)
	if len(got) == 0 || got[0].Word != "您好" || got[0].Src != SourceUser {
		t.Fatalf("nihao = %+v, want user 您好", got)
	}
}

func TestUserPolyphonePreservedAndNilDict(t *testing.T) {
	u := NewUserDict()
	u.Learn("长", []string{"chang"})
	u.Learn("长", []string{"zhang"})
	if got := Convert("chang", nil, u); len(got) == 0 || got[0].Word != "长" {
		t.Fatalf("chang = %+v, want 长", got)
	}
	if got := Convert("zhang", nil, u); len(got) == 0 || got[0].Word != "长" {
		t.Fatalf("zhang = %+v, want 长", got)
	}
}

func TestPartialDoesNotSwallowLongerPhrase(t *testing.T) {
	d := testDict()
	d.Add("你好买东西", []string{"ni", "hao", "mai", "dong", "xi"}, 70, SourceSys)
	got := Convert("nihaoma", d, nil)
	if len(got) == 0 || got[0].Word != "你好吗" {
		t.Fatalf("nihaoma = %+v, want 你好吗", got)
	}
	for _, c := range got {
		if c.Word == "你好买东西" {
			t.Fatalf("nihaoma should not include 你好买东西")
		}
	}
}

func TestFuzzyOfDoesNotGrowIng(t *testing.T) {
	for _, s := range FuzzyOf("ming") {
		if s == "mingg" {
			t.Fatalf("FuzzyOf(ming) produced mingg")
		}
	}
	hasMin := false
	for _, s := range FuzzyOf("ming") {
		if s == "min" {
			hasMin = true
		}
	}
	if !hasMin {
		t.Fatalf("FuzzyOf(ming) missing min")
	}
}

func TestPrefixFillUpToMaxCandidatesWhenFullIsSparse(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxCandidates = 12
	eng := NewEngine(cfg)

	// Build a 16-syllable input where only 1 full candidate exists, while each prefix
	// length 1..15 produces a distinct prefix candidate (so len(full)=1, len(prefix)=15).
	syls := []string{
		"ni", "hao", "ma", "wo", "hen", "ai", "zhong", "guo",
		"bei", "jing", "da", "xue", "tian", "qi", "zhen", "bang",
	}
	chars := []string{
		"你", "好", "吗", "我", "很", "爱", "中", "国",
		"北", "京", "大", "学", "天", "气", "真", "棒",
	}
	for i := range syls {
		eng.AddWord(chars[i], []string{syls[i]}, 90, SourceSys)
	}

	got := eng.Convert(strings.Join(syls, "'"))
	if len(got) != 12 {
		t.Fatalf("len(Convert) = %d, want 12 (should fill remaining slots with prefix candidates)", len(got))
	}
	if !got[0].Full {
		t.Fatalf("top1 = %+v, want full candidate", got[0])
	}
}

func TestDictBackfillBigramIDPropagatesToPrefixIndex(t *testing.T) {
	d := NewDict()
	d.Add("中国", []string{"zhong", "guo"}, 100, SourceSys)
	// Same word added with lower score (rawCost=0, score=50) but non-zero BigramID.
	d.addEntry("中国", []string{"zhong", "guo"}, 50, 0, 42, SourceSys, false)
	d.Finalize()

	pref := d.lookup([]string{"zhong", "g"}, true, false)
	foundPref := false
	for _, e := range pref {
		if e.Word == "中国" {
			foundPref = true
			if e.BigramID != 42 {
				t.Fatalf("byLastPrefix BigramID = %d, want 42", e.BigramID)
			}
		}
	}
	if !foundPref {
		t.Fatal("byLastPrefix missing 中国")
	}

	cont := d.lookupCont([]string{"zhong"})
	foundCont := false
	for _, e := range cont {
		if e.Word == "中国" {
			foundCont = true
			if e.BigramID != 42 {
				t.Fatalf("bySylPrefix BigramID = %d, want 42", e.BigramID)
			}
		}
	}
	if !foundCont {
		t.Fatal("bySylPrefix missing 中国")
	}
}

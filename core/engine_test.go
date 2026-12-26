package imecore

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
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

func TestEngineCloseIdempotentAndConcurrentSafe(t *testing.T) {
	var nilEng *Engine
	if err := nilEng.Close(); err != nil {
		t.Fatalf("nil Engine.Close() = %v, want nil", err)
	}

	tmp := t.TempDir()
	dictPath := filepath.Join(tmp, "imecore_dict.bin")
	if err := os.WriteFile(dictPath, buildMinimalIMCD(), 0o600); err != nil {
		t.Fatal(err)
	}
	yamlOverlay := "今天天气\tjin tian tian qi\t250000\n"
	if err := os.WriteFile(filepath.Join(tmp, "custom.dict.yaml"), []byte(yamlOverlay), 0o600); err != nil {
		t.Fatal(err)
	}

	eng := NewEngine(DefaultConfig())
	if _, err := eng.LoadDataDir(tmp); err != nil {
		t.Fatalf("initial LoadDataDir: %v", err)
	}
	// Reloading LoadDataDir on the same Engine must cleanly replace previous state.
	if _, err := eng.LoadDataDir(tmp); err != nil {
		t.Fatalf("reload LoadDataDir: %v", err)
	}

	userPath := filepath.Join(tmp, "user.dict")
	if err := eng.UserDict().OpenUserDict(userPath, 30*time.Second); err != nil {
		t.Fatalf("OpenUserDict: %v", err)
	}
	eng.LearnPinyin("你好", "ni hao")

	savedCands := eng.Convert("nihao")
	if len(savedCands) == 0 || savedCands[0].Word != "你好" {
		t.Fatalf("Convert(nihao) before Close = %+v, want 你好", savedCands)
	}
	sess := eng.NewSession()
	sess.SetInput("nihao")
	savedState := sess.State()
	if len(savedState.Candidates) == 0 || savedState.Candidates[0].Word != "你好" {
		t.Fatalf("Session.State before Close = %+v", savedState)
	}

	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			localSess := eng.NewSession()
			for i := 0; i < 40; i++ {
				_ = eng.Convert("nihao")
				_ = eng.ConvertWithContext("jintiantianqi", "今天")
				_ = eng.Associate("今天")
				localSess.SetInput("nihao")
				_ = localSess.State()
			}
		}(g)
	}
	for g := 0; g < 2; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			time.Sleep(2 * time.Millisecond)
			if err := eng.Close(); err != nil {
				t.Errorf("concurrent Engine.Close() error: %v", err)
			}
		}()
	}
	wg.Wait()

	// Idempotent post-close call.
	if err := eng.Close(); err != nil {
		t.Fatalf("second Engine.Close() = %v, want nil", err)
	}

	// Previously returned Candidate strings and Session snapshot must remain valid on the Go heap.
	if savedCands[0].Word != "你好" || !strings.Contains(savedCands[0].Pinyin, "ni") {
		t.Fatalf("savedCands corrupted after Close: %+v", savedCands[0])
	}
	afterSessState := sess.State()
	if len(afterSessState.Candidates) == 0 || afterSessState.Candidates[0].Word != "你好" {
		t.Fatalf("existing Session.State corrupted after Close: %+v", afterSessState)
	}

	// Queries after Close must degrade gracefully without panicking or touching unmapped memory.
	if st := eng.Stats(); st.DictEntries != 0 || st.HasMLP {
		t.Fatalf("Stats after Close = %+v, want empty", st)
	}
	_ = eng.Convert("nihao")
	_ = eng.Associate("今天")
	sess.SetInput("zhongguo")
	_ = sess.State()

	// UserDict lock must have been released and snapshot flushed so a new Engine can open it immediately.
	eng2 := NewEngine(DefaultConfig())
	defer func() { _ = eng2.Close() }()
	if err := eng2.UserDict().OpenUserDict(userPath, 30*time.Second); err != nil {
		t.Fatalf("re-opening user.dict after Close failed (lock leaked?): %v", err)
	}
	if eng2.Stats().UserWords < 1 {
		t.Fatalf("flushed UserWords = %d, want >= 1", eng2.Stats().UserWords)
	}

	// Partial failure during LoadDataDir must roll back cleanly.
	badDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(badDir, "imecore_dict.bin"), buildMinimalIMCD(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, "imecore_assoc.bin"), []byte("bad-magic"), 0o600); err != nil {
		t.Fatal(err)
	}
	engBad := NewEngine(DefaultConfig())
	defer func() { _ = engBad.Close() }()
	if _, err := engBad.LoadDataDir(badDir); err == nil {
		t.Fatal("LoadDataDir with corrupt assoc should fail")
	}
	if engBad.Stats().DictEntries != 0 {
		t.Fatalf("failed LoadDataDir did not roll back partial dict: %+v", engBad.Stats())
	}
}

func TestV2SpanLookupZeroAllocAndConvertAllocs(t *testing.T) {
	eng := loadRealEngine(t)
	d := eng.Dict()
	if !d.hasV2 {
		t.Skip("skipping v2 zero-alloc span check on v1 dictionary")
	}

	entryBuf := make([]Entry, 0, 64)
	sylArena := make([]string, 0, 512)
	q1 := []string{"ni"}
	q2 := []string{"ni", "hao"}
	qPref := []string{"ni", "h"}
	qCont := []string{"ren", "gong"}

	if a := testing.AllocsPerRun(100, func() {
		entryBuf = d.appendExactLimit(entryBuf[:0], q1, 24)
		if len(entryBuf) == 0 {
			t.Fatal("empty 1-syl lookup")
		}
	}); a != 0 {
		t.Fatalf("1-syl appendExactLimit allocs = %v, want 0", a)
	}

	if a := testing.AllocsPerRun(100, func() {
		sylArena = sylArena[:0]
		entryBuf = d.appendExactLimitInto(entryBuf[:0], q2, 24, &sylArena)
		if len(entryBuf) == 0 {
			t.Fatal("empty 2-syl lookup")
		}
	}); a != 0 {
		t.Fatalf("2-syl appendExactLimitInto allocs = %v, want 0", a)
	}

	if a := testing.AllocsPerRun(100, func() {
		sylArena = sylArena[:0]
		entryBuf = d.appendOptsLimitInto(entryBuf[:0], qPref, true, true, true, 16, &sylArena)
		if len(entryBuf) == 0 {
			t.Fatal("empty partial lookup")
		}
	}); a != 0 {
		t.Fatalf("partial appendOptsLimitInto allocs = %v, want 0", a)
	}

	if a := testing.AllocsPerRun(100, func() {
		sylArena = sylArena[:0]
		entryBuf = d.appendContInto(entryBuf[:0], qCont, &sylArena)
		if len(entryBuf) == 0 {
			t.Fatal("empty cont lookup")
		}
	}); a != 0 {
		t.Fatalf("appendContInto allocs = %v, want 0", a)
	}

	for _, q := range []string{"tian", "nihao", "rengongzhineng", "jintiantianqihenhao"} {
		a := testing.AllocsPerRun(50, func() {
			cands := eng.Convert(q)
			if len(cands) == 0 {
				t.Fatalf("Convert(%q) returned empty", q)
			}
		})
		t.Logf("Convert(%q) AllocsPerRun = %.1f", q, a)
	}
	for _, w := range []string{"今天", "在"} {
		a := testing.AllocsPerRun(50, func() {
			cands := eng.Associate(w)
			if len(cands) == 0 {
				t.Fatalf("Associate(%q) returned empty", w)
			}
		})
		t.Logf("Associate(%q) AllocsPerRun = %.1f", w, a)
	}
}

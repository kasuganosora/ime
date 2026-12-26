package imecore

import (
	"math"
	"testing"
)

func useKeyboardTestConfig(t *testing.T, eng *Engine, mutate func(*Config)) {
	t.Helper()
	old := eng.Config()
	cfg := DefaultConfig()
	cfg.EnableRerank = old.EnableRerank
	if mutate != nil {
		mutate(&cfg)
	}
	eng.SetConfig(cfg)
	t.Cleanup(func() { eng.SetConfig(old) })
}

func candidateRank(cands []Candidate, word string) int {
	for i, c := range cands {
		if c.Word == word {
			return i + 1
		}
	}
	return 0
}

func TestKeyboardTypoCorrectionFollowsLiteralCandidates(t *testing.T) {
	eng := loadRealEngineWithMLP(t)
	useKeyboardTestConfig(t, eng, nil)

	cands := eng.Convert("shenzhendi")
	if len(cands) == 0 || cands[0].Word != "深圳地" {
		t.Fatalf("literal reading should stay first, got %v", abbrevWords(cands, 6))
	}
	if rank := candidateRank(cands, "深圳市"); rank != 2 {
		t.Fatalf("Convert(shenzhendi) 深圳市 rank = %d, want 2; got %v", rank, abbrevWords(cands, 12))
	}
	if len(cands) > eng.Config().MaxCandidates {
		t.Fatalf("returned %d candidates, MaxCandidates=%d", len(cands), eng.Config().MaxCandidates)
	}

	ctx := eng.ConvertWithContext("shenzhendi", "我在")
	if len(ctx) == 0 || ctx[0].Word != "深圳地" {
		t.Fatalf("context conversion should keep the literal first candidate, got %v", abbrevWords(ctx, 6))
	}
	if rank := candidateRank(ctx, "深圳市"); rank != 2 {
		t.Fatalf("context 深圳市 rank = %d, want 2; got %v", rank, abbrevWords(ctx, 12))
	}

	for _, tc := range []struct{ keys, want string }{
		{"shenzhendhi", "深圳市"},
		{"wozaishenzhendhi", "我在深圳市"},
	} {
		got := eng.Convert(tc.keys)
		if len(got) == 0 || got[0].Word != tc.want {
			t.Fatalf("Convert(%s) top = %v, want %s", tc.keys, abbrevWords(got, 8), tc.want)
		}
	}
	if rank := candidateRank(eng.Convert("wozaishenzhendi"), "我在深圳市"); rank == 0 || rank > 5 {
		t.Fatalf("Convert(wozaishenzhendi) 我在深圳市 rank = %d, want within first 5", rank)
	}
	if got := eng.Convert("wozaishenzhendi"); got[0].Word == "我在深圳市" {
		t.Fatalf("default conservative mode should keep the literal top for wozaishenzhendi, got %v", abbrevWords(got, 6))
	}

	if got := eng.Convert("nihao"); len(got) == 0 || got[0].Word != "你好" {
		t.Fatalf("full pinyin nihao changed: %v", abbrevWords(got, 4))
	}
	if got := eng.Convert("zongguo"); len(got) == 0 || got[0].Word != "中国" {
		t.Fatalf("fuzzy zongguo changed: %v", abbrevWords(got, 4))
	}
}

func TestKeyboardTypoCorrectionCoversPublicEditTypes(t *testing.T) {
	eng := loadRealEngineWithMLP(t)
	useKeyboardTestConfig(t, eng, nil)

	cases := []struct {
		keys    string
		literal string
		want    string
	}{
		{"shenem", "神恶魔", "什么"},
		{"laing", "", "两"},
		{"xieixe", "", "谢谢"},
		{"dianao", "点拗", "电脑"},
		{"xianza", "闲杂", "现在"},
		{"zhdiao", "摘掉", "知道"},
		{"shanghaai", "赏罚爱", "上海"},
	}
	for _, tc := range cases {
		cands := eng.Convert(tc.keys)
		if len(cands) == 0 {
			t.Errorf("Convert(%s) returned no candidates", tc.keys)
			continue
		}
		if tc.literal != "" && cands[0].Word != tc.literal {
			t.Errorf("Convert(%s) top = %q, want literal %q; got %v", tc.keys, cands[0].Word, tc.literal, abbrevWords(cands, 6))
		}
		if rank := candidateRank(cands, tc.want); rank == 0 || rank > 5 {
			t.Errorf("Convert(%s) %s rank = %d, want within first 5; got %v", tc.keys, tc.want, rank, abbrevWords(cands, 12))
		}
	}

	ctx := eng.ConvertWithContext("dianao", "我在")
	if len(ctx) == 0 || ctx[0].Word != "点拗" {
		t.Fatalf("context conversion should keep the literal first candidate, got %v", abbrevWords(ctx, 6))
	}
	if rank := candidateRank(ctx, "电脑"); rank == 0 || rank > 5 {
		t.Fatalf("ConvertWithContext(dianao, 我在) 电脑 rank = %d, want within first 5; got %v", rank, abbrevWords(ctx, 16))
	}

	if got := eng.Convert("el"); len(got) == 0 || got[0].Word != "恶劣" {
		t.Fatalf("jianpin el changed: %v", abbrevWords(got, 4))
	}
	if got := eng.Convert("bjdx"); len(got) == 0 || got[0].Word != "北京大学" {
		t.Fatalf("jianpin bjdx changed: %v", abbrevWords(got, 4))
	}
}

func TestKeyboardCorrectionSwitchesAreIndependent(t *testing.T) {
	eng := loadRealEngineWithMLP(t)
	useKeyboardTestConfig(t, eng, func(cfg *Config) {
		cfg.EnableFuzzy = true
		cfg.EnableTypoCorrection = false
	})

	// 只关闭键盘纠错：模糊音仍然生效，键盘编辑候选消失。
	if candidateRank(eng.Convert("shenzhendi"), "深圳市") != 0 {
		t.Fatalf("typo correction disabled should not produce 深圳市 for shenzhendi")
	}
	if candidateRank(eng.Convert("shenem"), "什么") != 0 {
		t.Fatalf("typo correction disabled should not produce 什么 for shenem")
	}
	if got := eng.Convert("shenzhendhi"); len(got) != 0 {
		t.Fatalf("typo correction disabled should not decode shenzhendhi, got %v", abbrevWords(got, 6))
	}
	if got := eng.Convert("zongguo"); len(got) == 0 || got[0].Word != "中国" {
		t.Fatalf("fuzzy pinyin should still work with typo correction disabled: %v", abbrevWords(got, 4))
	}

	// 只关闭模糊音：键盘错键（包括漏掉 h 的 zhongguo）仍可纠正。
	cfg := eng.Config()
	cfg.EnableFuzzy = false
	cfg.EnableTypoCorrection = true
	eng.SetConfig(cfg)
	for _, tc := range []struct{ keys, want string }{
		{"dianao", "电脑"},
		{"shenem", "什么"},
		{"shenzhendhi", "深圳市"},
	} {
		if rank := candidateRank(eng.Convert(tc.keys), tc.want); rank == 0 || rank > 5 {
			t.Errorf("fuzzy off, typo on: Convert(%s) %s rank = %d, want within first 5", tc.keys, tc.want, rank)
		}
	}

	// 两个开关都关闭：不再产生上述键盘纠错，传统模糊音结果也消失。
	cfg.EnableFuzzy = false
	cfg.EnableTypoCorrection = false
	eng.SetConfig(cfg)
	if candidateRank(eng.Convert("dianao"), "电脑") != 0 {
		t.Fatalf("both off should not produce 电脑 for dianao")
	}
	if got := eng.Convert("zongguo"); len(got) == 0 || got[0].Word == "中国" {
		t.Fatalf("both off should not fuzzy-correct zongguo to 中国, got %v", abbrevWords(got, 4))
	}
}

func TestPreferCorrectionAllowsConfidentPromotion(t *testing.T) {
	eng := loadRealEngineWithMLP(t)
	useKeyboardTestConfig(t, eng, func(cfg *Config) {
		cfg.PreferCorrection = true
	})

	for _, tc := range []struct {
		keys, ctx, want string
	}{
		{"shenzhendi", "", "深圳市"},
		{"shenem", "", "什么"},
		{"dianao", "", "电脑"},
		{"xianza", "", "现在"},
		{"shanghaai", "", "上海"},
		{"shenzhendhi", "", "深圳市"},
		{"wozaishenzhendhi", "", "我在深圳市"},
		{"shenzhendi", "我在", "深圳市"},
		{"dianao", "我在", "电脑"},
	} {
		var got []Candidate
		if tc.ctx == "" {
			got = eng.Convert(tc.keys)
		} else {
			got = eng.ConvertWithContext(tc.keys, tc.ctx)
		}
		if len(got) == 0 || got[0].Word != tc.want {
			t.Fatalf("prefer correction: Convert(%s, ctx=%q) top = %v, want %s", tc.keys, tc.ctx, abbrevWords(got, 6), tc.want)
		}
	}

	// 自动越过原样首选必须克制：单字偶然成词、纯声母简拼、混拼简拼都不能被抢走。
	for _, tc := range []struct{ keys, want string }{
		{"el", "恶劣"},
		{"bjdx", "北京大学"},
		{"srf", "输入法"},
		{"wcnm", "我操你妈"},
		{"zhdiao", "摘掉"},
		{"laing", "来南宫"},
	} {
		got := eng.Convert(tc.keys)
		if len(got) == 0 || got[0].Word != tc.want {
			t.Errorf("prefer correction changed protected top for %s: got %v, want %s", tc.keys, abbrevWords(got, 6), tc.want)
		}
	}
	if rank := candidateRank(eng.Convert("zhdiao"), "知道"); rank == 0 || rank > 5 {
		t.Errorf("zhdiao 知道 rank = %d, want within first 5", rank)
	}
}

func TestCorrectionCandidatesRespectLimitScoreAndUniqueness(t *testing.T) {
	eng := loadRealEngineWithMLP(t)
	useKeyboardTestConfig(t, eng, nil)

	queries := []string{
		"shenzhendhi", "wozaishenzhendhi", "shenzhendi", "shenem", "dianao",
		"xianza", "shanghaai", "zhdiao", "laing", "xieixe", "wozaishenzhendi",
		"nihao", "zongguo", "bjdx", "shi",
	}
	for _, maxOut := range []int{20, 10, 5, 3, 2, 1} {
		cfg := eng.Config()
		cfg.MaxCandidates = maxOut
		eng.SetConfig(cfg)
		for _, q := range queries {
			got := eng.Convert(q)
			if len(got) > maxOut {
				t.Errorf("MaxCandidates=%d: Convert(%q) returned %d candidates", maxOut, q, len(got))
			}
			seen := make(map[string]bool, len(got))
			for i, c := range got {
				if c.Word == "" || seen[c.Word] {
					t.Errorf("MaxCandidates=%d: Convert(%q) duplicate/empty word at %d: %q", maxOut, q, i, c.Word)
				}
				seen[c.Word] = true
				if math.IsNaN(c.Score) || math.IsInf(c.Score, 0) {
					t.Errorf("MaxCandidates=%d: Convert(%q)[%d] non-finite score %v", maxOut, q, i, c.Score)
				}
				if i > 0 && got[i-1].Score <= c.Score {
					t.Errorf("MaxCandidates=%d: Convert(%q) scores not strictly descending at %d: %v <= %v", maxOut, q, i, got[i-1].Score, c.Score)
					break
				}
			}
		}
	}
}

func TestCorrectionInsertionFollowsLastStrongerNormal(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxCandidates = 10
	// MLP 层内重排会让正常候选的 rankScore 不随顺序单调；这里显式使用
	// 这种形态，防止用“更高分的条数”作为插入下标而把纠错放到弱候选前。
	normal := []Candidate{
		{Word: "强", rankScore: 10},
		{Word: "弱", rankScore: 8},
		{Word: "次强", rankScore: 9},
	}
	corrections := []Candidate{{Word: "纠错", rankScore: 8.5, correction: true, correctionPenalty: 1}}
	got := mergeCorrectionCandidates(normal, corrections, cfg, maxKeyboardShown)
	if len(got) != 4 {
		t.Fatalf("merged length = %d, want 4: %+v", len(got), got)
	}
	idx := candidateRank(got, "纠错")
	if idx != 4 {
		t.Fatalf("correction must follow every normal candidate with rankScore >= 8.5, rank=%d got=%v", idx, wordsOf(got))
	}
	for i := idx; i < len(got); i++ {
		if got[i].rankScore > 8.5 {
			t.Fatalf("normal candidate %q with rankScore %.2f appears after correction %.2f", got[i].Word, got[i].rankScore, 8.5)
		}
	}
	for i := 1; i < len(got); i++ {
		if got[i-1].Score <= got[i].Score {
			t.Fatalf("presentation scores not strictly descending: %v <= %v", got[i-1].Score, got[i].Score)
		}
	}
}

func TestKeyboardCorrectionPositiveFeedbackDoesNotDemote(t *testing.T) {
	eng := loadRealEngineWithMLP(t)
	useKeyboardTestConfig(t, eng, nil)
	oldUser := eng.user
	eng.user = NewUserDict()
	t.Cleanup(func() { eng.user = oldUser })

	before := eng.Convert("shenzhendi")
	idx := -1
	for i, c := range before {
		if c.Word == "深圳市" {
			idx = i
			if !c.correction {
				t.Fatalf("before feedback 深圳市 should be a correction candidate: %+v", c)
			}
			break
		}
	}
	if idx < 0 {
		t.Fatal("Convert(shenzhendi) missing 深圳市 before feedback")
	}
	beforeRank := idx + 1
	beforeScore := before[idx].rankScore

	sess := eng.NewSession()
	sess.SetInput("shenzhendi")
	res := sess.Select(idx)
	if !res.Handled || !res.Done || res.Committed != "深圳市" {
		t.Fatalf("selecting correction failed: %+v", res)
	}
	if got := eng.Stats().UserWords; got != 1 {
		t.Fatalf("UserWords after selecting correction = %d, want 1", got)
	}

	after := eng.Convert("shenzhendi")
	rank := candidateRank(after, "深圳市")
	if rank == 0 || rank > beforeRank {
		t.Fatalf("positive feedback demoted 深圳市: before=%d after=%d", beforeRank, rank)
	}
	chosen := after[rank-1]
	if !chosen.correction || chosen.Src != SourceUser {
		t.Fatalf("after feedback 深圳市 should remain a user-sourced correction: %+v", chosen)
	}
	if chosen.rankScore < beforeScore {
		t.Fatalf("positive feedback lowered correction rankScore: before=%v after=%v", beforeScore, chosen.rankScore)
	}
}

func TestKeyboardCorrectionUsesContextBeforeTruncation(t *testing.T) {
	eng := loadRealEngineWithMLP(t)
	useKeyboardTestConfig(t, eng, nil)

	got := eng.ConvertWithContext("shi", "今天天气很好")
	if len(got) == 0 || got[0].Word != "是" {
		t.Fatalf("context conversion top = %v, want 是", abbrevWords(got, 6))
	}
	for _, want := range []string{"吃", "睡", "食"} {
		if rank := candidateRank(got, want); rank == 0 || rank > 8 {
			t.Errorf("context should surface same-edit near-homophone %s within top 8, rank=%d, got=%v", want, rank, abbrevWords(got, 10))
		}
	}
	if rank := candidateRank(got, "屎"); rank != 0 && rank <= 8 {
		t.Fatalf("context rerank should push 屎 out of top 8, got %v", abbrevWords(got, 10))
	}
	if len(got) > eng.Config().MaxCandidates {
		t.Fatalf("context returned %d > MaxCandidates=%d", len(got), eng.Config().MaxCandidates)
	}
}

func candidateHas(cands []Candidate, word string) bool {
	return candidateRank(cands, word) > 0
}

func TestCorrectRepeatedKeysBoundariesAndSentenceTails(t *testing.T) {
	eng := loadRealEngineWithMLP(t)
	useKeyboardTestConfig(t, eng, nil)
	for _, tc := range []struct {
		keys, want string
		maxRank    int
	}{
		{"ni'hoa", "你好", 3},
		{"nihaoo", "你好", 2},
		{"xiexiee", "谢谢", 2},
		{"zhong'guoo", "中国", 2},
		{"woxiangchifna", "我想吃饭", 1},
		{"woxiangqushangahi", "我想去上海", 1},
	} {
		got := eng.Convert(tc.keys)
		rank := candidateRank(got, tc.want)
		if rank < 1 || rank > tc.maxRank {
			t.Errorf("%s: %s rank %d, got %v", tc.keys, tc.want, rank, abbrevWords(got, 6))
			continue
		}
		c := got[rank-1]
		if !c.Full || c.ConsumedChars != len(tc.keys) || candidateRank(got[rank:], tc.want) != 0 {
			t.Errorf("%s: expected unique complete correction, got %+v", tc.keys, c)
		}
	}
	for _, c := range eng.Convert("xi'an") {
		if c.correction && c.Pinyin == "xian" {
			t.Fatal("correction removed an explicit syllable boundary")
		}
	}
}

func TestPhoneticRulesDecoupledFromFuzzy(t *testing.T) {
	eng := loadRealEngineWithMLP(t)

	// 1. EnableFuzzy=false, EnableTypoCorrection=true, PreferCorrection=true:
	// Fixed phonetic typo rules (gn/mg/uen/iou/uei) and retroflex-initial slip (shenzhendi) MUST work.
	useKeyboardTestConfig(t, eng, func(cfg *Config) {
		cfg.EnableFuzzy = false
		cfg.EnableTypoCorrection = true
		cfg.PreferCorrection = true
	})
	for _, tc := range []struct{ keys, want string }{
		{"zhognguo", "中国"},
		{"zhomgguo", "中国"},
		{"shueiliou", "水流"},
		{"chuentian", "春天"},
		{"liouxing", "流行"},
		{"hueijia", "回家"},
		{"duenshi", "顿时"},
		{"pegnyou", "朋友"},
		{"liagnge", "两个"},
		{"dianiygn", "电影"},
		{"zhognguohechuentian", "中国和春天"},
		{"wozaizhognguoshenzhendhi", "我在中国深圳市"},
		{"shenzhendi", "深圳市"},
		{"wozaishenzhendi", "我在深圳市"},
	} {
		got := eng.Convert(tc.keys)
		if len(got) == 0 || got[0].Word != tc.want {
			t.Errorf("Fuzzy=false,Typo=true Convert(%q) top = %v, want %s", tc.keys, abbrevWords(got, 5), tc.want)
		}
	}

	// 2. EnableFuzzy=true, EnableTypoCorrection=false:
	// Dialectal fuzzy works (zongguo->中国), while fixed phonetic typo rules turn OFF cleanly.
	cfg := DefaultConfig()
	cfg.EnableFuzzy = true
	cfg.EnableTypoCorrection = false
	eng.SetConfig(cfg)
	if got := eng.Convert("zongguo"); len(got) == 0 || got[0].Word != "中国" {
		t.Fatalf("Fuzzy=true,Typo=false should still decode zongguo->中国, got %v", abbrevWords(got, 4))
	}
	for _, tc := range []struct{ keys, forbidden string }{
		{"zhognguo", "中国"},
		{"zhomgguo", "中国"},
		{"shueiliou", "水流"},
		{"dianiygn", "电影"},
	} {
		if candidateHas(eng.Convert(tc.keys), tc.forbidden) {
			t.Errorf("Fuzzy=true,Typo=false Convert(%q) still produced typo-rule candidate %s", tc.keys, tc.forbidden)
		}
	}
}

func TestOrthographicUmlautAndLuNuHabit(t *testing.T) {
	eng := loadRealEngineWithMLP(t)

	// Orthographic {j,q,x,y}+v/ü umlaut must work even when BOTH Fuzzy and TypoCorrection are disabled.
	useKeyboardTestConfig(t, eng, func(cfg *Config) {
		cfg.EnableFuzzy = false
		cfg.EnableTypoCorrection = false
	})
	for _, tc := range []struct{ keys, want string }{
		{"xvexi", "学习"},
		{"xüexi", "学习"},
		{"jvede", "觉得"},
		{"qvanbu", "全部"},
		{"yvanyin", "原因"},
		{"jvnren", "军人"},
		{"xvnzhao", "寻找"},
		{"qvnzhong", "群众"},
		{"yvnyong", "运用"},
		{"jvzhu", "居住"},
		{"qvshi", "趋势"},
		{"xvyao", "需要"},
		{"yvyin", "语音"},
		{"nvedai", "虐待"},
		{"nuedai", "虐待"},
	} {
		got := eng.Convert(tc.keys)
		if len(got) == 0 || got[0].Word != tc.want {
			t.Errorf("orthographic Convert(%q) = %v, want %s", tc.keys, abbrevWords(got, 4), tc.want)
		}
	}

	// Unidirectional lu->lv and nu->nv habit matching under default config:
	eng.SetConfig(DefaultConfig())
	for _, tc := range []struct{ keys, want string }{
		{"luyou", "路由"},
		{"nuli", "努力"},
		{"quluyou", "去旅游"},
		{"luse", "绿色"},
		{"falu", "法律"},
		{"xiaolu", "效率"},
		{"gailu", "概率"},
		{"pinlu", "频率"},
		{"fenbianlu", "分辨率"},
		{"nuhai", "女孩"},
		{"nupengyou", "女朋友"},
	} {
		got := eng.Convert(tc.keys)
		if len(got) == 0 || got[0].Word != tc.want {
			t.Errorf("habit lu/nu Convert(%q) = %v, want %s", tc.keys, abbrevWords(got, 4), tc.want)
		}
	}
}

func TestMultiTypoSentencesMultiWordPromiseAndContextBoost(t *testing.T) {
	eng := loadRealEngineWithMLP(t)
	useKeyboardTestConfig(t, eng, func(cfg *Config) {
		cfg.PreferCorrection = true
	})

	for _, tc := range []struct{ keys, want string }{
		// 2-typo disjoint span repair
		{"nihsoxiexiw", "你好谢谢"},
		{"wozaishenzhendhichifna", "我在深圳市吃饭"},
		{"jintisntisnqibucuo", "今天天气不错"},
		{"woxiangchifnaheshuijao", "我想吃饭和睡觉"},
		{"zaijosn", "再见"},
		// Multi-word DP promise scoring & trailing repeated vowel
		{"woqushenzhem", "我去深圳"},
		{"wpmenqushenzhen", "我们去深圳"},
		{"wozaishenzhendi", "我在深圳市"},
		{"wozaishenzhenchifam", "我在深圳吃饭"},
		{"pegnyoumennihaoo", "朋友们你好"},
		// Partial-prefix shadowing fix & unaligned abbrev non-hijack
		{"pengyo", "朋友"},
		{"jintisn", "今天"},
		{"disnhua", "电话"},
		{"zaijisn", "再见"},
		{"nihso", "你好"},
		{"wneti", "问题"},
		{"womne", "我们"},
	} {
		got := eng.Convert(tc.keys)
		if len(got) == 0 || got[0].Word != tc.want {
			t.Errorf("PreferCorrection Convert(%q) = %v, want %s", tc.keys, abbrevWords(got, 5), tc.want)
		}
	}

	// Context-boosted typo correction
	for _, tc := range []struct{ keys, prev, want string }{
		{"youxu", "玩", "游戏"},
		{"yisu", "很有", "意思"},
		{"shuijao", "去", "睡觉"},
		{"pinghuo", "吃", "苹果"},
		{"chifam", "我想", "吃饭"},
	} {
		got := eng.ConvertWithContext(tc.keys, tc.prev)
		if len(got) == 0 || got[0].Word != tc.want {
			t.Errorf("PreferCorrection ConvertWithContext(%q, %q) = %v, want %s", tc.keys, tc.prev, abbrevWords(got, 5), tc.want)
		}
	}

	// Incomplete -on finals (even with EnableFuzzy=false), palatal medial glide (shuijao),
	// strict-anomaly extra-key rescue (yignwei->因为), and exported Candidate.IsCorrected().
	cfg := DefaultConfig()
	cfg.EnableFuzzy = false
	cfg.EnableTypoCorrection = true
	cfg.PreferCorrection = true
	eng.SetConfig(cfg)
	for _, tc := range []struct {
		keys        string
		want        string
		wantCorFlag bool
	}{
		{"zhonwen", "中文", false},
		{"donxi", "东西", false},
		{"gonzuo", "工作", false},
		{"tonxue", "同学", false},
		{"zhonwengonzuo", "中文工作", false},
		{"donxihenhaoyon", "东西很好用", true},
		{"shuijao", "睡觉", true},
		{"shenzhendhi", "深圳市", true},
	} {
		got := eng.Convert(tc.keys)
		if len(got) == 0 || got[0].Word != tc.want {
			t.Errorf("Fuzzy=false incomplete-final/palatal Convert(%q) = %v, want %s", tc.keys, abbrevWords(got, 5), tc.want)
			continue
		}
		if tc.wantCorFlag && !got[0].IsCorrected() {
			t.Errorf("Convert(%q)[0] (%s) IsCorrected() = false, want true", tc.keys, got[0].Word)
		}
	}
	if rank := candidateRank(eng.Convert("yignwei"), "因为"); rank < 1 || rank > 3 {
		t.Errorf("Convert(yignwei) 因为 rank = %d, want in top 3, got %v", rank, abbrevWords(eng.Convert("yignwei"), 5))
	}
	if exact := eng.Convert("nihao"); len(exact) == 0 || exact[0].IsCorrected() {
		t.Errorf("exact Convert(nihao) IsCorrected() should be false: %+v", exact)
	}
}



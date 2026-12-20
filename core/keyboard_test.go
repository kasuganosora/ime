package imecore

import "testing"

func TestKeyboardTypoCorrectionFollowsLiteralCandidates(t *testing.T) {
	eng := loadRealEngine(t)

	cands := eng.Convert("shenzhendi")
	if len(cands) == 0 {
		t.Fatal("Convert(shenzhendi) returned no candidates")
	}
	if cands[0].Word == "深圳市" {
		t.Fatalf("literal reading should stay first, got %v", abbrevWords(cands, 6))
	}
	if !candidateHas(cands, "深圳市") {
		t.Fatalf("Convert(shenzhendi) missing 深圳市, got %v", abbrevWords(cands, 12))
	}
	if cands[0].Word == "深圳市" || (len(cands) > 1 && cands[1].Word == "深圳市") {
		t.Fatalf("correction should stay behind the literal candidates, got %v", abbrevWords(cands, 8))
	}

	ctx := eng.ConvertWithContext("shenzhendi", "我在")
	if len(ctx) == 0 || ctx[0].Word == "深圳市" {
		t.Fatalf("context conversion should keep the literal first candidate, got %v", abbrevWords(ctx, 6))
	}
	if !candidateHas(ctx, "深圳市") {
		t.Fatalf("ConvertWithContext(shenzhendi, 我在) missing 深圳市, got %v", abbrevWords(ctx, 12))
	}

	sentence := eng.Convert("wozaishenzhendi")
	if !candidateHas(sentence, "我在深圳市") {
		t.Fatalf("Convert(wozaishenzhendi) missing 我在深圳市, got %v", abbrevWords(sentence, 12))
	}

	if got := eng.Convert("nihao"); len(got) == 0 || got[0].Word != "你好" {
		t.Fatalf("full pinyin nihao changed: %v", abbrevWords(got, 4))
	}
	if got := eng.Convert("zongguo"); len(got) == 0 || got[0].Word != "中国" {
		t.Fatalf("fuzzy zongguo changed: %v", abbrevWords(got, 4))
	}
}

func TestKeyboardTypoCorrectionCoversPublicEditTypes(t *testing.T) {
	eng := loadRealEngine(t)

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
		{"zhdiao", "", "知道"},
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
		if tc.literal != "" && cands[0].Word == tc.want {
			t.Errorf("Convert(%s) put correction %q first, got %v", tc.keys, tc.want, abbrevWords(cands, 8))
		}
		if !candidateHas(cands, tc.want) {
			t.Errorf("Convert(%s) missing %s, got %v", tc.keys, tc.want, abbrevWords(cands, 16))
		}
	}

	ctx := eng.ConvertWithContext("dianao", "我在")
	if len(ctx) == 0 || ctx[0].Word == "电脑" {
		t.Fatalf("context conversion should keep the literal first candidate, got %v", abbrevWords(ctx, 6))
	}
	if !candidateHas(ctx, "电脑") {
		t.Fatalf("ConvertWithContext(dianao, 我在) missing 电脑, got %v", abbrevWords(ctx, 16))
	}

	if got := eng.Convert("el"); len(got) == 0 || got[0].Word != "恶劣" {
		t.Fatalf("jianpin el changed: %v", abbrevWords(got, 4))
	}
	if got := eng.Convert("bjdx"); len(got) == 0 || got[0].Word != "北京大学" {
		t.Fatalf("jianpin bjdx changed: %v", abbrevWords(got, 4))
	}
}

func TestKeyboardTypoCorrectionCanBeDisabled(t *testing.T) {
	eng := loadRealEngine(t)
	cfg := eng.Config()
	cfg.EnableFuzzy = false
	eng.SetConfig(cfg)
	defer func() {
		cfg.EnableFuzzy = true
		eng.SetConfig(cfg)
	}()

	cands := eng.Convert("shenzhendi")
	if candidateHas(cands, "深圳市") {
		t.Fatalf("fuzzy disabled should not correct shenzhendi to 深圳市, got %v", abbrevWords(cands, 8))
	}
	if candidateHas(eng.Convert("shenem"), "什么") {
		t.Fatalf("fuzzy disabled should not correct shenem to 什么")
	}
}

func candidateHas(cands []Candidate, word string) bool {
	for _, c := range cands {
		if c.Word == word {
			return true
		}
	}
	return false
}

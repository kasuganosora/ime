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
}

func candidateHas(cands []Candidate, word string) bool {
	for _, c := range cands {
		if c.Word == word {
			return true
		}
	}
	return false
}

package imecore

import "testing"

func TestTrigramBitmapsAndSwap23Identity(t *testing.T) {
	strictCnt := strictTrigramBits.count()
	if strictCnt < 3200 || strictCnt > 4000 {
		t.Fatalf("strictTrigramBits.count() = %d, want in [3200..4000]", strictCnt)
	}
	swapCnt := swap23TrigramBits.count()
	if swapCnt != strictCnt {
		t.Fatalf("swap23TrigramBits.count() = %d != strictTrigramBits.count() %d", swapCnt, strictCnt)
	}

	// Verify exact mathematical law across all 26^3 trigrams:
	// IsSwap23ValidTrigram(c1, c2, c3) == IsValidPinyinTrigram(c1, c3, c2).
	for c1 := byte('a'); c1 <= 'z'; c1++ {
		for c2 := byte('a'); c2 <= 'z'; c2++ {
			for c3 := byte('a'); c3 <= 'z'; c3++ {
				got := IsSwap23ValidTrigram(c1, c2, c3)
				want := IsValidPinyinTrigram(c1, c3, c2)
				if got != want {
					t.Fatalf("swap23(%c%c%c) = %v, want %v", c1, c2, c3, got, want)
				}
			}
		}
	}

	for _, valid := range []string{"ang", "ing", "ong", "ian", "uan", "xve", "qva", "jvn", "zho"} {
		if !IsValidPinyinTrigram(valid[0], valid[1], valid[2]) {
			t.Errorf("expected %q to be valid strict trigram", valid)
		}
	}
	for _, invalid := range []string{"fna", "isn", "hso", "jao", "qzx", "dhi", "snh"} {
		if IsValidPinyinTrigram(invalid[0], invalid[1], invalid[2]) {
			t.Errorf("expected %q to be invalid strict trigram", invalid)
		}
	}
	for _, swappable := range []string{"fna", "hoa", "yuo", "agn", "ign", "ogn"} {
		if !IsSwap23ValidTrigram(swappable[0], swappable[1], swappable[2]) {
			t.Errorf("expected %q to satisfy IsSwap23ValidTrigram", swappable)
		}
	}
}

func TestTrigramPreFilterModeGatingAndDisjointSpans(t *testing.T) {
	if allKeyTrigramsValid("zhognguo", false, false) {
		t.Fatal("zhognguo should be invalid when phonetic correction is off")
	}
	if !allKeyTrigramsValid("zhognguo", false, true) {
		t.Fatal("zhognguo should be valid when phonetic correction is on")
	}
	if !allKeyTrigramsValid("xvexi", false, false) {
		t.Fatal("orthographic xvexi should always pass trigram filter")
	}
	if allKeyTrigramsValid("shenzhendhi", true, true) {
		t.Fatal("shenzhendhi should fail trigram filter")
	}

	for _, multi := range []string{
		"nihsoxiexiw",
		"wozaishenzhendhichifna",
		"jintisntisnqibucuo",
		"woxiangchifnaheshuijao",
		"zhonwengonzuo",
		"donxihenhaoyon",
	} {
		spans := findInvalidTrigramSpans(multi, true, true)
		if len(spans) != 2 {
			t.Errorf("findInvalidTrigramSpans(%q) = %+v (len=%d), want 2 disjoint spans", multi, spans, len(spans))
		}
	}
	if spans := findInvalidTrigramSpans("jintiantianqibucuo", true, true); len(spans) != 0 {
		t.Errorf("valid sentence produced invalid spans: %+v", spans)
	}
}

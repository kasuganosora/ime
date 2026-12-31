package lexicon

import (
	"fmt"
	"testing"
)

func TestClassifyNAISTFeatureAndParseCategory(t *testing.T) {
	cases := []struct {
		feat string
		want POSCategory
	}{
		{"名詞,一般,*,*,*,*", POSNounCommon},
		{"名詞,固有名詞,一般,*,*,*", POSNounProper},
		{"名詞,固有名詞,人名,姓,*,*", POSNounPerson},
		{"名詞,固有名詞,地域,一般,*,*", POSNounPlace},
		{"名詞,固有名詞,組織,*,*,*", POSNounOrg},
		{"名詞,サ変接続,*,*,*,*", POSNounSahen},
		{"名詞,形容動詞語幹,*,*,*,*", POSAdjNa},
		{"名詞,接尾,一般,*,*,*", POSSuffix},
		{"動詞,自立,*,*,五段・カ行イ音便,基本形", POSVerb},
		{"形容詞,自立,*,*,形容詞・アウオ段,基本形", POSAdjI},
		{"副詞,一般,*,*,*,*", POSAdverb},
		{"助詞,格助詞,一般,*,*,*", POSParticle},
		{"助動詞,*,*,*,特殊・タ,基本形", POSAuxVerb},
		{"接頭詞,名詞接続,*,*,*,*", POSPrefix},
		{"記号,一般,*,*,*,*", POSSymbol},
		{"感動詞,*,*,*,*,*", POSInterjection},
		{"BOS/EOS,*,*,*,*,*", POSUnknown},
	}
	for _, tc := range cases {
		if got := ClassifyNAISTFeature(tc.feat); got != tc.want {
			t.Errorf("ClassifyNAISTFeature(%q) = %q, want %q", tc.feat, got, tc.want)
		}
		if tc.want != POSUnknown {
			if got := ParseCategoryName(tc.feat); got != tc.want {
				t.Errorf("ParseCategoryName(%q) = %q, want %q", tc.feat, got, tc.want)
			}
		}
	}
	for label, want := range map[string]POSCategory{
		"名詞":      POSNounCommon,
		"固有名詞":    POSNounProper,
		"人名":      POSNounPerson,
		"地名":      POSNounPlace,
		"記号":      POSSymbol,
		"symbol":  POSSymbol,
		"sahen":   POSNounSahen,
		"":        POSNounCommon,
		"unknown": POSNounCommon,
	} {
		if got := ParseCategoryName(label); got != want {
			t.Errorf("ParseCategoryName(%q) = %q, want %q", label, got, want)
		}
	}
}

func TestBuildTargetPOSIndex(t *testing.T) {
	// NAIST-style POS strings resolve exact feature indices.
	naistPOS := []string{
		"BOS/EOS,*,*,*,*,*",
		"名詞,一般,*,*,*,*",
		"名詞,固有名詞,人名,一般,*,*",
		"記号,一般,*,*,*,*",
	}
	idx := BuildTargetPOSIndex("naist-jdic.pos.v1", naistPOS, 4, 4)
	if got := idx.Resolve(POSNounCommon); got != (POSClassPair{1, 1}) {
		t.Fatalf("NAIST common = %+v, want {1 1}", got)
	}
	if got := idx.Resolve(POSNounPerson); got != (POSClassPair{2, 2}) {
		t.Fatalf("NAIST person = %+v, want {2 2}", got)
	}
	if got := idx.Resolve(POSSymbol); got != (POSClassPair{3, 3}) {
		t.Fatalf("NAIST symbol = %+v, want {3 3}", got)
	}
	// Missing subtype falls back cleanly to common noun.
	if got := idx.Resolve(POSNounOrg); got != (POSClassPair{1, 1}) {
		t.Fatalf("NAIST org fallback = %+v, want {1 1}", got)
	}

	// azooKey full-size matrix resolves canonical CIDs.
	azooPOS := make([]string, 1317)
	for i := range azooPOS {
		azooPOS[i] = fmt.Sprintf("azooKey.CID.%d", i)
	}
	aIdx := BuildTargetPOSIndex("azookey.cid.v1", azooPOS, 1316, 1317)
	if got := aIdx.Resolve(POSNounCommon); got != (POSClassPair{1313, 1313}) {
		t.Fatalf("azooKey common = %+v, want {1313 1313}", got)
	}
	if got := aIdx.Resolve(POSSymbol); got != (POSClassPair{7, 7}) {
		t.Fatalf("azooKey symbol = %+v, want {7 7}", got)
	}
	// Tiny synthetic azooKey matrix clamps safely to (0, 0).
	tinyIdx := BuildTargetPOSIndex("azookey.cid.v1", []string{"azooKey.CID.0"}, 1, 1317)
	if got := tinyIdx.Resolve(POSNounCommon); got != (POSClassPair{0, 0}) {
		t.Fatalf("tiny azooKey fallback = %+v, want {0 0}", got)
	}
}

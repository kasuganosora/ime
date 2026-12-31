package ja

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func buildAdversarialLattice() (MemoryLexicon, *Matrix) {
	lex := make(MemoryLexicon)
	// Dense homophone dictionary across 1-, 2-, 3-, and 4-rune readings.
	syllables := []string{"あ", "か", "し", "ょ", "う", "こ", "ん"}
	for _, s := range syllables {
		for k := 0; k < 20; k++ {
			lex[s] = append(lex[s], Entry{
				Surface: fmt.Sprintf("%s%02d", s, k),
				Cost:    int64(100 + k*17),
				Lid:     k % 8,
				Rid:     (k + 3) % 8,
			})
		}
	}
	pairs := []string{"ああ", "かか", "しょ", "ょう", "うし", "こん", "あか", "かあ"}
	for _, p := range pairs {
		for k := 0; k < 25; k++ {
			lex[p] = append(lex[p], Entry{
				Surface: fmt.Sprintf("P%s%02d", p, k),
				Cost:    int64(50 + k*13),
				Lid:     k % 8,
				Rid:     (k + 1) % 8,
			})
		}
	}
	quads := []string{"ああああ", "かかかか", "しょうし", "ょうしょ"}
	for _, q := range quads {
		for k := 0; k < 15; k++ {
			lex[q] = append(lex[q], Entry{
				Surface: fmt.Sprintf("Q%s%02d", q, k),
				Cost:    int64(20 + k*11),
				Lid:     k % 8,
				Rid:     (k + 2) % 8,
			})
		}
	}
	m, _ := NewMatrix(9, 9)
	for r := 0; r < 9; r++ {
		for c := 0; c < 9; c++ {
			_ = m.Set(r, c, int64(((r*7+c*13)%19)-5), true)
		}
	}
	return lex, m
}

func TestConvertAdversarial128RunesLatency(t *testing.T) {
	lex, m := buildAdversarialLattice()
	c := fixtureConverter(t, lex, m, ConverterParams{
		BaseEdgePenalty:  10,
		UnlistedFixed:    5000,
		UnlistedPerRune:  500,
		ConnScale:        1,
		ConnUnlistedCost: 1000,
		MaxSegmentRunes:  24,
		MaxFallbackRunes: 32,
		MaxCandidates:    32,
		BOSRid:           8,
		UseEOS:           true,
		EOSLid:           8,
	})

	cases := []struct {
		name  string
		input string
	}{
		{"a_x128", strings.Repeat("あ", 128)},
		{"ka_x64", strings.Repeat("かか", 64)},
		{"shou_x32", strings.Repeat("しょう", 32)},
		{"all_zero_tie_x128", strings.Repeat("あ", 128)},
	}

	// Also build an all-zero-cost 2^128 tie-explosion stress converter.
	zeroLex := MemoryLexicon{
		"あ": {
			{Surface: "A", Cost: 0, Lid: 0, Rid: 0},
			{Surface: "B", Cost: 0, Lid: 0, Rid: 0},
		},
		"ああ": {
			{Surface: "AA", Cost: 0, Lid: 0, Rid: 0},
			{Surface: "BB", Cost: 0, Lid: 0, Rid: 0},
		},
	}
	zeroConv := fixtureConverter(t, zeroLex, nil, ConverterParams{
		UnlistedFixed:    100,
		MaxSegmentRunes:  24,
		MaxFallbackRunes: 32,
		MaxCandidates:    32,
	})

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conv := c
			if tc.name == "all_zero_tie_x128" {
				conv = zeroConv
			}
			start := time.Now()
			got := conv.Convert(tc.input)
			elapsed := time.Since(start)
			if len(got) != 32 {
				t.Fatalf("len(got) = %d, want 32", len(got))
			}
			if elapsed > adversarialLatencyBudget {
				t.Fatalf("%s took %v (> %v budget)", tc.name, elapsed, adversarialLatencyBudget)
			}
			seen := make(map[string]bool, len(got))
			for i, cand := range got {
				requireCandidate(t, cand)
				if seen[cand.Surface] {
					t.Fatalf("duplicate surface %q at %d", cand.Surface, i)
				}
				seen[cand.Surface] = true
				if i > 0 && got[i-1].Cost > cand.Cost {
					t.Fatalf("candidates not sorted at %d: %d > %d", i, got[i-1].Cost, cand.Cost)
				}
			}
		})
	}
}

func TestCompositeLexiconSpellingPenaltyAndUnlistedProxy(t *testing.T) {
	overlay := MemoryLexicon{
		"にほん": {{Surface: "ニッポン", Cost: 1, Lid: 0, Rid: 0, POS: "名詞-固有名詞", POSRight: "名詞-固有名詞"}},
	}
	base := MemoryLexicon{
		"にほん": {
			{Surface: "日本", Cost: 5, Lid: 0, Rid: 0, POS: "名詞", POSRight: "名詞"},
			{Surface: "二本", Cost: 2, Lid: 0, Rid: 0, SpellingCorrection: true, POS: "名詞", POSRight: "名詞"},
		},
		"ご": {{Surface: "語", Cost: 1, Lid: 1, Rid: 1, POS: "接尾", POSRight: "接尾"}},
	}
	comp := NewCompositeLexicon(overlay, base)

	// SpellingCorrectionPenalty demotes 二本 below 日本.
	c := fixtureConverter(t, comp, nil, ConverterParams{
		SpellingCorrectionPenalty: 20,
		UnlistedFixed:             1000,
		MaxCandidates:             8,
	})
	got := c.Convert("にほん")
	if len(got) < 3 {
		t.Fatalf("got = %+v", got)
	}
	if got[0].Surface != "ニッポン" || got[1].Surface != "日本" || got[2].Surface != "二本" {
		t.Fatalf("unexpected order: %v", candidateSurfaces(got))
	}
	if got[2].Cost != 22 {
		t.Fatalf("spelling-correction candidate cost = %d, want 22", got[2].Cost)
	}
	requireCandidate(t, got[2])

	// UnlistedProxyClass lets unknown katakana connect via matrix class 0 instead
	// of paying flat ConnUnlistedCost=5000.
	m := fixtureMatrix(t, 2, 2)
	_ = m.Set(0, 1, 3, true) // proxy noun -> 接尾 cheap (3)
	_ = m.Set(0, 0, 2, true) // BOS -> proxy noun (2)
	cProxy := fixtureConverter(t, comp, m, ConverterParams{
		ConnScale:             1,
		ConnUnlistedCost:      5000,
		UnlistedFixed:         10,
		UnlistedPerRune:       5,
		UseUnlistedProxyClass: true,
		UnlistedProxyClass:    0,
		BOSRid:                0,
		MaxCandidates:         8,
	})
	gotProxy := cProxy.Convert("ほげご")
	if len(gotProxy) == 0 || gotProxy[0].Surface != "ホゲ語" {
		t.Fatalf("proxy top = %+v, want ホゲ語", gotProxy)
	}
	// Cost: BOS->0 (2) + unlisted(10 + 2*5) + 0->1 (3) + 語(1) = 26 (vs ホゲゴ = 27, flat UNK = 10021!).
	if gotProxy[0].Cost != 26 {
		t.Fatalf("proxy cost = %d, want 26", gotProxy[0].Cost)
	}
	if !gotProxy[0].Segments[0].Unlisted || gotProxy[0].Segments[0].Lid != 0 || gotProxy[0].Segments[0].Rid != 0 {
		t.Fatalf("proxy segment metadata = %+v", gotProxy[0].Segments[0])
	}
	requireCandidate(t, gotProxy[0])
}

func BenchmarkConvertAdversarial64(b *testing.B) {
	lex, m := buildAdversarialLattice()
	c, err := NewConverter(lex, m, ConverterParams{
		BaseEdgePenalty:  10,
		UnlistedFixed:    5000,
		UnlistedPerRune:  500,
		ConnScale:        1,
		ConnUnlistedCost: 1000,
		MaxSegmentRunes:  24,
		MaxFallbackRunes: 32,
		MaxCandidates:    32,
		BOSRid:           8,
		UseEOS:           true,
		EOSLid:           8,
	})
	if err != nil {
		b.Fatal(err)
	}
	input := strings.Repeat("しょう", 16) // 48 runes dense homophone lattice
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got := c.Convert(input)
		if len(got) != 32 {
			b.Fatalf("len=%d", len(got))
		}
	}
}

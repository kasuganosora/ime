package ja

import (
	"reflect"
	"testing"
)

func TestComposeTable(t *testing.T) {
	cases := []struct {
		raw, preedit, pending, final, lookup string
		canConvert                           bool
	}{
		{"", "", "", "", "", false},
		{"nihongo", "にほんご", "", "にほんご", "にほんご", true},
		{"hon", "ほn", "n", "ほん", "ほん", true},
		{"hony", "ほny", "ny", "ほny", "", false},
		{"hona", "ほな", "", "ほな", "ほな", true},
		{"hon'ya", "ほんや", "", "ほんや", "ほんや", true},
		{"kon'ya", "こんや", "", "こんや", "こんや", true},
		{"nn", "ん", "", "ん", "ん", true},
		{"n'", "ん", "", "ん", "ん", true},
		{"nna", "んな", "", "んな", "んな", true},
		{"nnya", "んにゃ", "", "んにゃ", "んにゃ", true},
		{"tt", "っt", "t", "っt", "", false},
		{"tta", "った", "", "った", "った", true},
		{"kka", "っか", "", "っか", "っか", true},
		{"k", "k", "k", "k", "", false},
		{"ky", "ky", "ky", "ky", "", false},
		{"sh", "sh", "sh", "sh", "", false},
		{"-", "ー", "", "ー", "ー", true},
		{"ka-", "かー", "", "かー", "かー", true},
		{"pa-thi-", "ぱーてぃー", "", "ぱーてぃー", "ぱーてぃー", true},
		{"dhi", "でぃ", "", "でぃ", "でぃ", true},
		{"va", "ゔぁ", "", "ゔぁ", "ゔぁ", true},
		{"vu", "ゔ", "", "ゔ", "ゔ", true},
		{"axtu", "あっ", "", "あっ", "あっ", true},
		{"kawa", "かわ", "", "かわ", "かわ", true},
		{"konnichiwa", "こんにちわ", "", "こんにちわ", "こんにちわ", true},
		{"HON", "ほN", "N", "ほん", "ほん", true},
		{"kz", "kz", "z", "kz", "", false},
		// Hepburn tch + extended standard romaji sequences.
		{"matc", "まtc", "tc", "まtc", "", false},
		{"matcha", "まっちゃ", "", "まっちゃ", "まっちゃ", true},
		{"kitchin", "きっちn", "n", "きっちん", "きっちん", true},
		{"xka", "ヵ", "", "ヵ", "ヵ", true},
		{"lke", "ヶ", "", "ヶ", "ヶ", true},
		{"fya", "ふゃ", "", "ふゃ", "ふゃ", true},
		{"fyo", "ふょ", "", "ふょ", "ふょ", true},
		{"wha", "うぁ", "", "うぁ", "うぁ", true},
		{"whi", "うぃ", "", "うぃ", "うぃ", true},
		{"whe", "うぇ", "", "うぇ", "うぇ", true},
		{"sye", "しぇ", "", "しぇ", "しぇ", true},
		{"zye", "じぇ", "", "じぇ", "じぇ", true},
		{"tye", "ちぇ", "", "ちぇ", "ちぇ", true},
		{"twa", "とぁ", "", "とぁ", "とぁ", true},
		{"dwo", "どぉ", "", "どぉ", "どぉ", true},
		{"xn", "ん", "", "ん", "ん", true},
	}
	for _, tc := range cases {
		got := Compose(tc.raw, len(tc.raw))
		if got.Preedit != tc.preedit || got.PendingRomaji != tc.pending || got.FinalText != tc.final || got.LookupReading != tc.lookup || got.CanConvert != tc.canConvert {
			t.Errorf("Compose(%q) = preedit %q pending %q final %q lookup %q can=%v; want %q %q %q %q %v",
				tc.raw, got.Preedit, got.PendingRomaji, got.FinalText, got.LookupReading, got.CanConvert,
				tc.preedit, tc.pending, tc.final, tc.lookup, tc.canConvert)
		}
	}
}

func TestComposeCursorMapping(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want []int
	}{
		{"kya", []int{0, 0, 0, 6}},
		{"ka", []int{0, 0, 3}},
		{"hon", []int{0, 0, 3, 4}},
		{"にほn", nil}, // non-ASCII raw is not a valid internal romaji buffer; checked below on ASCII form.
	} {
		if tc.want == nil {
			continue
		}
		var got []int
		for caret := 0; caret <= len(tc.raw); caret++ {
			got = append(got, Compose(tc.raw, caret).PreeditCursorBytes)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("cursor mapping %q = %v, want %v", tc.raw, got, tc.want)
		}
	}
	res := Compose("hon", len("hon"))
	if res.Preedit != "ほn" || len(res.Preedit) != 4 || res.PreeditCursorBytes != 4 {
		t.Fatalf("hon preedit/cursor = %q/%d, want ほn/4", res.Preedit, res.PreeditCursorBytes)
	}
}

func TestToHiraganaAndKatakana(t *testing.T) {
	if got := ToHiragana("nihongo"); got != "にほんご" {
		t.Fatalf("ToHiragana(nihongo)=%q", got)
	}
	if got := ToKatakana("pa-thi-"); got != "パーティー" {
		t.Fatalf("ToKatakana(pa-thi-)=%q", got)
	}
	if got := ToHiragana("kawa"); got != "かわ" {
		t.Fatalf("ToHiragana(kawa)=%q", got)
	}
	// HiraganaToKatakana must not re-compose embedded ASCII letters/hyphens.
	if got := HiraganaToKatakana("にほんご-a"); got != "ニホンゴ-a" {
		t.Fatalf("HiraganaToKatakana(にほんご-a)=%q, want ニホンゴ-a", got)
	}
	if got := ToHalfWidthKatakana("がっこうぱーてぃー"); got != "ｶﾞｯｺｳﾊﾟｰﾃｨｰ" {
		t.Fatalf("ToHalfWidthKatakana=%q, want ｶﾞｯｺｳﾊﾟｰﾃｨｰ", got)
	}
	// CursorBytesForCaret must match Compose(raw, caret).PreeditCursorBytes everywhere.
	for _, raw := range []string{"", "kya", "hon", "matcha", "kz"} {
		base := Compose(raw, len(raw))
		for caret := 0; caret <= len(raw); caret++ {
			want := Compose(raw, caret).PreeditCursorBytes
			if got := base.CursorBytesForCaret(caret); got != want {
				t.Fatalf("CursorBytesForCaret(%q, %d) = %d, want %d", raw, caret, got, want)
			}
		}
	}
}

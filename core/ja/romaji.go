// Package ja contains the language-specific pieces of Sora's Japanese input
// backend. This file implements a stateless romaji composition pass shared by
// live preedit rendering and whole-string kana conversion.
package ja

import (
	"strings"
	"unicode/utf8"

	"github.com/kasuganosora/ime/internal/kana"
)

// SpanKind describes how a piece of the raw romaji buffer is displayed.
type SpanKind uint8

const (
	SpanKana SpanKind = iota
	SpanPending
	SpanLiteral
)

// Span maps a half-open raw-byte range to a half-open preedit-byte range.
type Span struct {
	RawStart, RawEnd         int
	PreeditStart, PreeditEnd int
	Kind                     SpanKind
}

// ComposeResult is the complete visible state derived from one raw romaji
// buffer. Raw is always ASCII; caret is a byte offset in Raw.
type ComposeResult struct {
	Preedit            string
	PendingRomaji      string
	FinalText          string
	LookupReading      string
	CanConvert         bool
	Spans              []Span
	PreeditCursorBytes int
}

var romajiKana = map[string]string{
	// Basic gojuon.
	"a": "あ", "i": "い", "u": "う", "e": "え", "o": "お",
	"ka": "か", "ki": "き", "ku": "く", "ke": "け", "ko": "こ",
	"sa": "さ", "si": "し", "shi": "し", "su": "す", "se": "せ", "so": "そ",
	"ta": "た", "ti": "ち", "chi": "ち", "tu": "つ", "tsu": "つ", "te": "て", "to": "と",
	"na": "な", "ni": "に", "nu": "ぬ", "ne": "ね", "no": "の",
	"ha": "は", "hi": "ひ", "hu": "ふ", "fu": "ふ", "he": "へ", "ho": "ほ",
	"ma": "ま", "mi": "み", "mu": "む", "me": "め", "mo": "も",
	"ya": "や", "yu": "ゆ", "yo": "よ",
	"ra": "ら", "ri": "り", "ru": "る", "re": "れ", "ro": "ろ",
	"wa": "わ", "wi": "うぃ", "wu": "う", "we": "うぇ", "wo": "を",
	"ga": "が", "gi": "ぎ", "gu": "ぐ", "ge": "げ", "go": "ご",
	"za": "ざ", "zi": "じ", "ji": "じ", "zu": "ず", "ze": "ぜ", "zo": "ぞ",
	"da": "だ", "di": "ぢ", "du": "づ", "de": "で", "do": "ど",
	"ba": "ば", "bi": "び", "bu": "ぶ", "be": "べ", "bo": "ぼ",
	"pa": "ぱ", "pi": "ぴ", "pu": "ぷ", "pe": "ぺ", "po": "ぽ",

	// Palatalized syllables and common Hepburn/Kunrei aliases.
	"kya": "きゃ", "kyu": "きゅ", "kyo": "きょ",
	"gya": "ぎゃ", "gyu": "ぎゅ", "gyo": "ぎょ",
	"sha": "しゃ", "sya": "しゃ", "shya": "しゃ",
	"shu": "しゅ", "syu": "しゅ", "shyu": "しゅ",
	"sho": "しょ", "syo": "しょ", "shyo": "しょ",
	"cha": "ちゃ", "tya": "ちゃ", "cya": "ちゃ", "chya": "ちゃ",
	"chu": "ちゅ", "tyu": "ちゅ", "cyu": "ちゅ", "chyu": "ちゅ",
	"cho": "ちょ", "tyo": "ちょ", "cyo": "ちょ", "chyo": "ちょ",
	"nya": "にゃ", "nyu": "にゅ", "nyo": "にょ",
	"hya": "ひゃ", "hyu": "ひゅ", "hyo": "ひょ",
	"bya": "びゃ", "byu": "びゅ", "byo": "びょ",
	"pya": "ぴゃ", "pyu": "ぴゅ", "pyo": "ぴょ",
	"mya": "みゃ", "myu": "みゅ", "myo": "みょ",
	"rya": "りゃ", "ryu": "りゅ", "ryo": "りょ",
	"jya": "じゃ", "zya": "じゃ", "ja": "じゃ",
	"jyu": "じゅ", "zyu": "じゅ", "ju": "じゅ",
	"jyo": "じょ", "zyo": "じょ", "jo": "じょ",
	"she": "しぇ", "sye": "しぇ",
	"je": "じぇ", "jye": "じぇ", "zye": "じぇ",
	"che": "ちぇ", "tye": "ちぇ", "cye": "ちぇ",

	// Extended kana used by modern loanwords and small-kana input.
	"fa": "ふぁ", "fi": "ふぃ", "fe": "ふぇ", "fo": "ふぉ",
	"fya": "ふゃ", "fyu": "ふゅ", "fyo": "ふょ",
	"va": "ゔぁ", "vi": "ゔぃ", "vu": "ゔ", "ve": "ゔぇ", "vo": "ゔぉ",
	"vya": "ゔゃ", "vyu": "ゔゅ", "vyo": "ゔょ",
	"tha": "てゃ", "thi": "てぃ", "thu": "てゅ", "the": "てぇ", "tho": "てょ",
	"dha": "でゃ", "dhi": "でぃ", "dhu": "でゅ", "dhe": "でぇ", "dho": "でょ",
	"twa": "とぁ", "twi": "とぃ", "twu": "とぅ", "twe": "とぇ", "two": "とぉ",
	"dwa": "どぁ", "dwi": "どぃ", "dwu": "どぅ", "dwe": "どぇ", "dwo": "どぉ",
	"wha": "うぁ", "whi": "うぃ", "whu": "う", "whe": "うぇ", "who": "うぉ",
	"ye":  "いぇ",
	"tsa": "つぁ", "tsi": "つぃ", "tse": "つぇ", "tso": "つぉ",
	"kwa": "くぁ", "kwi": "くぃ", "kwu": "くぅ", "kwe": "くぇ", "kwo": "くぉ",
	"gwa": "ぐぁ", "gwi": "ぐぃ", "gwu": "ぐぅ", "gwe": "ぐぇ", "gwo": "ぐぉ",
	"qa": "くぁ", "qi": "くぃ", "qu": "く", "qe": "くぇ", "qo": "くぉ",
	"ca": "か", "ci": "し", "cu": "く", "ce": "せ", "co": "こ",

	"xa": "ぁ", "xi": "ぃ", "xu": "ぅ", "xe": "ぇ", "xo": "ぉ",
	"la": "ぁ", "li": "ぃ", "lu": "ぅ", "le": "ぇ", "lo": "ぉ",
	"xya": "ゃ", "xyu": "ゅ", "xyo": "ょ",
	"lya": "ゃ", "lyu": "ゅ", "lyo": "ょ",
	"xwa": "ゎ", "lwa": "ゎ",
	"xka": "ヵ", "lka": "ヵ",
	"xke": "ヶ", "lke": "ヶ",
	"xtu": "っ", "xtsu": "っ", "ltu": "っ", "ltsu": "っ",
	"xn": "ん",
	"-":  "ー",
}

var (
	romajiMaxKeyLen int
	romajiPrefixes  map[string]bool
	romajiStarts    map[byte]bool
)

func init() {
	romajiPrefixes = make(map[string]bool)
	romajiStarts = make(map[byte]bool)
	for key := range romajiKana {
		if len(key) > romajiMaxKeyLen {
			romajiMaxKeyLen = len(key)
		}
		romajiStarts[key[0]] = true
		for i := 1; i <= len(key); i++ {
			romajiPrefixes[key[:i]] = true
		}
	}
	// Allow Hepburn "tc" as a live pending prefix for "tch" (matcha -> まっちゃ).
	romajiPrefixes["tc"] = true
}

func isVowelByte(b byte) bool {
	return b == 'a' || b == 'i' || b == 'u' || b == 'e' || b == 'o'
}

func isSokuonConsonant(b byte) bool {
	return b != 'a' && b != 'i' && b != 'u' && b != 'e' && b != 'o' && b != 'n' && romajiStarts[b]
}

func asciiLower(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

// Compose derives kana, pending romaji, final text and cursor mapping from raw.
// It never commits or mutates any input. Invalid bytes are shown literally and
// make the result non-convertible rather than being silently discarded.
func Compose(raw string, caret int) ComposeResult {
	if caret < 0 {
		caret = 0
	}
	if caret > len(raw) {
		caret = len(raw)
	}
	var out strings.Builder
	out.Grow(len(raw) * 2)
	spans := make([]Span, 0, len(raw)/2+2)
	var stackMapping [129]int
	var mapping []int
	if len(raw)+1 <= len(stackMapping) {
		mapping = stackMapping[:len(raw)+1]
	} else {
		mapping = make([]int, len(raw)+1)
	}
	var pending string
	literal := false

	emit := func(rawStart, rawEnd int, text string, kind SpanKind) {
		outStart := out.Len()
		out.WriteString(text)
		outEnd := out.Len()
		spans = append(spans, Span{RawStart: rawStart, RawEnd: rawEnd, PreeditStart: outStart, PreeditEnd: outEnd, Kind: kind})
		mapping[rawStart] = outStart
		for k := rawStart + 1; k < rawEnd; k++ {
			if kind == SpanKana {
				mapping[k] = outStart
			} else {
				mapping[k] = outStart + (k - rawStart)
			}
		}
		mapping[rawEnd] = outEnd
	}

	var stackLower [128]byte
	var lower []byte
	if len(raw) <= len(stackLower) {
		lower = stackLower[:len(raw)]
	} else {
		lower = make([]byte, len(raw))
	}
	for k := 0; k < len(raw); k++ {
		lower[k] = asciiLower(raw[k])
	}

	i := 0
	for i < len(raw) {
		ch := lower[i]
		rest := lower[i:]

		if ch == 'n' {
			if i+1 < len(raw) && raw[i+1] == '\'' {
				emit(i, i+2, "ん", SpanKana)
				i += 2
				continue
			}
			if len(rest) >= 2 && rest[0] == 'n' && rest[1] == 'n' {
				// nna/nnya: the second n starts the following syllable.
				// At the end or before a non-vowel/non-y consonant, nn is
				// an explicit two-key ん.
				if i+2 < len(raw) && (isVowelByte(rest[2]) || rest[2] == 'y') {
					emit(i, i+1, "ん", SpanKana)
					i++
				} else {
					emit(i, i+2, "ん", SpanKana)
					i += 2
				}
				continue
			}
			if i+1 < len(raw) && !isVowelByte(rest[1]) && rest[1] != 'y' {
				emit(i, i+1, "ん", SpanKana)
				i++
				continue
			}
		}

		// Hepburn "tch" -> sokuon "っ" followed by "ch..." (e.g. matcha -> まっちゃ).
		if len(rest) >= 3 && rest[0] == 't' && rest[1] == 'c' && rest[2] == 'h' {
			emit(i, i+1, "っ", SpanKana)
			i++
			continue
		}

		matched := false
		for n := romajiMaxKeyLen; n >= 1; n-- {
			if n > len(rest) {
				continue
			}
			if k, ok := romajiKana[string(rest[:n])]; ok {
				emit(i, i+n, k, SpanKana)
				i += n
				matched = true
				break
			}
		}
		if matched {
			continue
		}

		// A doubled (non-n) consonant folds the first occurrence to っ.
		if i+1 < len(raw) && ch == asciiLower(raw[i+1]) && isSokuonConsonant(ch) {
			emit(i, i+1, "っ", SpanKana)
			i++
			continue
		}

		if len(rest) <= romajiMaxKeyLen && romajiPrefixes[string(rest)] {
			pending = raw[i:]
			emit(i, len(raw), raw[i:], SpanPending)
			i = len(raw)
			break
		}

		// Invalid/incomplete outside a known pending prefix: keep it visible,
		// one byte at a time, and never claim the buffer is convertible.
		literal = true
		_, size := utf8.DecodeRuneInString(raw[i:])
		if size <= 0 {
			size = 1
		}
		emit(i, i+size, raw[i:i+size], SpanLiteral)
		i += size
	}

	preedit := out.String()
	if len(spans) == 0 {
		mapping[0] = 0
	}
	final := preedit
	canConvert := len(raw) > 0 && !literal && pending == ""
	if !literal && strings.EqualFold(pending, "n") {
		final = strings.TrimSuffix(preedit, pending) + "ん"
		canConvert = true
	}
	lookup := ""
	if canConvert {
		lookup = final
	}
	return ComposeResult{
		Preedit:            preedit,
		PendingRomaji:      pending,
		FinalText:          final,
		LookupReading:      lookup,
		CanConvert:         canConvert,
		Spans:              spans,
		PreeditCursorBytes: mapping[caret],
	}
}

// CursorBytesForCaret computes the preedit UTF-8 byte cursor for a raw byte
// caret position using an existing ComposeResult's spans in O(len(spans)) with
// zero allocations.
func (r ComposeResult) CursorBytesForCaret(caret int) int {
	if caret <= 0 || len(r.Spans) == 0 {
		return 0
	}
	for _, sp := range r.Spans {
		if caret <= sp.RawStart {
			return sp.PreeditStart
		}
		if caret < sp.RawEnd {
			if sp.Kind == SpanKana {
				return sp.PreeditStart
			}
			return sp.PreeditStart + (caret - sp.RawStart)
		}
		if caret == sp.RawEnd {
			return sp.PreeditEnd
		}
	}
	return len(r.Preedit)
}

// ToHiragana converts a complete romaji string to hiragana using the same
// table and pending rules as Compose. Incomplete trailing consonants remain
// literal, matching what the interactive buffer displays before commit.
func ToHiragana(s string) string {
	return Compose(s, len(s)).FinalText
}

// ToKatakana converts romaji to hiragana and then maps hiragana to katakana.
// For text that is already hiragana, prefer HiraganaToKatakana to avoid
// re-running romaji composition on embedded ASCII or hyphen characters.
func ToKatakana(s string) string {
	return kana.HiraganaToKatakana(ToHiragana(s))
}

// HiraganaToKatakana maps hiragana runes directly to full-width katakana
// without re-running romaji composition.
func HiraganaToKatakana(s string) string {
	return kana.HiraganaToKatakana(s)
}

// ToHalfWidthKatakana converts hiragana and full-width katakana (plus common
// Japanese punctuation and full-width ASCII) into JIS X 0201 half-width
// katakana (used by F8 conversion).
func ToHalfWidthKatakana(s string) string {
	return kana.ToHalfWidthKatakana(s)
}

func kanaToKatakana(s string) string {
	return kana.HiraganaToKatakana(s)
}

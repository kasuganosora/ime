// Package ja contains the language-specific pieces of Sora's Japanese input
// backend. This file implements a stateless romaji composition pass shared by
// live preedit rendering and whole-string kana conversion.
package ja

import (
	"strings"
	"unicode/utf8"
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
	"she": "しぇ", "je": "じぇ", "che": "ちぇ",

	// Extended kana used by modern loanwords and small-kana input.
	"fa": "ふぁ", "fi": "ふぃ", "fe": "ふぇ", "fo": "ふぉ", "fyu": "ふゅ",
	"va": "ゔぁ", "vi": "ゔぃ", "vu": "ゔ", "ve": "ゔぇ", "vo": "ゔぉ",
	"vya": "ゔゃ", "vyu": "ゔゅ", "vyo": "ゔょ",
	"tha": "てゃ", "thi": "てぃ", "thu": "てゅ", "the": "てぇ", "tho": "てょ",
	"dha": "でゃ", "dhi": "でぃ", "dhu": "でゅ", "dhe": "でぇ", "dho": "でょ",
	"twu": "とぅ", "dwu": "どぅ", "who": "うぉ", "ye": "いぇ",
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
	"xtu": "っ", "xtsu": "っ", "ltu": "っ", "ltsu": "っ",
	"-": "ー",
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
	var spans []Span
	mapping := make([]int, len(raw)+1)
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

	i := 0
	for i < len(raw) {
		ch := asciiLower(raw[i])
		restLower := make([]byte, len(raw)-i)
		for k := i; k < len(raw); k++ {
			restLower[k-i] = asciiLower(raw[k])
		}
		rest := string(restLower)

		if ch == 'n' {
			if i+1 < len(raw) && raw[i+1] == '\'' {
				emit(i, i+2, "ん", SpanKana)
				i += 2
				continue
			}
			if strings.HasPrefix(rest, "nn") {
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

		matched := false
		for n := romajiMaxKeyLen; n >= 1; n-- {
			if n > len(rest) {
				continue
			}
			key := rest[:n]
			// Do not let a shorter exact entry consume the start of a longer
			// possible syllable when more raw characters are still pending
			// only because the user has not typed the final vowel yet.
			if kana, ok := romajiKana[key]; ok {
				// The n cases were handled above. A regular match is final.
				emit(i, i+n, kana, SpanKana)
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

		if romajiPrefixes[rest] {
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

// ToHiragana converts a complete romaji string to hiragana using the same
// table and pending rules as Compose. Incomplete trailing consonants remain
// literal, matching what the interactive buffer displays before commit.
func ToHiragana(s string) string {
	return Compose(s, len(s)).FinalText
}

// ToKatakana returns the katakana form of ToHiragana(s).
func ToKatakana(s string) string {
	return kanaToKatakana(ToHiragana(s))
}

func kanaToKatakana(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 0x3041 && r <= 0x3096 {
			r += 0x60
		}
		b.WriteRune(r)
	}
	return b.String()
}

package kana

import "strings"

// HiraganaToKatakana maps hiragana (U+3041..U+3096, plus iteration marks
// U+309D..U+309E) to full-width katakana without running romaji composition.
func HiraganaToKatakana(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= 0x3041 && r <= 0x3096:
			r += 0x60
		case r == 0x309D || r == 0x309E:
			r += 0x60
		}
		b.WriteRune(r)
	}
	return b.String()
}

// KatakanaToHiragana maps full-width katakana (U+30A1..U+30F6, plus iteration
// marks U+30FD..U+30FE) to hiragana.
func KatakanaToHiragana(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= 0x30A1 && r <= 0x30F6:
			r -= 0x60
		case r == 0x30FD || r == 0x30FE:
			r -= 0x60
		}
		b.WriteRune(r)
	}
	return b.String()
}

var fullToHalfKatakana = map[rune]string{
	'ァ': "ｧ", 'ア': "ｱ", 'ィ': "ｨ", 'イ': "ｲ", 'ゥ': "ｩ", 'ウ': "ｳ", 'ェ': "ｪ", 'エ': "ｴ", 'ォ': "ｫ", 'オ': "ｵ",
	'カ': "ｶ", 'ガ': "ｶﾞ", 'キ': "ｷ", 'ギ': "ｷﾞ", 'ク': "ｸ", 'グ': "ｸﾞ", 'ケ': "ｹ", 'ゲ': "ｹﾞ", 'コ': "ｺ", 'ゴ': "ｺﾞ",
	'サ': "ｻ", 'ザ': "ｻﾞ", 'シ': "ｼ", 'ジ': "ｼﾞ", 'ス': "ｽ", 'ズ': "ｽﾞ", 'セ': "ｾ", 'ゼ': "ｾﾞ", 'ソ': "ｿ", 'ゾ': "ｿﾞ",
	'タ': "ﾀ", 'ダ': "ﾀﾞ", 'チ': "ﾁ", 'ヂ': "ﾁﾞ", 'ッ': "ｯ", 'ツ': "ﾂ", 'ヅ': "ﾂﾞ", 'テ': "ﾃ", 'デ': "ﾃﾞ", 'ト': "ﾄ", 'ド': "ﾄﾞ",
	'ナ': "ﾅ", 'ニ': "ﾆ", 'ヌ': "ﾇ", 'ネ': "ﾈ", 'ノ': "ﾉ",
	'ハ': "ﾊ", 'バ': "ﾊﾞ", 'パ': "ﾊﾟ", 'ヒ': "ﾋ", 'ビ': "ﾋﾞ", 'ピ': "ﾋﾟ", 'フ': "ﾌ", 'ブ': "ﾌﾞ", 'プ': "ﾌﾟ",
	'ヘ': "ﾍ", 'ベ': "ﾍﾞ", 'ペ': "ﾍﾟ", 'ホ': "ﾎ", 'ボ': "ﾎﾞ", 'ポ': "ﾎﾟ",
	'マ': "ﾏ", 'ミ': "ﾐ", 'ム': "ﾑ", 'メ': "ﾒ", 'モ': "ﾓ",
	'ャ': "ｬ", 'ヤ': "ﾔ", 'ュ': "ｭ", 'ユ': "ﾕ", 'ョ': "ｮ", 'ヨ': "ﾖ",
	'ラ': "ﾗ", 'リ': "ﾘ", 'ル': "ﾙ", 'レ': "ﾚ", 'ロ': "ﾛ",
	'ヮ': "ﾜ", 'ワ': "ﾜ", 'ヰ': "ｲ", 'ヱ': "ｴ", 'ヲ': "ｦ", 'ン': "ﾝ",
	'ヴ': "ｳﾞ", 'ヵ': "ｶ", 'ヶ': "ｹ",
	'ー': "ｰ", '・': "･", '「': "｢", '」': "｣", '、': "､", '。': "｡",
	'゛': "ﾞ", '゜': "ﾟ", '　': " ",
}

// ToHalfWidthKatakana converts hiragana or full-width katakana into standard
// JIS half-width katakana (used for F8 conversion).
func ToHalfWidthKatakana(s string) string {
	kata := HiraganaToKatakana(s)
	var b strings.Builder
	b.Grow(len(kata))
	for _, r := range kata {
		if hw, ok := fullToHalfKatakana[r]; ok {
			b.WriteString(hw)
		} else if r >= 0xFF01 && r <= 0xFF5E {
			b.WriteRune(r - 0xFEE0)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

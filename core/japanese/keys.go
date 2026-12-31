package japanese

import "github.com/kasuganosora/ime/internal/xkb"

// XKB keysyms shared with core/keys.go via internal/xkb.
const (
	keyBackspace  = xkb.KeyBackspace
	keyTab        = xkb.KeyTab
	keyReturn     = xkb.KeyReturn
	keyEscape     = xkb.KeyEscape
	keyHome       = xkb.KeyHome
	keyLeft       = xkb.KeyLeft
	keyUp         = xkb.KeyUp
	keyRight      = xkb.KeyRight
	keyDown       = xkb.KeyDown
	keyPageUp     = xkb.KeyPageUp
	keyPageDown   = xkb.KeyPageDown
	keyEnd        = xkb.KeyEnd
	keyKPSpace    = xkb.KeyKPSpace
	keyKPTab      = xkb.KeyKPTab
	keyKPEnter    = xkb.KeyKPEnter
	keyKPHome     = xkb.KeyKPHome
	keyKPLeft     = xkb.KeyKPLeft
	keyKPUp       = xkb.KeyKPUp
	keyKPRight    = xkb.KeyKPRight
	keyKPDown     = xkb.KeyKPDown
	keyKPPageUp   = xkb.KeyKPPageUp
	keyKPPageDown = xkb.KeyKPPageDown
	keyKPEnd      = xkb.KeyKPEnd
	keyKPDelete   = xkb.KeyKPDelete
	keyKPMultiply = xkb.KeyKPMultiply
	keyKPAdd      = xkb.KeyKPAdd
	keyKPSeparate = xkb.KeyKPSeparator
	keyKPSubtract = xkb.KeyKPSubtract
	keyKPDecimal  = xkb.KeyKPDecimal
	keyKPDivide   = xkb.KeyKPDivide
	keyKP0        = xkb.KeyKP0
	keyKP9        = xkb.KeyKP9
	keyKPEqual    = xkb.KeyKPEqual
	keyBackTab    = xkb.KeyBackTab
	keyDelete     = xkb.KeyDelete
	keyF6         = xkb.KeyF6
	keyF7         = xkb.KeyF7
	keyF8         = xkb.KeyF8
	keyF9         = xkb.KeyF9
	keyF10        = xkb.KeyF10
)

// normalizeKey folds keypad navigation and digits into their main-key
// equivalents. Keypad operators (KP_Multiply..KP_Equal) are handled separately
// via xkb.KeypadOperatorASCII so numeric keypad input never gets rewritten to
// Japanese punctuation (e.g. KP_Decimal -> "。" or KP_Divide -> "・").
func normalizeKey(key uint32) uint32 {
	key = xkb.NormalizeKeypadNavigation(key)
	if d, ok := xkb.KeypadDigit(key); ok {
		return uint32(d)
	}
	return key
}

func isASCIILetter(key uint32) bool {
	return key >= 'a' && key <= 'z' || key >= 'A' && key <= 'Z'
}

func isASCIIDigit(key uint32) bool {
	return key >= '0' && key <= '9'
}

func isASCIIAlnum(key uint32) bool {
	return isASCIILetter(key) || isASCIIDigit(key)
}

func isRawKey(key uint32) bool {
	return isASCIILetter(key) || key == '\'' || key == '-'
}

// isJapanesePunctuationKey reports keys that map to Japanese punctuation. The
// output mapping itself is applied by punctuationFor.
func isJapanesePunctuationKey(key uint32) bool {
	switch key {
	case '.', ',', '[', ']', '/', '?', '!', '~':
		return true
	}
	return false
}

var japanesePunctuation = map[uint32]string{
	'.': "。",
	',': "、",
	'[': "「",
	']': "」",
	'/': "・",
	'?': "？",
	'!': "！",
	'~': "〜",
}

func punctuationFor(key uint32, asciiPunctuation bool) string {
	if asciiPunctuation {
		return string(rune(key))
	}
	if s, ok := japanesePunctuation[key]; ok {
		return s
	}
	return string(rune(key))
}

func widthDigit(key uint32, fullWidth bool) string {
	if fullWidth {
		return string(rune(key - '0' + '０'))
	}
	return string(rune(key))
}

func directASCII(key uint32, fullWidth bool) string {
	ch := string(rune(key))
	if fullWidth {
		return xkb.ASCIIToFullWidth(ch)
	}
	return ch
}

func asciiToFullWidth(s string) string {
	return xkb.ASCIIToFullWidth(s)
}

func isASCIILetters(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 'A' || s[i] > 'Z' && s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return true
}

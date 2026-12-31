package japanese

// XKB keysyms shared by the Linux frontends. Printable keys use their ASCII
// values after the wrapper's keyboard-layout translation.
const (
	keyBackspace  = 0xff08
	keyTab        = 0xff09
	keyReturn     = 0xff0d
	keyEscape     = 0xff1b
	keyHome       = 0xff50
	keyLeft       = 0xff51
	keyUp         = 0xff52
	keyRight      = 0xff53
	keyDown       = 0xff54
	keyPageUp     = 0xff55
	keyPageDown   = 0xff56
	keyEnd        = 0xff57
	keyKPSpace    = 0xff80
	keyKPTab      = 0xff89
	keyKPEnter    = 0xff8d
	keyKPHome     = 0xff95
	keyKPLeft     = 0xff96
	keyKPUp       = 0xff97
	keyKPRight    = 0xff98
	keyKPDown     = 0xff99
	keyKPPageUp   = 0xff9a
	keyKPPageDown = 0xff9b
	keyKPEnd      = 0xff9c
	keyKPDelete   = 0xff9f
	keyKPMultiply = 0xffaa
	keyKPAdd      = 0xffab
	keyKPSeparate = 0xffac
	keyKPSubtract = 0xffad
	keyKPDecimal  = 0xffae
	keyKPDivide   = 0xffaf
	keyKP0        = 0xffb0
	keyKP9        = 0xffb9
	keyKPEqual    = 0xffbd
	keyBackTab    = 0xfe20
	keyDelete     = 0xffff
	keyF6         = 0xffc3
	keyF7         = 0xffc4
	keyF8         = 0xffc5
	keyF9         = 0xffc6
	keyF10        = 0xffc7
)

// normalizeKey folds keypad navigation and digits into their main-key
// equivalents, matching what the Linux wrappers present to the engine.
func normalizeKey(key uint32) uint32 {
	switch key {
	case keyKPSpace:
		return ' '
	case keyKPTab:
		return keyTab
	case keyKPEnter:
		return keyReturn
	case keyKPHome:
		return keyHome
	case keyKPLeft:
		return keyLeft
	case keyKPUp:
		return keyUp
	case keyKPRight:
		return keyRight
	case keyKPDown:
		return keyDown
	case keyKPPageUp:
		return keyPageUp
	case keyKPPageDown:
		return keyPageDown
	case keyKPEnd:
		return keyEnd
	case keyKPDelete:
		return keyDelete
	case keyKPMultiply:
		return '*'
	case keyKPAdd:
		return '+'
	case keyKPSeparate:
		return ','
	case keyKPSubtract:
		return '-'
	case keyKPDecimal:
		return '.'
	case keyKPDivide:
		return '/'
	case keyKPEqual:
		return '='
	}
	if key >= keyKP0 && key <= keyKP9 {
		return uint32('0' + (key - keyKP0))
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
		return asciiToFullWidth(ch)
	}
	return ch
}

func asciiToFullWidth(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r >= 0x21 && r <= 0x7e {
			r += 0xfee0
		}
		out = append(out, r)
	}
	return string(out)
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

package xkb

import "strings"

// XKB keysyms shared across Pinyin, Japanese, and Linux desktop wrappers.
// Printable keys use their ASCII values after keyboard-layout translation.
const (
	KeyBackspace   = 0xff08
	KeyTab         = 0xff09
	KeyReturn      = 0xff0d
	KeyEscape      = 0xff1b
	KeyHome        = 0xff50
	KeyLeft        = 0xff51
	KeyUp          = 0xff52
	KeyRight       = 0xff53
	KeyDown        = 0xff54
	KeyPageUp      = 0xff55
	KeyPageDown    = 0xff56
	KeyEnd         = 0xff57
	KeyKPSpace     = 0xff80
	KeyKPTab       = 0xff89
	KeyKPEnter     = 0xff8d
	KeyKPHome      = 0xff95
	KeyKPLeft      = 0xff96
	KeyKPUp        = 0xff97
	KeyKPRight     = 0xff98
	KeyKPDown      = 0xff99
	KeyKPPageUp    = 0xff9a
	KeyKPPageDown  = 0xff9b
	KeyKPEnd       = 0xff9c
	KeyKPDelete    = 0xff9f
	KeyKPMultiply  = 0xffaa
	KeyKPAdd       = 0xffab
	KeyKPSeparator = 0xffac
	KeyKPSubtract  = 0xffad
	KeyKPDecimal   = 0xffae
	KeyKPDivide    = 0xffaf
	KeyKP0         = 0xffb0
	KeyKP9         = 0xffb9
	KeyKPEqual     = 0xffbd
	KeyBackTab     = 0xfe20
	KeyDelete      = 0xffff
	KeyF6          = 0xffc3
	KeyF7          = 0xffc4
	KeyF8          = 0xffc5
	KeyF9          = 0xffc6
	KeyF10         = 0xffc7
)

// NormalizeKeypadNavigation folds keypad navigation, space, tab, and enter
// into their main-key equivalents while preserving keypad digits (KP_0..KP_9)
// and calculator operators (KP_Multiply..KP_Equal) so callers can keep numpad
// arithmetic distinct from language-specific punctuation.
func NormalizeKeypadNavigation(key uint32) uint32 {
	switch key {
	case KeyKPSpace:
		return ' '
	case KeyKPTab:
		return KeyTab
	case KeyKPEnter:
		return KeyReturn
	case KeyKPHome:
		return KeyHome
	case KeyKPLeft:
		return KeyLeft
	case KeyKPUp:
		return KeyUp
	case KeyKPRight:
		return KeyRight
	case KeyKPDown:
		return KeyDown
	case KeyKPPageUp:
		return KeyPageUp
	case KeyKPPageDown:
		return KeyPageDown
	case KeyKPEnd:
		return KeyEnd
	case KeyKPDelete:
		return KeyDelete
	default:
		return key
	}
}

// KeypadOperatorASCII maps a keypad arithmetic operator keysym to its ASCII byte.
func KeypadOperatorASCII(key uint32) (byte, bool) {
	switch key {
	case KeyKPMultiply:
		return '*', true
	case KeyKPAdd:
		return '+', true
	case KeyKPSeparator:
		return ',', true
	case KeyKPSubtract:
		return '-', true
	case KeyKPDecimal:
		return '.', true
	case KeyKPDivide:
		return '/', true
	case KeyKPEqual:
		return '=', true
	default:
		return 0, false
	}
}

// KeypadDigit maps KP_0..KP_9 to ASCII '0'..'9'.
func KeypadDigit(key uint32) (byte, bool) {
	if key >= KeyKP0 && key <= KeyKP9 {
		return byte('0' + (key - KeyKP0)), true
	}
	return 0, false
}

// IsASCIIPunctuation reports whether key is a printable ASCII punctuation character.
func IsASCIIPunctuation(key uint32) bool {
	return key >= '!' && key <= '/' || key >= ':' && key <= '@' ||
		key >= '[' && key <= '`' || key >= '{' && key <= '~'
}

// IsAddressScheme reports common URL schemes shared by Pinyin and Japanese
// temporary English address mode.
func IsAddressScheme(raw string) bool {
	switch raw {
	case "http", "https", "ftp", "ftps", "file", "ssh", "mailto":
		return true
	default:
		return false
	}
}

// RuneToFullWidth converts printable ASCII 0x20..0x7E to full-width forms.
func RuneToFullWidth(r rune) rune {
	if r == ' ' {
		return '　'
	}
	if r >= 0x21 && r <= 0x7E {
		return r + 0xFEE0
	}
	return r
}

// ASCIIToFullWidth converts printable ASCII 0x21..0x7E characters in s to full-width.
func ASCIIToFullWidth(s string) string {
	var b strings.Builder
	b.Grow(len(s) * 3)
	for _, r := range s {
		if r >= 0x21 && r <= 0x7E {
			r += 0xFEE0
		}
		b.WriteRune(r)
	}
	return b.String()
}

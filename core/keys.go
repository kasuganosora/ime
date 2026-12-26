package imecore

import "unicode/utf8"

// XKB keysyms are shared by the two Linux frontends. Printable keys use
// their ASCII values, after keyboard layout and Shift translation.
const (
	keyBackspace   = 0xff08
	keyTab         = 0xff09
	keyReturn      = 0xff0d
	keyEscape      = 0xff1b
	keyHome        = 0xff50
	keyLeft        = 0xff51
	keyUp          = 0xff52
	keyRight       = 0xff53
	keyDown        = 0xff54
	keyPageUp      = 0xff55
	keyPageDown    = 0xff56
	keyEnd         = 0xff57
	keyKPSpace     = 0xff80
	keyKPTab       = 0xff89
	keyKPEnter     = 0xff8d
	keyKPHome      = 0xff95
	keyKPLeft      = 0xff96
	keyKPUp        = 0xff97
	keyKPRight     = 0xff98
	keyKPDown      = 0xff99
	keyKPPageUp    = 0xff9a
	keyKPPageDown  = 0xff9b
	keyKPEnd       = 0xff9c
	keyKPDelete    = 0xff9f
	keyKPMultiply  = 0xffaa
	keyKPAdd       = 0xffab
	keyKPSeparator = 0xffac
	keyKPSubtract  = 0xffad
	keyKPDecimal   = 0xffae
	keyKPDivide    = 0xffaf
	keyKP0         = 0xffb0
	keyKP9         = 0xffb9
	keyKPEqual     = 0xffbd
	keyBackTab     = 0xfe20
	keyDelete      = 0xffff
)

func normalizeKeypadNavigation(key uint32) uint32 {
	switch key {
	case keyKPSpace:
		return ' '
	case keyKPTab:
		return keyTab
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
	default:
		return key
	}
}

func keypadOperatorASCII(key uint32) (byte, bool) {
	switch key {
	case keyKPMultiply:
		return '*', true
	case keyKPAdd:
		return '+', true
	case keyKPSeparator:
		return ',', true
	case keyKPSubtract:
		return '-', true
	case keyKPDecimal:
		return '.', true
	case keyKPDivide:
		return '/', true
	case keyKPEqual:
		return '=', true
	default:
		return 0, false
	}
}

// ProcessKey handles one key press atomically. The host filters releases,
// direct mode, sensitive fields and shortcuts with Alt/Super before calling.
func (s *Session) ProcessKey(key uint32, shift, ctrl bool) SelectResult {
	if s == nil {
		return SelectResult{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	key = normalizeKeypadNavigation(key)
	handled := SelectResult{Handled: true}
	if ctrl {
		if shift {
			if key == 'F' || key == 'f' {
				s.traditional = !s.traditional
				return handled
			}
			return SelectResult{}
		}
		switch key {
		case keyUp, keyDown, keyDelete:
			if len(s.rawKeys) == 0 || len(s.cands) == 0 {
				return SelectResult{}
			}
			action := PinWord
			if key == keyDown {
				action = UnpinWord
			}
			if key == keyDelete {
				action = ForgetWord
			}
			s.editUserWordLocked(s.highlight, action)
			// Keep Ctrl+Delete away from the editor during composition,
			// even when the candidate has no personal record to forget.
			return handled
		case '.':
			s.asciiPunct = !s.asciiPunct
			s.singleQuote, s.doubleQuote = false, false
			return handled
		}
		return SelectResult{}
	}
	if shift && key == ' ' {
		s.fullWidth = !s.fullWidth
		s.latin = latinOff
		s.latinLen = 0
		return handled
	}

	editing := len(s.rawKeys) > 0 || len(s.committed) > 0
	active := editing || s.associating
	afterDigit := s.lastDigit
	s.lastDigit = false
	// Pass a temporary English word through to the host. Do not feed
	// addresses, URLs or their suffixes into the learned dictionary.
	if s.latin != latinOff {
		switch {
		case key == keyEscape:
			s.latin = latinOff
			s.latinLen = 0
			return SelectResult{}
		case key == keyBackspace:
			if s.latinLen > 0 {
				s.latinLen--
			}
			if s.latinLen == 0 {
				s.latin = latinOff
			}
			return SelectResult{}
		case key == keyDelete || key == keyLeft || key == keyRight:
			return SelectResult{}
		case key >= keyKP0 && key <= keyKP9:
			s.latinLen++
			s.lastDigit = true
			return SelectResult{}
		case key > ' ' && key <= '~':
			if s.latin == latinAddress {
				s.latinLen++
				s.lastDigit = key >= '0' && key <= '9'
				return SelectResult{}
			}
			if key == '@' || key == '/' || key == ':' {
				s.latin = latinAddress
				s.latinLen++
				return SelectResult{}
			}
			if key == '.' || isWordKey(key) {
				s.latinLen++
				s.lastDigit = key >= '0' && key <= '9'
				return SelectResult{}
			}
		}
		s.latin = latinOff
		s.latinLen = 0
	}
	if !s.fullWidth && s.caret == len(s.rawKeys) && len(s.committed) == 0 {
		switch {
		case key == '@' && editing,
			key == ':' && isAddressScheme(s.rawKeys),
			key == '.' && s.rawKeys == "www":
			raw := s.commitRawLocked() + string(rune(key))
			s.latin = latinAddress
			s.latinLen = len(raw)
			return commitText(raw)
		case key >= 'A' && key <= 'Z':
			s.latin = latinWord
			s.preceding = ""
			if editing {
				raw := s.commitRawLocked() + string(rune(key))
				s.latinLen = len(raw)
				return commitText(raw)
			}
			s.latinLen = 1
			s.clearLocked()
			return SelectResult{}
		}
	}
	if key >= 'a' && key <= 'z' || key == '\'' && s.caret > 0 || key == '?' && s.vmodeWildcardAllowedLocked() {
		return SelectResult{Handled: s.pushKeyLocked(byte(key))}
	}
	if active {
		switch key {
		case keyEscape:
			s.clearLocked()
			return handled
		case keyUp, keyDown:
			i := s.page*s.pageSize + s.highlight
			if key == keyUp {
				i--
			} else {
				i++
			}
			if i >= 0 && i < len(s.cands) {
				s.page, s.highlight = i/s.pageSize, i%s.pageSize
			}
			return handled
		case '-', '=', keyPageUp, keyPageDown, keyTab, keyBackTab:
			if key == '-' || key == keyPageUp || key == keyBackTab || key == keyTab && shift {
				s.pageLocked(-1)
			} else {
				s.pageLocked(1)
			}
			return handled
		case ' ':
			if len(s.cands) == 0 {
				return commitText(s.commitRawLocked())
			}
			return s.selectLocked(s.page*s.pageSize + s.highlight)
		case keyReturn, keyKPEnter, keyBackspace, keyDelete, keyLeft, keyRight, keyHome, keyEnd:
			if !editing {
				// Idle suggestions must not eat an editor navigation or deletion.
				s.clearLocked()
				return SelectResult{}
			}
			if key == keyReturn || key == keyKPEnter {
				return commitText(s.commitRawLocked())
			}
			s.editLocked(key)
			return handled
		}
		if key >= '1' && key <= '9' {
			idx := int(key - '1')
			if idx < s.pageSize {
				return s.selectLocked(s.page*s.pageSize + idx)
			}
			return SelectResult{}
		}
		if key >= keyKP0+1 && key <= keyKP9 {
			idx := int(key - (keyKP0 + 1))
			if idx < s.pageSize && s.page*s.pageSize+idx < len(s.cands) {
				return s.selectLocked(s.page*s.pageSize + idx)
			}
			if !editing {
				s.clearLocked()
				s.lastDigit = true
				return SelectResult{}
			}
		}
	}

	// Keypad digits and operators outside active selection.
	if key >= keyKP0 && key <= keyKP9 {
		ch := rune('0' + (key - keyKP0))
		s.lastDigit = true
		if !editing {
			if s.associating {
				s.clearLocked()
			}
			if s.fullWidth {
				return commitText(string(ch + 0xfee0))
			}
			return SelectResult{}
		}
		out := ch
		if s.fullWidth {
			out = ch + 0xfee0
		}
		return commitText(s.commitActiveForSuffixLocked() + string(out))
	}
	if op, ok := keypadOperatorASCII(key); ok {
		if !editing {
			if s.associating {
				s.clearLocked()
			}
			if s.fullWidth {
				return commitText(string(rune(op) + 0xfee0))
			}
			return SelectResult{}
		}
		out := rune(op)
		if s.fullWidth {
			out += 0xfee0
		}
		return commitText(s.commitActiveForSuffixLocked() + string(out))
	}

	if key < ' ' || key > '~' {
		return SelectResult{}
	}
	if !editing && (key == '.' || key == ':' || key == '^') && !s.fullWidth && (afterDigit || endsInDigit(s.preceding)) {
		if s.associating {
			s.clearLocked()
		}
		return SelectResult{}
	}
	s.lastDigit = key >= '0' && key <= '9'
	punct := s.punctuationLocked(rune(key))
	if punct == "" {
		if !editing || !isPunctuation(key) {
			return SelectResult{}
		}
		punct = string(rune(key))
	}
	// Commit the conversion and punctuation as one edit. Never discard
	// unconverted keys when only a prefix is available.
	text := ""
	if editing {
		text = s.commitActiveForSuffixLocked()
	}
	s.clearLocked()
	s.preceding = ""
	return commitText(text + punct)
}

func (s *Session) commitActiveForSuffixLocked() string {
	i := s.page*s.pageSize + s.highlight
	if i < len(s.cands) && s.cands[i].Full {
		return s.selectLocked(i).Committed
	}
	return s.commitRawLocked()
}

func commitText(text string) SelectResult {
	return SelectResult{Handled: true, Done: true, Committed: text}
}

func (s *Session) editLocked(key uint32) {
	switch key {
	case keyHome:
		s.caret = 0
	case keyEnd:
		s.caret = len(s.rawKeys)
	case keyLeft:
		_, n := utf8.DecodeLastRuneInString(s.rawKeys[:s.caret])
		s.caret -= n
	case keyRight:
		_, n := utf8.DecodeRuneInString(s.rawKeys[s.caret:])
		s.caret += n
	case keyBackspace:
		s.backspaceLocked()
	case keyDelete:
		if s.caret < len(s.rawKeys) {
			_, n := utf8.DecodeRuneInString(s.rawKeys[s.caret:])
			s.rawKeys = s.rawKeys[:s.caret] + s.rawKeys[s.caret+n:]
			s.refreshLocked()
		}
	}
}

type latinMode uint8

const (
	latinOff latinMode = iota
	latinWord
	latinAddress
)

func isAddressScheme(raw string) bool {
	switch raw {
	case "http", "https", "ftp", "ftps", "file", "ssh", "mailto":
		return true
	default:
		return false
	}
}

func isWordKey(key uint32) bool {
	return key >= 'A' && key <= 'Z' || key >= 'a' && key <= 'z' ||
		key >= '0' && key <= '9' || key == '-' || key == '_' || key == '+' || key == '#'
}

func endsInDigit(text string) bool {
	return len(text) > 0 && text[len(text)-1] >= '0' && text[len(text)-1] <= '9'
}

func isPunctuation(key uint32) bool {
	return key >= '!' && key <= '/' || key >= ':' && key <= '@' ||
		key >= '[' && key <= '`' || key >= '{' && key <= '~'
}

var chinesePunctuation = map[rune]string{
	',': "，", '.': "。", '?': "？", '!': "！", ';': "；", ':': "：",
	'(': "（", ')': "）", '[': "【", ']': "】", '<': "《", '>': "》",
	'\\': "、", '^': "……", '_': "——", '$': "￥", '~': "～",
}

func (s *Session) punctuationLocked(ch rune) string {
	if s.asciiPunct && isPunctuation(uint32(ch)) {
		return ""
	}
	if !s.asciiPunct {
		switch ch {
		case '"':
			s.doubleQuote = !s.doubleQuote
			if s.doubleQuote {
				return "“"
			}
			return "”"
		case '\'':
			s.singleQuote = !s.singleQuote
			if s.singleQuote {
				return "‘"
			}
			return "’"
		}
		if text := chinesePunctuation[ch]; text != "" {
			return text
		}
	}
	if s.fullWidth {
		if ch == ' ' {
			return "　"
		}
		return string(ch + 0xfee0)
	}
	return ""
}

package imecore

import (
	"unicode/utf8"

	"github.com/kasuganosora/ime/internal/xkb"
)

// XKB keysyms are shared via internal/xkb across Pinyin, Japanese, and Linux wrappers.
const (
	keyBackspace   = xkb.KeyBackspace
	keyTab         = xkb.KeyTab
	keyReturn      = xkb.KeyReturn
	keyEscape      = xkb.KeyEscape
	keyHome        = xkb.KeyHome
	keyLeft        = xkb.KeyLeft
	keyUp          = xkb.KeyUp
	keyRight       = xkb.KeyRight
	keyDown        = xkb.KeyDown
	keyPageUp      = xkb.KeyPageUp
	keyPageDown    = xkb.KeyPageDown
	keyEnd         = xkb.KeyEnd
	keyKPSpace     = xkb.KeyKPSpace
	keyKPTab       = xkb.KeyKPTab
	keyKPEnter     = xkb.KeyKPEnter
	keyKPHome      = xkb.KeyKPHome
	keyKPLeft      = xkb.KeyKPLeft
	keyKPUp        = xkb.KeyKPUp
	keyKPRight     = xkb.KeyKPRight
	keyKPDown      = xkb.KeyKPDown
	keyKPPageUp    = xkb.KeyKPPageUp
	keyKPPageDown  = xkb.KeyKPPageDown
	keyKPEnd       = xkb.KeyKPEnd
	keyKPDelete    = xkb.KeyKPDelete
	keyKPMultiply  = xkb.KeyKPMultiply
	keyKPAdd       = xkb.KeyKPAdd
	keyKPSeparator = xkb.KeyKPSeparator
	keyKPSubtract  = xkb.KeyKPSubtract
	keyKPDecimal   = xkb.KeyKPDecimal
	keyKPDivide    = xkb.KeyKPDivide
	keyKP0         = xkb.KeyKP0
	keyKP9         = xkb.KeyKP9
	keyKPEqual     = xkb.KeyKPEqual
	keyBackTab     = xkb.KeyBackTab
	keyDelete      = xkb.KeyDelete
)

func normalizeKeypadNavigation(key uint32) uint32 {
	if key == keyKPEnter {
		// Keep keyKPEnter distinct for Pinyin editing vs idle checks below.
		return key
	}
	return xkb.NormalizeKeypadNavigation(key)
}

func keypadOperatorASCII(key uint32) (byte, bool) {
	return xkb.KeypadOperatorASCII(key)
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
	return xkb.IsAddressScheme(raw)
}

func isWordKey(key uint32) bool {
	return key >= 'A' && key <= 'Z' || key >= 'a' && key <= 'z' ||
		key >= '0' && key <= '9' || key == '-' || key == '_' || key == '+' || key == '#'
}

func endsInDigit(text string) bool {
	return len(text) > 0 && text[len(text)-1] >= '0' && text[len(text)-1] <= '9'
}

func isPunctuation(key uint32) bool {
	return xkb.IsASCIIPunctuation(key)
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

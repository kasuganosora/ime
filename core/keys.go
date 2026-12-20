package imecore

import "unicode/utf8"

// XKB keysyms are shared by the two Linux frontends. Printable keys use
// their ASCII values, after keyboard layout and Shift translation.
const (
	keyBackspace = 0xff08
	keyTab       = 0xff09
	keyReturn    = 0xff0d
	keyEscape    = 0xff1b
	keyHome      = 0xff50
	keyLeft      = 0xff51
	keyUp        = 0xff52
	keyRight     = 0xff53
	keyDown      = 0xff54
	keyPageUp    = 0xff55
	keyPageDown  = 0xff56
	keyEnd       = 0xff57
	keyKPEnter   = 0xff8d
	keyBackTab   = 0xfe20
	keyDelete    = 0xffff
)

// ProcessKey handles one key press atomically. The host filters releases,
// direct mode, sensitive fields and shortcuts with Alt/Super before calling.
func (s *Session) ProcessKey(key uint32, shift, ctrl bool) SelectResult {
	if s == nil {
		return SelectResult{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	handled := SelectResult{Handled: true}
	if ctrl {
		if shift {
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
		return handled
	}

	editing := len(s.rawKeys) > 0 || len(s.committed) > 0
	active := editing || s.associating
	afterDigit := s.lastDigit
	s.lastDigit = false
	// Pass a temporary English word through to the host. Do not feed
	// addresses, URLs or their suffixes into the learned dictionary.
	if s.latin != latinOff {
		if key > ' ' && key <= '~' && (s.latin == latinAddress || isWordKey(key)) {
			return SelectResult{}
		}
		s.latin = latinOff
	}
	if !s.fullWidth && s.caret == len(s.rawKeys) && len(s.committed) == 0 {
		switch {
		case key == '@' && editing,
			key == ':' && (s.rawKeys == "http" || s.rawKeys == "https"),
			key == '.' && s.rawKeys == "www":
			s.latin = latinAddress
			return commitText(s.commitRawLocked() + string(rune(key)))
		case key >= 'A' && key <= 'Z':
			s.latin = latinWord
			s.preceding = ""
			if editing {
				return commitText(s.commitRawLocked() + string(rune(key)))
			}
			s.clearLocked()
			return SelectResult{}
		}
	}
	if key >= 'a' && key <= 'z' || key == '\'' && s.caret > 0 {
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
	}

	if key < ' ' || key > '~' {
		return SelectResult{}
	}
	if !editing && key == '.' && !s.fullWidth && (afterDigit || endsInDigit(s.preceding)) {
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
		i := s.page*s.pageSize + s.highlight
		if i < len(s.cands) && s.cands[i].Full {
			text = s.selectLocked(i).Committed
		} else {
			text = s.commitRawLocked()
		}
	}
	s.clearLocked()
	s.preceding = ""
	return commitText(text + punct)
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

func isWordKey(key uint32) bool {
	return key >= 'A' && key <= 'Z' || key >= 'a' && key <= 'z' ||
		key >= '0' && key <= '9' || key == '-' || key == '_'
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

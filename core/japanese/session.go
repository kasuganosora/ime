package japanese

import (
	"errors"
	"fmt"
	"sync"

	"github.com/kasuganosora/ime/core/ja"
)

const (
	hintLengthLimit  = "入力上限に達しました"
	hintNoCandidates = "変換候補がありません"
)

// Session is one input context. All exported methods are safe for concurrent
// use. Raw is the sole editable truth; composition and candidates are always
// derived from it (or from the frozen decode snapshot after Space).
type Session struct {
	mu sync.Mutex

	rt            *Runtime
	phase         Phase
	raw           []byte
	caret         int
	composition   ja.ComposeResult
	generation    uint64
	maxCandidates int
	candidates    []JapaneseCandidate
	selected      int
	pageSize      int
	latinMode     LatinMode
	fullWidth     bool
	asciiPunct    bool
	showReading   bool
	private       bool
	hint          string

	prefSeen        bool
	prefPageSize    int
	prefFullWidth   bool
	prefASCIIPunct  bool
	prefShowReading bool
}

// NewSession creates an idle session. MaxCandidates is normalized to the
// default 20 when non-positive and capped at 32; an explicit PageSize must be
// in 1..9. Runtime must be a successfully published, immutable instance.
func NewSession(rt *Runtime, opts SessionOptions) (*Session, error) {
	if rt == nil || rt.conv == nil {
		return nil, errors.New("japanese: runtime not ready")
	}
	maxCandidates := opts.MaxCandidates
	if maxCandidates <= 0 {
		maxCandidates = DefaultMaxCandidates
	}
	if maxCandidates > MaxCandidateLimit {
		maxCandidates = MaxCandidateLimit
	}
	pageSize := opts.PageSize
	if pageSize == 0 {
		pageSize = DefaultPageSize
	}
	if pageSize < 1 || pageSize > MaxPageSize {
		return nil, fmt.Errorf("japanese: invalid page size %d", opts.PageSize)
	}
	return &Session{
		rt:            rt,
		phase:         PhaseIdle,
		selected:      -1,
		pageSize:      pageSize,
		maxCandidates: maxCandidates,
		fullWidth:     opts.FullWidth,
		asciiPunct:    opts.ASCIIPunct,
		showReading:   opts.ShowReading,
		private:       opts.Private,
	}, nil
}

func (s *Session) touchLocked() {
	s.generation++
}

func (s *Session) setHintLocked(hint string) {
	if s.hint == hint {
		return
	}
	s.hint = hint
	s.touchLocked()
}

// clearCompositionLocked drops the input snapshot but leaves presentation
// options untouched. Callers decide whether to bump the generation.
func (s *Session) clearCompositionLocked() {
	s.phase = PhaseIdle
	s.raw = nil
	s.caret = 0
	s.composition = ja.ComposeResult{}
	s.candidates = nil
	s.selected = -1
	s.hint = ""
}

func (s *Session) clearAllInputLocked() bool {
	changed := s.phase != PhaseIdle || len(s.raw) != 0 || s.caret != 0 ||
		len(s.candidates) != 0 || s.selected != -1 || s.hint != "" ||
		s.latinMode != LatinOff || s.composition.Preedit != "" ||
		s.composition.FinalText != "" || s.composition.LookupReading != "" ||
		len(s.composition.Spans) != 0
	s.clearCompositionLocked()
	s.latinMode = LatinOff
	if changed {
		s.touchLocked()
	}
	return changed
}

// rebuildAfterRawChangeLocked re-derives everything from raw. It is only
// called when raw actually changes; caret-only movement uses a cheaper path
// that does not rerun the decoder.
func (s *Session) rebuildAfterRawChangeLocked() {
	s.latinMode = LatinOff
	if len(s.raw) == 0 {
		s.clearCompositionLocked()
		s.touchLocked()
		return
	}
	if s.caret < 0 {
		s.caret = 0
	}
	if s.caret > len(s.raw) {
		s.caret = len(s.raw)
	}
	s.phase = PhaseComposingRaw
	s.hint = ""
	s.composition = ja.Compose(string(s.raw), s.caret)
	s.candidates = nil
	if s.composition.CanConvert {
		reading := s.composition.LookupReading
		decoded := s.rt.conv.Convert(reading)
		s.candidates = buildCandidates(decoded, reading, ja.ToKatakana(reading), s.maxCandidates)
	}
	if len(s.candidates) > 0 {
		s.selected = 0
	} else {
		s.selected = -1
	}
	s.touchLocked()
}

func (s *Session) insertRawByteLocked(ch byte) {
	caret := s.caret
	if caret < 0 {
		caret = 0
	}
	if caret > len(s.raw) {
		caret = len(s.raw)
	}
	raw := make([]byte, 0, len(s.raw)+1)
	raw = append(raw, s.raw[:caret]...)
	raw = append(raw, ch)
	raw = append(raw, s.raw[caret:]...)
	s.raw = raw
	s.caret = caret + 1
	s.rebuildAfterRawChangeLocked()
}

func (s *Session) insertRawInteractiveLocked(ch byte) KeyResult {
	if len(s.raw) >= MaxRawBytes {
		s.setHintLocked(hintLengthLimit)
		return KeyResult{Handled: true}
	}
	s.insertRawByteLocked(ch)
	return KeyResult{Handled: true}
}

func (s *Session) deleteBackwardRawLocked() {
	if s.caret <= 0 || s.caret > len(s.raw) {
		return
	}
	raw := make([]byte, 0, len(s.raw)-1)
	raw = append(raw, s.raw[:s.caret-1]...)
	raw = append(raw, s.raw[s.caret:]...)
	s.raw = raw
	s.caret--
	s.rebuildAfterRawChangeLocked()
}

func (s *Session) deleteForwardRawLocked() {
	if s.caret < 0 || s.caret >= len(s.raw) {
		return
	}
	raw := make([]byte, 0, len(s.raw)-1)
	raw = append(raw, s.raw[:s.caret]...)
	raw = append(raw, s.raw[s.caret+1:]...)
	s.raw = raw
	s.rebuildAfterRawChangeLocked()
}

func (s *Session) moveCaretKeyLocked(key uint32) KeyResult {
	next := s.caret
	switch key {
	case keyHome:
		next = 0
	case keyEnd:
		next = len(s.raw)
	case keyLeft:
		if next > 0 {
			next--
		}
	case keyRight:
		if next < len(s.raw) {
			next++
		}
	}
	if next != s.caret {
		s.caret = next
		s.composition = ja.Compose(string(s.raw), s.caret)
		s.hint = ""
		s.touchLocked()
	}
	return KeyResult{Handled: true}
}

func (s *Session) commitTextLocked(text string) KeyResult {
	s.clearCompositionLocked()
	s.latinMode = LatinOff
	s.touchLocked()
	if text == "" {
		return KeyResult{Handled: true}
	}
	return KeyResult{Handled: true, Done: true, Committed: text}
}

func (s *Session) selectedSurfaceLocked() string {
	if s.selected >= 0 && s.selected < len(s.candidates) {
		return s.candidates[s.selected].Surface
	}
	return ""
}

func (s *Session) freezeLocked(selectLast bool) KeyResult {
	if s.phase != PhaseComposingRaw || len(s.candidates) == 0 {
		return KeyResult{Handled: true}
	}
	s.phase = PhaseConverted
	s.hint = ""
	if selectLast {
		s.selected = len(s.candidates) - 1
	} else {
		s.selected = 0
	}
	s.touchLocked()
	return KeyResult{Handled: true}
}

func (s *Session) revertConversionLocked() {
	if s.phase != PhaseConverted {
		return
	}
	s.phase = PhaseComposingRaw
	s.hint = ""
	s.selected = 0
	if len(s.candidates) == 0 {
		s.selected = -1
	}
	s.touchLocked()
}

func (s *Session) moveSelectionLocked(delta int) bool {
	n := len(s.candidates)
	if n == 0 {
		return false
	}
	if s.selected < 0 || s.selected >= n {
		s.selected = 0
	}
	next := s.selected + delta
	if next < 0 {
		next = n - 1
	}
	if next >= n {
		next = 0
	}
	if next == s.selected {
		return false
	}
	s.selected = next
	s.touchLocked()
	return true
}

func (s *Session) movePageLocked(delta int) bool {
	n := len(s.candidates)
	if n == 0 {
		return false
	}
	if s.selected < 0 || s.selected >= n {
		s.selected = 0
	}
	page := s.selected / s.pageSize
	inPage := s.selected % s.pageSize
	target := page + delta
	if target < 0 {
		return false
	}
	start := target * s.pageSize
	if start >= n {
		return false
	}
	count := n - start
	if count > s.pageSize {
		count = s.pageSize
	}
	if inPage >= count {
		inPage = count - 1
	}
	next := start + inPage
	if next != s.selected {
		s.selected = next
		s.touchLocked()
	}
	return true
}

// Snapshot returns a consistent deep copy of the visible state.
func (s *Session) Snapshot() Snapshot {
	if s == nil {
		return Snapshot{Selected: -1}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

func (s *Session) snapshotLocked() Snapshot {
	snap := Snapshot{
		Phase:              s.phase,
		Raw:                string(s.raw),
		Caret:              s.caret,
		Preedit:            s.composition.Preedit,
		PreeditCursorBytes: s.composition.PreeditCursorBytes,
		PendingRomaji:      s.composition.PendingRomaji,
		FinalText:          s.composition.FinalText,
		LookupReading:      s.composition.LookupReading,
		CanConvert:         s.composition.CanConvert,
		Selected:           s.selected,
		PageSize:           s.pageSize,
		Generation:         s.generation,
		LatinMode:          s.latinMode,
		FullWidth:          s.fullWidth,
		ASCIIPunct:         s.asciiPunct,
		ShowReading:        s.showReading,
		Private:            s.private,
		Hint:               s.hint,
		TotalCandidates:    len(s.candidates),
	}
	if len(s.composition.Spans) > 0 {
		snap.Spans = append([]ja.Span(nil), s.composition.Spans...)
	}
	if len(s.candidates) > 0 {
		snap.Candidates = make([]JapaneseCandidate, len(s.candidates))
		for i, c := range s.candidates {
			snap.Candidates[i] = cloneCandidate(c)
		}
		snap.TotalPages = (len(s.candidates) + s.pageSize - 1) / s.pageSize
	}
	if s.selected >= 0 && s.selected < len(s.candidates) {
		snap.Page = s.selected / s.pageSize
		snap.Highlighted = s.selected % s.pageSize
		if s.phase == PhaseConverted {
			// Once converted, the visible preedit is the highlighted surface
			// and the cursor sits at its UTF-8 end. The raw composition remains
			// available in FinalText/LookupReading/Spans for undo/redecode.
			snap.Preedit = s.candidates[s.selected].Surface
			snap.PreeditCursorBytes = len(snap.Preedit)
		}
	}
	return snap
}

// Phase returns the current core phase under the session lock.
func (s *Session) Phase() Phase {
	if s == nil {
		return PhaseIdle
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.phase
}

// SetPageSize changes only page presentation. It does not rerank or unfreeze
// candidates; the global selection is preserved and page/highlight are
// recomputed from it.
func (s *Session) SetPageSize(pageSize int) error {
	if pageSize < 1 || pageSize > MaxPageSize {
		return fmt.Errorf("japanese: invalid page size %d", pageSize)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pageSize != pageSize {
		s.pageSize = pageSize
		s.touchLocked()
	}
	return nil
}

func (s *Session) SetShowReading(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.showReading != v {
		s.showReading = v
		s.touchLocked()
	}
}

func (s *Session) SetASCIIPunct(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.asciiPunct != v {
		s.asciiPunct = v
		s.touchLocked()
	}
}

func (s *Session) SetFullWidth(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fullWidth != v {
		s.fullWidth = v
		s.touchLocked()
	}
}

func (s *Session) SetPrivate(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.private != v {
		s.private = v
		s.touchLocked()
	}
}

// ApplyPreferences applies the Japanese preference defaults to a session. The
// first call initializes the tracked defaults; subsequent calls only reset a
// runtime toggle when its configured default changed. Manual session toggles
// (Shift+Space, Ctrl+., set_page_size) therefore survive a focus reload when
// the stored defaults are unchanged. Candidate order is never rebuilt.
func (s *Session) ApplyPreferences(pageSize int, fullWidth, asciiPunct, showReading bool) error {
	if s == nil {
		return errors.New("japanese: nil session")
	}
	if pageSize < 1 || pageSize > MaxPageSize {
		return fmt.Errorf("japanese: invalid preference page size %d", pageSize)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	first := !s.prefSeen
	changed := false
	if first || s.prefPageSize != pageSize {
		if s.pageSize != pageSize {
			s.pageSize = pageSize
			changed = true
		}
	}
	if first || s.prefFullWidth != fullWidth {
		if s.fullWidth != fullWidth {
			s.fullWidth = fullWidth
			changed = true
		}
	}
	if first || s.prefASCIIPunct != asciiPunct {
		if s.asciiPunct != asciiPunct {
			s.asciiPunct = asciiPunct
			changed = true
		}
	}
	if first || s.prefShowReading != showReading {
		if s.showReading != showReading {
			s.showReading = showReading
			changed = true
		}
	}
	s.prefSeen = true
	s.prefPageSize = pageSize
	s.prefFullWidth = fullWidth
	s.prefASCIIPunct = asciiPunct
	s.prefShowReading = showReading
	if changed {
		s.touchLocked()
	}
	return nil
}

// ProcessKey handles one translated XKB key press. Press/release filtering,
// Alt/Super shortcuts and focus/password-field guards belong to the wrapper.
func (s *Session) ProcessKey(key uint32, shift, ctrl bool) KeyResult {
	if s == nil {
		return KeyResult{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	key = normalizeKey(key)
	if ctrl {
		if !shift && key == '.' {
			s.asciiPunct = !s.asciiPunct
			s.touchLocked()
			return KeyResult{Handled: true}
		}
		return KeyResult{}
	}
	if shift && key >= 'a' && key <= 'z' {
		key -= 'a' - 'A'
	}

	// Temporary English modes exist only while the Japanese composition is
	// idle. They never compose kana and the host owns all passed-through text.
	if s.phase == PhaseIdle && s.latinMode != LatinOff {
		if s.latinMode == LatinWord && isASCIIAlnum(key) {
			return KeyResult{}
		}
		if s.latinMode == LatinAddress && key > ' ' && key <= '~' {
			return KeyResult{}
		}
		// Whitespace, navigation, cancellation and non-word characters end the
		// temporary mode, then the key is handled by the idle table.
		s.latinMode = LatinOff
		s.touchLocked()
	}

	switch s.phase {
	case PhaseConverted:
		return s.processConvertedLocked(key, shift)
	case PhaseComposingRaw:
		return s.processComposingLocked(key, shift)
	default:
		return s.processIdleLocked(key, shift)
	}
}

func (s *Session) processIdleLocked(key uint32, shift bool) KeyResult {
	if shift && key == ' ' {
		s.fullWidth = !s.fullWidth
		s.touchLocked()
		return KeyResult{Handled: true}
	}
	switch {
	case key == ' ':
		if s.fullWidth {
			return s.commitTextLocked("　")
		}
		return s.commitTextLocked(" ")
	case isASCIIDigit(key):
		return s.commitTextLocked(widthDigit(key, s.fullWidth))
	case isJapanesePunctuationKey(key):
		return s.commitTextLocked(punctuationFor(key, s.asciiPunct))
	case key >= 'A' && key <= 'Z':
		s.latinMode = LatinWord
		s.touchLocked()
		return KeyResult{}
	case key >= 'a' && key <= 'z':
		s.latinMode = LatinOff
		s.raw = []byte{byte(key)}
		s.caret = 1
		s.rebuildAfterRawChangeLocked()
		return KeyResult{Handled: true}
	case key == '\'' || key == '-':
		return KeyResult{}
	case key > ' ' && key <= '~':
		if s.fullWidth {
			return s.commitTextLocked(asciiToFullWidth(string(rune(key))))
		}
		return KeyResult{}
	default:
		return KeyResult{}
	}
}

func (s *Session) processComposingLocked(key uint32, shift bool) KeyResult {
	// Address triggers are checked before Japanese punctuation conversion so
	// "www." and "https:" are committed as original ASCII and enter Address.
	if s.caret == len(s.raw) {
		raw := string(s.raw)
		trigger := false
		switch key {
		case '.':
			trigger = raw == "www"
		case ':':
			trigger = raw == "http" || raw == "https"
		case '@':
			trigger = isASCIILetters(raw)
		}
		if trigger {
			committed := raw + string(rune(key))
			s.clearCompositionLocked()
			s.latinMode = LatinAddress
			s.touchLocked()
			return KeyResult{Handled: true, Done: true, Committed: committed}
		}
	}

	switch {
	case key == keyEscape:
		s.clearAllInputLocked()
		return KeyResult{Handled: true}
	case isRawKey(key):
		return s.insertRawInteractiveLocked(byte(key))
	case key == keyReturn:
		if shift {
			return s.commitTextLocked(string(s.raw))
		}
		return s.commitTextLocked(s.composition.FinalText)
	case key == keyF6:
		return s.commitTextLocked(s.composition.FinalText)
	case key == keyF7:
		return s.commitTextLocked(ja.ToKatakana(s.composition.FinalText))
	case key == keyF9:
		return s.commitTextLocked(asciiToFullWidth(string(s.raw)))
	case key == keyF10:
		return s.commitTextLocked(string(s.raw))
	case key == keyBackspace:
		s.deleteBackwardRawLocked()
		return KeyResult{Handled: true}
	case key == keyDelete:
		s.deleteForwardRawLocked()
		return KeyResult{Handled: true}
	case key == keyLeft || key == keyRight || key == keyHome || key == keyEnd:
		return s.moveCaretKeyLocked(key)
	case key == ' ' && shift:
		if len(s.candidates) > 0 {
			return s.freezeLocked(true)
		}
		return KeyResult{Handled: true}
	case (key == keyDown || key == keyTab) && !shift:
		if len(s.candidates) > 0 {
			return s.freezeLocked(false)
		}
		s.setHintLocked(hintNoCandidates)
		return KeyResult{Handled: true}
	case key == keyUp || key == keyBackTab || (key == keyTab && shift):
		if len(s.candidates) > 0 {
			return s.freezeLocked(true)
		}
		s.setHintLocked(hintNoCandidates)
		return KeyResult{Handled: true}
	case key == ' ':
		if len(s.candidates) > 0 {
			return s.freezeLocked(false)
		}
		return s.commitTextLocked(s.composition.FinalText)
	case key == keyPageUp || key == keyPageDown:
		if len(s.candidates) == 0 {
			return KeyResult{}
		}
		s.phase = PhaseConverted
		s.selected = 0
		s.hint = ""
		s.touchLocked()
		if key == keyPageDown {
			s.movePageLocked(1)
		} else {
			s.movePageLocked(-1)
		}
		return KeyResult{Handled: true}
	case isASCIIDigit(key):
		if key != '0' {
			pageStart := 0
			if s.selected >= 0 {
				pageStart = (s.selected / s.pageSize) * s.pageSize
			}
			idx := int(key - '1')
			if idx < s.pageSize && pageStart+idx < len(s.candidates) {
				return s.commitTextLocked(s.candidates[pageStart+idx].Surface)
			}
		}
		return s.commitTextLocked(s.composition.FinalText + widthDigit(key, s.fullWidth))
	case isJapanesePunctuationKey(key):
		return s.commitTextLocked(s.composition.FinalText + punctuationFor(key, s.asciiPunct))
	case key > ' ' && key <= '~':
		return s.commitTextLocked(s.composition.FinalText + directASCII(key, s.fullWidth))
	default:
		return KeyResult{}
	}
}

func (s *Session) processConvertedLocked(key uint32, shift bool) KeyResult {
	switch {
	case key == keyEscape || key == keyBackspace:
		s.revertConversionLocked()
		return KeyResult{Handled: true}
	case key == keyDelete || key == keyLeft || key == keyRight || key == keyHome || key == keyEnd:
		s.revertConversionLocked()
		if key == keyDelete {
			s.deleteForwardRawLocked()
		} else {
			s.moveCaretKeyLocked(key)
		}
		return KeyResult{Handled: true}
	case key == '\'' || key == '-':
		s.revertConversionLocked()
		return s.insertRawInteractiveLocked(byte(key))
	case key >= 'a' && key <= 'z':
		surface := s.selectedSurfaceLocked()
		s.clearCompositionLocked()
		s.latinMode = LatinOff
		s.raw = []byte{byte(key)}
		s.caret = 1
		s.rebuildAfterRawChangeLocked()
		return KeyResult{Handled: true, Done: true, Committed: surface}
	case key >= 'A' && key <= 'Z':
		surface := s.selectedSurfaceLocked()
		committed := surface + string(rune(key))
		s.clearCompositionLocked()
		s.latinMode = LatinWord
		s.touchLocked()
		return KeyResult{Handled: true, Done: true, Committed: committed}
	case key == keyReturn:
		if shift {
			return s.commitTextLocked(string(s.raw))
		}
		return s.commitTextLocked(s.selectedSurfaceLocked())
	case key == keyF6:
		return s.commitTextLocked(s.composition.FinalText)
	case key == keyF7:
		return s.commitTextLocked(ja.ToKatakana(s.composition.FinalText))
	case key == keyF9:
		return s.commitTextLocked(asciiToFullWidth(string(s.raw)))
	case key == keyF10:
		return s.commitTextLocked(string(s.raw))
	case key == ' ' && !shift:
		s.moveSelectionLocked(1)
		return KeyResult{Handled: true}
	case key == ' ' && shift:
		s.moveSelectionLocked(-1)
		return KeyResult{Handled: true}
	case (key == keyDown || key == keyTab) && !shift:
		s.moveSelectionLocked(1)
		return KeyResult{Handled: true}
	case key == keyUp || key == keyBackTab || (key == keyTab && shift):
		s.moveSelectionLocked(-1)
		return KeyResult{Handled: true}
	case key == keyPageDown:
		s.movePageLocked(1)
		return KeyResult{Handled: true}
	case key == keyPageUp:
		s.movePageLocked(-1)
		return KeyResult{Handled: true}
	case isASCIIDigit(key):
		if key != '0' {
			pageStart := 0
			if s.selected >= 0 {
				pageStart = (s.selected / s.pageSize) * s.pageSize
			}
			idx := int(key - '1')
			if idx < s.pageSize && pageStart+idx < len(s.candidates) {
				return s.commitTextLocked(s.candidates[pageStart+idx].Surface)
			}
		}
		return s.commitTextLocked(s.selectedSurfaceLocked() + widthDigit(key, s.fullWidth))
	case isJapanesePunctuationKey(key):
		return s.commitTextLocked(s.selectedSurfaceLocked() + punctuationFor(key, s.asciiPunct))
	case key > ' ' && key <= '~':
		return s.commitTextLocked(s.selectedSurfaceLocked() + directASCII(key, s.fullWidth))
	default:
		return KeyResult{}
	}
}

// PushKey is the low-level editable API. It never commits and returns false in
// Converted/temporary-English states, for invalid bytes, or once raw is full.
func (s *Session) PushKey(ch byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase == PhaseConverted || s.latinMode != LatinOff || !isAcceptedRawByte(ch) {
		return false
	}
	if len(s.raw) >= MaxRawBytes {
		return false
	}
	s.insertRawByteLocked(ch)
	return true
}

func isAcceptedRawByte(ch byte) bool {
	return ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch == '\'' || ch == '-'
}

// SetInput replaces raw as a whole and returns to raw editing. Invalid,
// non-ASCII or over-limit input is rejected atomically without changing the
// previous state.
func (s *Session) SetInput(raw string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(raw) > MaxRawBytes {
		return fmt.Errorf("japanese: raw length %d exceeds %d", len(raw), MaxRawBytes)
	}
	for i := 0; i < len(raw); i++ {
		if !isAcceptedRawByte(raw[i]) {
			return fmt.Errorf("japanese: raw byte %#x is not accepted", raw[i])
		}
	}
	if raw == "" {
		s.clearAllInputLocked()
		return nil
	}
	s.latinMode = LatinOff
	s.raw = []byte(raw)
	s.caret = len(raw)
	s.rebuildAfterRawChangeLocked()
	return nil
}

// Backspace mirrors the key-table semantics. In Converted it only undoes the
// conversion; in raw editing it removes the byte before caret; in Idle it is
// not handled.
func (s *Session) Backspace() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.latinMode != LatinOff || s.phase == PhaseIdle {
		return false
	}
	if s.phase == PhaseConverted {
		s.revertConversionLocked()
		return true
	}
	s.deleteBackwardRawLocked()
	return true
}

// CommitRaw returns the current raw key string and clears input state. It does
// not return kana, selected surfaces or converted text.
func (s *Session) CommitRaw() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw := string(s.raw)
	s.clearAllInputLocked()
	return raw
}

// Reset cancels composition and temporary English mode without committing.
func (s *Session) Reset() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearAllInputLocked()
}

// Select commits a global zero-based candidate index from either preview or
// frozen conversion. Out-of-range indexes leave the session unchanged.
func (s *Session) Select(index int) KeyResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	if index < 0 || index >= len(s.candidates) {
		return KeyResult{}
	}
	return s.commitTextLocked(s.candidates[index].Surface)
}

// SelectOnPage commits a zero-based index within the displayed page.
func (s *Session) SelectOnPage(index int) KeyResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	if index < 0 || index >= s.pageSize || len(s.candidates) == 0 {
		return KeyResult{}
	}
	page := 0
	if s.selected >= 0 {
		page = s.selected / s.pageSize
	}
	global := page*s.pageSize + index
	if global < 0 || global >= len(s.candidates) {
		return KeyResult{}
	}
	return s.commitTextLocked(s.candidates[global].Surface)
}

// PageNext freezes a raw preview with candidates if needed, then moves to the
// adjacent page. It never wraps and returns false only when no candidates are
// available to page through.
func (s *Session) PageNext() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pageByAPI(1)
}

func (s *Session) PagePrev() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pageByAPI(-1)
}

func (s *Session) pageByAPI(delta int) bool {
	if s.phase == PhaseComposingRaw {
		if len(s.candidates) == 0 {
			return false
		}
		s.freezeLocked(false)
	}
	if s.phase != PhaseConverted || len(s.candidates) == 0 {
		return false
	}
	s.movePageLocked(delta)
	return true
}

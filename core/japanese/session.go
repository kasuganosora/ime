package japanese

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/kasuganosora/ime/core/ja"
	"github.com/kasuganosora/ime/internal/xkb"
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
	latinLen      int
	lastDigit     bool
	fullWidth     bool
	asciiPunct    bool
	showReading   bool
	private       bool
	prevSurface   string
	hint          string

	// Bunsetsu / clause boundary state (active only in PhaseConverted when
	// user adjusts clause length via Shift+Left / Shift+Right or after a
	// partial clause commit leaves remaining kana).
	clauseRunes int    // 0 = full-sentence conversion; >0 = active clause length in runes
	clauseTail  string // remaining unconverted hiragana tail after active clause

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

// Runtime returns the Runtime attached to this session.
func (s *Session) Runtime() *Runtime {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rt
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
	s.raw = s.raw[:0]
	s.caret = 0
	s.composition = ja.ComposeResult{}
	s.candidates = nil
	s.selected = -1
	s.hint = ""
	s.clauseRunes = 0
	s.clauseTail = ""
}

func (s *Session) clearAllInputLocked() bool {
	changed := s.phase != PhaseIdle || len(s.raw) != 0 || s.caret != 0 ||
		len(s.candidates) != 0 || s.selected != -1 || s.hint != "" ||
		s.latinMode != LatinOff || s.composition.Preedit != "" ||
		s.composition.FinalText != "" || s.composition.LookupReading != "" ||
		len(s.composition.Spans) != 0 || s.clauseRunes != 0 || s.clauseTail != ""
	s.clearCompositionLocked()
	s.latinMode = LatinOff
	s.latinLen = 0
	s.lastDigit = false
	if changed {
		s.touchLocked()
	}
	return changed
}

func (s *Session) decodeReadingLocked(reading string, allowPredict bool) []JapaneseCandidate {
	if reading == "" {
		return nil
	}
	decoded := s.rt.conv.Convert(reading)
	cands := buildCandidates(decoded, reading, ja.HiraganaToKatakana(reading), s.maxCandidates)
	prev := s.prevSurface
	if s.private {
		prev = ""
	}
	cands = s.rt.applyRewritersWithContext(prev, reading, cands, s.maxCandidates, s.private)
	if allowPredict {
		cands = s.rt.appendPrefixPredictions(reading, cands, s.maxCandidates, s.private)
	}
	return cands
}

// rebuildAfterRawChangeLocked re-derives everything from raw. It is only
// called when raw actually changes; caret-only movement uses a cheaper path
// that does not rerun the decoder.
func (s *Session) rebuildAfterRawChangeLocked() {
	s.latinMode = LatinOff
	s.latinLen = 0
	s.lastDigit = false
	s.clauseRunes = 0
	s.clauseTail = ""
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
		s.candidates = s.decodeReadingLocked(s.composition.LookupReading, true)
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
	// Edit raw buffer in place to avoid per-keystroke slice allocations.
	s.raw = append(s.raw, 0)
	copy(s.raw[caret+1:], s.raw[caret:])
	s.raw[caret] = ch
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
	copy(s.raw[s.caret-1:], s.raw[s.caret:])
	s.raw = s.raw[:len(s.raw)-1]
	s.caret--
	s.rebuildAfterRawChangeLocked()
}

func (s *Session) deleteForwardRawLocked() {
	if s.caret < 0 || s.caret >= len(s.raw) {
		return
	}
	copy(s.raw[s.caret:], s.raw[s.caret+1:])
	s.raw = s.raw[:len(s.raw)-1]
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
		s.composition.PreeditCursorBytes = s.composition.CursorBytesForCaret(s.caret)
		s.hint = ""
		s.touchLocked()
	}
	return KeyResult{Handled: true}
}

func (s *Session) recordCandidateLocked(cand JapaneseCandidate) {
	if s.private || s.rt == nil {
		return
	}
	if cand.Surface != "" && s.rt.userDict != nil {
		if cand.Reading != "" {
			lid, rid := 0, 0
			if len(cand.Segments) == 1 && !cand.Segments[0].Unlisted {
				lid = cand.Segments[0].Lid
				rid = cand.Segments[0].Rid
			}
			s.rt.userDict.Record(cand.Reading, cand.Surface, lid, rid)
		}
		if s.prevSurface != "" {
			s.rt.userDict.RecordBigram(s.prevSurface, cand.Surface)
		}
	}
	if cand.Surface != "" {
		nextPrev := cand.Surface
		if utf8.RuneCountInString(nextPrev) > 8 && len(cand.Segments) > 1 {
			if tail := cand.Segments[len(cand.Segments)-1].Surface; tail != "" {
				nextPrev = tail
			}
		}
		s.prevSurface = nextPrev
	}
}

func (s *Session) commitTextLocked(text string) KeyResult {
	s.clearCompositionLocked()
	s.latinMode = LatinOff
	s.latinLen = 0
	s.touchLocked()
	if text == "" {
		return KeyResult{Handled: true}
	}
	return KeyResult{Handled: true, Done: true, Committed: text}
}

// commitCandidateLocked commits candidate at index, records it to UserDict when
// not in private mode, and if a bunsetsu/clause split is active advances the
// remaining tail into the next conversion clause instead of clearing to idle.
func (s *Session) commitCandidateLocked(index int, suffix string) KeyResult {
	if index < 0 || index >= len(s.candidates) {
		return s.commitTextLocked(suffix)
	}
	cand := s.candidates[index]
	s.recordCandidateLocked(cand)
	committed := cand.Surface + suffix

	if s.clauseRunes > 0 && s.clauseTail != "" && suffix == "" {
		remaining := s.clauseTail
		// Advance to the remaining unconverted kana tail in PhaseConverted.
		s.composition = ja.ComposeResult{
			Preedit:            remaining,
			FinalText:          remaining,
			LookupReading:      remaining,
			CanConvert:         true,
			PreeditCursorBytes: len(remaining),
		}
		// Keep raw proportional to remaining tail (clear raw so revert restores
		// kana rather than already-committed prefix).
		s.raw = s.raw[:0]
		s.caret = 0
		s.clauseRunes = 0
		s.clauseTail = ""
		s.candidates = s.decodeReadingLocked(remaining, false)
		if len(s.candidates) > 0 {
			s.phase = PhaseConverted
			s.selected = 0
		} else {
			s.clearCompositionLocked()
		}
		s.hint = ""
		s.touchLocked()
		if committed == "" {
			return KeyResult{Handled: true}
		}
		return KeyResult{Handled: true, Done: true, Committed: committed}
	}

	return s.commitTextLocked(committed)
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
	s.clauseRunes = 0
	s.clauseTail = ""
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
	if len(s.raw) == 0 {
		// Partial clause tail has no backing raw ASCII left; cancel cleanly.
		s.clearCompositionLocked()
		s.touchLocked()
		return
	}
	if s.clauseRunes > 0 {
		// Restore full-sentence candidates from raw composition.
		s.clauseRunes = 0
		s.clauseTail = ""
		if s.composition.CanConvert {
			s.candidates = s.decodeReadingLocked(s.composition.LookupReading, true)
		}
	}
	s.phase = PhaseComposingRaw
	s.hint = ""
	s.selected = 0
	if len(s.candidates) == 0 {
		s.selected = -1
	}
	s.touchLocked()
}

// adjustClauseLocked resizes the active conversion clause by delta runes
// (-1 for Shift+Left, +1 for Shift+Right) in PhaseConverted.
func (s *Session) adjustClauseLocked(delta int) {
	if s.phase != PhaseConverted || s.composition.LookupReading == "" {
		return
	}
	runes := []rune(s.composition.LookupReading)
	total := len(runes)
	if total <= 1 {
		return
	}
	cur := s.clauseRunes
	if cur <= 0 || cur > total {
		cur = total
		// When shrinking from full sentence with multi-segment candidate, snap
		// to the first segment boundary if shorter than total-1.
		if delta < 0 && s.selected >= 0 && s.selected < len(s.candidates) && len(s.candidates[s.selected].Segments) > 1 {
			firstLen := len([]rune(s.candidates[s.selected].Segments[0].Reading))
			if firstLen >= 1 && firstLen < total {
				cur = firstLen + 1 // + delta (-1) below lands on firstLen
			}
		}
	}
	next := cur + delta
	if next < 1 {
		next = 1
	}
	if next >= total {
		if s.clauseRunes == 0 {
			return
		}
		s.clauseRunes = 0
		s.clauseTail = ""
		s.candidates = s.decodeReadingLocked(s.composition.LookupReading, false)
		if len(s.candidates) > 0 {
			s.selected = 0
		} else {
			s.selected = -1
		}
		s.hint = ""
		s.touchLocked()
		return
	}
	if next == s.clauseRunes {
		return
	}
	head := string(runes[:next])
	tail := string(runes[next:])
	cands := s.decodeReadingLocked(head, false)
	if len(cands) == 0 {
		return
	}
	s.clauseRunes = next
	s.clauseTail = tail
	s.candidates = cands
	s.selected = 0
	s.hint = ""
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

// Snapshot returns a consistent deep copy of the visible state, including all
// candidates. For hot UI rendering paths that only display the active page,
// prefer PageSnapshot().
func (s *Session) Snapshot() Snapshot {
	if s == nil {
		return Snapshot{Selected: -1}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked(false)
}

// PageSnapshot returns a consistent snapshot that copies only the candidates on
// the active page (and omits unused Spans), avoiding unnecessary cloning of
// off-page candidates and their segment arrays in C ABI rendering paths.
func (s *Session) PageSnapshot() Snapshot {
	if s == nil {
		return Snapshot{Selected: -1}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked(true)
}

func (s *Session) snapshotLocked(pageOnly bool) Snapshot {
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
		pageOnly:           pageOnly,
	}
	if !pageOnly && len(s.composition.Spans) > 0 {
		snap.Spans = append([]ja.Span(nil), s.composition.Spans...)
	}
	if len(s.candidates) > 0 {
		snap.TotalPages = (len(s.candidates) + s.pageSize - 1) / s.pageSize
	}
	if s.selected >= 0 && s.selected < len(s.candidates) {
		snap.Page = s.selected / s.pageSize
		snap.Highlighted = s.selected % s.pageSize
		if s.phase == PhaseConverted {
			activeSurf := s.candidates[s.selected].Surface
			if s.clauseRunes > 0 && s.clauseTail != "" {
				snap.Preedit = activeSurf + s.clauseTail
				snap.PreeditCursorBytes = len(activeSurf)
				snap.ClauseBoundaryBytes = len(activeSurf)
			} else {
				snap.Preedit = activeSurf
				snap.PreeditCursorBytes = len(activeSurf)
			}
		}
	}
	if len(s.candidates) > 0 {
		if pageOnly {
			start := snap.Page * s.pageSize
			if start >= 0 && start < len(s.candidates) {
				end := start + s.pageSize
				if end > len(s.candidates) {
					end = len(s.candidates)
				}
				snap.Candidates = make([]JapaneseCandidate, end-start)
				for i, c := range s.candidates[start:end] {
					snap.Candidates[i] = cloneCandidate(c)
				}
			}
		} else {
			snap.Candidates = make([]JapaneseCandidate, len(s.candidates))
			for i, c := range s.candidates {
				snap.Candidates[i] = cloneCandidate(c)
			}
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

// Composing reports whether the session currently has active preedit/conversion.
func (s *Session) Composing() bool {
	return s.Phase() != PhaseIdle
}

// Modes returns the current (fullWidth, asciiPunct) toggles without copying
// candidate state.
func (s *Session) Modes() (fullWidth, asciiPunct bool) {
	if s == nil {
		return false, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fullWidth, s.asciiPunct
}

// Hint returns the current status hint string without copying candidate state.
func (s *Session) Hint() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hint
}

// SetPageSize changes only page presentation. It does not rerank or unfreeze
// candidates; the global selection is preserved and page/highlight are
// recomputed from it.
func (s *Session) SetPageSize(pageSize int) error {
	if s == nil {
		return errors.New("japanese: nil session")
	}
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
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.showReading != v {
		s.showReading = v
		s.touchLocked()
	}
}

func (s *Session) SetASCIIPunct(v bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.asciiPunct != v {
		s.asciiPunct = v
		s.touchLocked()
	}
}

func (s *Session) SetFullWidth(v bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fullWidth != v {
		s.fullWidth = v
		s.touchLocked()
	}
}

// SetModes updates full-width and ASCII-punctuation modes atomically under a
// single lock acquisition and increments generation at most once.
func (s *Session) SetModes(fullWidth, asciiPunct bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fullWidth != fullWidth || s.asciiPunct != asciiPunct {
		s.fullWidth = fullWidth
		s.asciiPunct = asciiPunct
		s.touchLocked()
	}
}

// SetPrivate toggles incognito/private mode, which disables UserDict learning
// and user-history candidate boosting without bumping visible UI generation.
func (s *Session) SetPrivate(v bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.private = v
	if v {
		s.prevSurface = ""
	}
}

func extractTrailingJapaneseContext(text string) string {
	text = strings.TrimSpace(text)
	if text == "" || !utf8.ValidString(text) {
		return ""
	}
	runes := []rune(text)
	end := len(runes)
	// Strip trailing sentence punctuation/quotes/brackets.
	for end > 0 && (unicode.IsSpace(runes[end-1]) || unicode.IsPunct(runes[end-1])) {
		end--
	}
	if end == 0 {
		return ""
	}
	start := end
	for start > 0 && end-start < 16 {
		r := runes[start-1]
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsControl(r) {
			break
		}
		start--
	}
	return string(runes[start:end])
}

// SetContext records the immediately preceding text from the focused input
// field to guide contextual bigram ranking and PredictNext. Ignored and
// cleared when Private mode is active.
func (s *Session) SetContext(precedingText string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.private {
		s.prevSurface = ""
		return
	}
	s.prevSurface = extractTrailingJapaneseContext(precedingText)
}

var jaCommonContinuations = map[string][]string{
	"お疲れ様":  {"です", "でした", "でございます"},
	"おつかれ":  {"様です", "様でした"},
	"よろしく":  {"お願いします", "お願いいたします", "どうぞ"},
	"ありがとう": {"ございます", "ございました"},
	"おはよう":  {"ございます"},
	"ご確認":   {"お願いします", "ください", "よろしくお願いいたします"},
	"お願い":   {"します", "いたします", "申し上げます"},
	"お世話":   {"になります", "になっております", "になりました"},
	"申し訳":   {"ございません", "ありません"},
	"失礼":    {"します", "しました", "いたします"},
	"お待たせ":  {"しました", "いたしました"},
	"ご無沙汰":  {"しております"},
	"承知":    {"しました", "いたしました"},
	"了解":    {"しました", "です", "いたしました"},
	"ご対応":   {"ありがとうございます", "お願いします"},
	"ご返信":   {"ありがとうございます", "お待ちしております"},
	"東京":    {"都", "駅", "大学", "タワー"},
	"大阪":    {"府", "市", "駅", "大学"},
	"京都":    {"府", "市", "駅", "大学"},
	"日本":    {"語", "人", "国内", "政府"},
	"人工":    {"知能"},
	"自然":    {"言語処理", "環境", "現象"},
	"機械":    {"学習"},
	"データ":   {"ベース", "セット", "分析"},
	"プル":    {"リクエスト"},
	"コード":   {"レビュー"},
	"テスト":   {"ケース", "コード", "結果"},
}

// PredictNext returns next-word association candidates based on the previous
// committed surface or preceding context. Combines learned UserDict bigrams
// (skipped when Private is active) with common Japanese continuations.
func (s *Session) PredictNext(max int) []JapaneseCandidate {
	if s == nil || max <= 0 {
		return nil
	}
	if max > MaxCandidateLimit {
		max = MaxCandidateLimit
	}
	s.mu.Lock()
	prev := s.prevSurface
	private := s.private
	rt := s.rt
	s.mu.Unlock()
	if prev == "" {
		return nil
	}

	// Try exact previous surface plus trailing suffixes (for compound preceding
	// text such as "昨日東京" -> "東京").
	runes := []rune(prev)
	keys := []string{prev}
	for n := len(runes) - 1; n >= 2 && len(keys) < 5; n-- {
		if len(runes)-n <= 6 {
			keys = append(keys, string(runes[len(runes)-n:]))
		}
	}

	seen := make(map[string]struct{}, max)
	out := make([]JapaneseCandidate, 0, max)

	if !private && rt != nil && rt.userDict != nil {
		for _, k := range keys {
			for _, next := range rt.userDict.PredictNext(k, max) {
				if len(out) >= max {
					return out
				}
				if _, dup := seen[next]; dup {
					continue
				}
				seen[next] = struct{}{}
				out = append(out, JapaneseCandidate{
					Surface:  next,
					Reading:  "",
					HasCost:  false,
					Unlisted: false,
				})
			}
		}
	}

	for _, k := range keys {
		for _, next := range jaCommonContinuations[k] {
			if len(out) >= max {
				return out
			}
			if _, dup := seen[next]; dup {
				continue
			}
			seen[next] = struct{}{}
			out = append(out, JapaneseCandidate{
				Surface:  next,
				Reading:  "",
				HasCost:  false,
				Unlisted: true,
			})
		}
	}
	return out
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

	rawKey := key
	if !ctrl {
		// Isolate numeric keypad operators (KP_Multiply..KP_Equal) so keypad
		// decimal/divide/subtract never rewrite into Japanese punctuation
		// ("。", "・", "ー") or compose romaji.
		if op, ok := xkb.KeypadOperatorASCII(rawKey); ok {
			s.lastDigit = false
			if s.phase == PhaseIdle && s.latinMode != LatinOff {
				if s.latinMode == LatinAddress {
					return KeyResult{}
				}
				s.latinMode = LatinOff
				s.latinLen = 0
				s.touchLocked()
			}
			out := directASCII(uint32(op), s.fullWidth && !s.asciiPunct)
			switch s.phase {
			case PhaseConverted:
				return s.commitCandidateLocked(s.selected, out)
			case PhaseComposingRaw:
				return s.commitTextLocked(s.composition.FinalText + out)
			default:
				return s.commitTextLocked(out)
			}
		}
	}

	key = normalizeKey(rawKey)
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
		if s.latinMode == LatinWord {
			if isASCIIAlnum(key) || key == '-' || key == '_' {
				s.latinLen++
				return KeyResult{}
			}
			if key == keyBackspace {
				if s.latinLen > 0 {
					s.latinLen--
				}
				if s.latinLen == 0 {
					s.latinMode = LatinOff
					s.touchLocked()
				}
				return KeyResult{}
			}
		} else if s.latinMode == LatinAddress {
			if key > ' ' && key <= '~' {
				s.latinLen++
				return KeyResult{}
			}
			if key == keyBackspace {
				if s.latinLen > 0 {
					s.latinLen--
				}
				if s.latinLen == 0 {
					s.latinMode = LatinOff
					s.touchLocked()
				}
				return KeyResult{}
			}
		}
		// Whitespace, navigation, cancellation and non-word characters end the
		// temporary mode, then the key is handled by the idle table.
		s.latinMode = LatinOff
		s.latinLen = 0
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
		s.lastDigit = false
		s.fullWidth = !s.fullWidth
		s.touchLocked()
		return KeyResult{Handled: true}
	}
	prevDigit := s.lastDigit
	s.lastDigit = false

	switch {
	case key == ' ':
		if s.fullWidth {
			return s.commitTextLocked("　")
		}
		return s.commitTextLocked(" ")
	case isASCIIDigit(key):
		if !s.fullWidth {
			s.lastDigit = true
		}
		return s.commitTextLocked(widthDigit(key, s.fullWidth))
	case isJapanesePunctuationKey(key):
		// Preserve ASCII decimal point right after a half-width digit (e.g. 3.14).
		if key == '.' && prevDigit && !s.fullWidth {
			return s.commitTextLocked(".")
		}
		return s.commitTextLocked(punctuationFor(key, s.asciiPunct))
	case key >= 'A' && key <= 'Z':
		s.latinMode = LatinWord
		s.latinLen = 1
		s.touchLocked()
		return KeyResult{}
	case key >= 'a' && key <= 'z':
		s.latinMode = LatinOff
		s.latinLen = 0
		s.raw = append(s.raw[:0], byte(key))
		s.caret = 1
		s.rebuildAfterRawChangeLocked()
		return KeyResult{Handled: true}
	case key == '\'' || key == '-':
		if s.fullWidth && !s.asciiPunct {
			return s.commitTextLocked(asciiToFullWidth(string(rune(key))))
		}
		return KeyResult{}
	case key > ' ' && key <= '~':
		if s.fullWidth && !s.asciiPunct {
			return s.commitTextLocked(asciiToFullWidth(string(rune(key))))
		}
		return KeyResult{}
	default:
		return KeyResult{}
	}
}

func (s *Session) processComposingLocked(key uint32, shift bool) KeyResult {
	// Address triggers are checked before Japanese punctuation conversion so
	// "www.", "https:", "mailto:" and "abc@" commit as original ASCII and enter
	// Address mode.
	if s.caret == len(s.raw) {
		raw := string(s.raw)
		trigger := false
		switch key {
		case '.':
			trigger = raw == "www"
		case ':':
			trigger = xkb.IsAddressScheme(raw)
		case '@':
			trigger = isASCIILetters(raw)
		}
		if trigger {
			committed := raw + string(rune(key))
			s.clearCompositionLocked()
			s.latinMode = LatinAddress
			s.latinLen = len(committed)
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
		return s.commitTextLocked(ja.HiraganaToKatakana(s.composition.FinalText))
	case key == keyF8:
		return s.commitTextLocked(ja.ToHalfWidthKatakana(s.composition.FinalText))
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
				return s.commitCandidateLocked(pageStart+idx, "")
			}
		}
		return s.commitTextLocked(s.composition.FinalText + widthDigit(key, s.fullWidth))
	case isJapanesePunctuationKey(key):
		return s.commitTextLocked(s.composition.FinalText + punctuationFor(key, s.asciiPunct))
	case key > ' ' && key <= '~':
		return s.commitTextLocked(s.composition.FinalText + directASCII(key, s.fullWidth && !s.asciiPunct))
	default:
		return KeyResult{}
	}
}

func (s *Session) processConvertedLocked(key uint32, shift bool) KeyResult {
	switch {
	case key == keyEscape || key == keyBackspace:
		s.revertConversionLocked()
		return KeyResult{Handled: true}
	case shift && key == keyLeft:
		s.adjustClauseLocked(-1)
		return KeyResult{Handled: true}
	case shift && key == keyRight:
		s.adjustClauseLocked(1)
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
		var surface string
		if s.selected >= 0 && s.selected < len(s.candidates) {
			s.recordCandidateLocked(s.candidates[s.selected])
			surface = s.candidates[s.selected].Surface
		}
		if s.clauseRunes > 0 && s.clauseTail != "" {
			surface += s.clauseTail
		}
		s.clearCompositionLocked()
		s.latinMode = LatinOff
		s.latinLen = 0
		s.raw = append(s.raw[:0], byte(key))
		s.caret = 1
		s.rebuildAfterRawChangeLocked()
		return KeyResult{Handled: true, Done: true, Committed: surface}
	case key >= 'A' && key <= 'Z':
		var surface string
		if s.selected >= 0 && s.selected < len(s.candidates) {
			s.recordCandidateLocked(s.candidates[s.selected])
			surface = s.candidates[s.selected].Surface
		}
		if s.clauseRunes > 0 && s.clauseTail != "" {
			surface += s.clauseTail
		}
		committed := surface + string(rune(key))
		s.clearCompositionLocked()
		s.latinMode = LatinWord
		s.latinLen = 1
		s.touchLocked()
		return KeyResult{Handled: true, Done: true, Committed: committed}
	case key == keyReturn:
		if shift {
			return s.commitTextLocked(string(s.raw))
		}
		return s.commitCandidateLocked(s.selected, "")
	case key == keyF6:
		return s.commitTextLocked(s.composition.FinalText)
	case key == keyF7:
		return s.commitTextLocked(ja.HiraganaToKatakana(s.composition.FinalText))
	case key == keyF8:
		return s.commitTextLocked(ja.ToHalfWidthKatakana(s.composition.FinalText))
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
				return s.commitCandidateLocked(pageStart+idx, "")
			}
		}
		return s.commitCandidateLocked(s.selected, widthDigit(key, s.fullWidth))
	case isJapanesePunctuationKey(key):
		return s.commitCandidateLocked(s.selected, punctuationFor(key, s.asciiPunct))
	case key > ' ' && key <= '~':
		return s.commitCandidateLocked(s.selected, directASCII(key, s.fullWidth && !s.asciiPunct))
	default:
		return KeyResult{}
	}
}

// PushKey is the low-level editable API. It never commits and returns false in
// Converted/temporary-English states, for invalid bytes, or once raw is full.
func (s *Session) PushKey(ch byte) bool {
	if s == nil {
		return false
	}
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
	if s == nil {
		return errors.New("japanese: nil session")
	}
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
	s.latinLen = 0
	s.raw = append(s.raw[:0], raw...)
	s.caret = len(raw)
	s.rebuildAfterRawChangeLocked()
	return nil
}

// Backspace mirrors the key-table semantics. In Converted it only undoes the
// conversion; in raw editing it removes the byte before caret; in Idle it is
// not handled.
func (s *Session) Backspace() bool {
	if s == nil {
		return false
	}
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
	if s == nil {
		return ""
	}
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
	if s == nil {
		return KeyResult{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if index < 0 || index >= len(s.candidates) {
		return KeyResult{}
	}
	return s.commitCandidateLocked(index, "")
}

// SelectOnPage commits a zero-based index within the displayed page.
func (s *Session) SelectOnPage(index int) KeyResult {
	if s == nil {
		return KeyResult{}
	}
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
	return s.commitCandidateLocked(global, "")
}

// PageNext freezes a raw preview with candidates if needed, then moves to the
// adjacent page. It never wraps and returns false when already at the page
// boundary (or when no candidates exist).
func (s *Session) PageNext() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pageByAPI(1)
}

func (s *Session) PagePrev() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pageByAPI(-1)
}

func (s *Session) pageByAPI(delta int) bool {
	froze := false
	if s.phase == PhaseComposingRaw {
		if len(s.candidates) == 0 {
			return false
		}
		s.freezeLocked(false)
		froze = true
	}
	if s.phase != PhaseConverted || len(s.candidates) == 0 {
		return false
	}
	moved := s.movePageLocked(delta)
	return froze || moved
}

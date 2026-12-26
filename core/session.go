package imecore

// session.go — 供外层 OS Wrapper 驱动的输入会话状态机。
//
// 典型生命周期：
//   1. 用户逐键输入：PushKey('n') -> PushKey('i') -> ...，外层读取 State() 渲染 Preedit 与当前页候选；
//   2. 分页：PageNext() / PagePrev()；
//   3. 选词：SelectOnPage(0..pageSize-1) 或 Select(globalIdx)
//      - 覆盖全串 → 自动学习整词，返回 {Committed: "你好", Done: true, Handled: true}，会话结束，不再继续联想；
//      - 部分前缀 → 追加到 CommittedPrefix，剩余按键自动携带前词做 bigram 语境重算，返回 Done: false；
//   4. 退格：Backspace() 先删剩余按键，再撤销上一次部分选词，全部为空时返回 false 交由宿主应用处理；
//   5. 原始提交/取消：CommitRaw()（Enter）/ Reset()（Esc）。

import (
	"strings"
	"sync"
	"unicode/utf8"
)

type committedPart struct {
	word    string
	syls    []string
	rawKeys string
	src     int
	vmode   bool
}

// SessionState 是某一时刻的会话快照，可直接映射给 C ABI 与各 OS Wrapper 渲染。
type SessionState struct {
	Composing       bool
	Associating     bool
	RawKeys         string
	CommittedPrefix string
	Preedit         string
	PreeditCursor   int    // UTF-8 byte offset in Preedit
	Highlighted     int    // zero-based index within the current page
	CorrectionHint  string // 辅助提示栏文本（v 模式拆字/笔画提示、v 引导提示或错键纠错提示）
	Page            int
	TotalPages      int
	PageSize        int
	TotalCandidates int
	Candidates      []Candidate // 当前页候选
}

// SelectResult 描述一次选词结果。
type SelectResult struct {
	Handled   bool   // 索引合法并已处理
	Done      bool   // 会话是否完整上屏结束
	Committed string // Done==true 时的最终上屏文本
}

// Session 是单窗口/单输入框的线程安全输入会话。
type Session struct {
	prefs       *Preferences
	mu          sync.Mutex
	engine      *Engine
	rawKeys     string
	caret       int // byte offset within rawKeys
	highlight   int
	asciiPunct  bool
	fullWidth   bool
	traditional bool
	private     bool
	singleQuote bool
	doubleQuote bool
	lastDigit   bool
	latin       latinMode
	latinLen    int
	committed   []committedPart
	cands       []Candidate
	page        int
	pageSize    int
	appID       string
	preceding   string
	associating bool
	assocQuiet  bool
	assocPrev   string
	assocPrev2  string
}

func (s *Session) vmodeWildcardAllowedLocked() bool {
	return s.engine != nil &&
		!s.engine.Config().DisableVMode &&
		len(s.committed) == 0 &&
		len(s.rawKeys) >= 1 &&
		s.rawKeys[0] == 'v' &&
		s.caret > 0
}

// PushKey 接收单个 ASCII 拼音按键（a-z/A-Z/'，及 v 模式下的 ? 单笔画通配符）。非拼音键返回 false 交由外层 Wrapper 路由。
func (s *Session) PushKey(ch byte) bool {
	if s == nil {
		return false
	}
	if ch >= 'A' && ch <= 'Z' {
		ch = ch - 'A' + 'a'
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ch == '?' {
		if !s.vmodeWildcardAllowedLocked() {
			return false
		}
		return s.pushKeyLocked(ch)
	}
	if !((ch >= 'a' && ch <= 'z') || ch == '\'') {
		return false
	}
	return s.pushKeyLocked(ch)
}

func (s *Session) pushKeyLocked(ch byte) bool {
	if ch == '\'' && s.caret == 0 {
		return false
	}
	if ch == '?' && !s.vmodeWildcardAllowedLocked() {
		return false
	}
	if len(s.rawKeys) >= 128 {
		return true
	}
	s.associating = false
	s.assocQuiet = false
	s.rawKeys = s.rawKeys[:s.caret] + string(ch) + s.rawKeys[s.caret:]
	s.caret++
	s.refreshLocked()
	return true
}

// SetInput 直接设置当前未提交按键串（适用于批量重算或单次查询场景）。
func (s *Session) SetInput(keys string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.latin = latinOff
	s.latinLen = 0
	s.committed = nil
	s.associating = false
	s.assocQuiet = false
	s.assocPrev = ""
	s.assocPrev2 = ""
	if s.engine != nil && isVModeTrigger(keys, s.engine.Config()) {
		s.rawKeys = normalizeVModeInput(keys)
	} else {
		s.rawKeys = normalizeKeys(keys)
	}
	s.caret = len(s.rawKeys)
	s.refreshLocked()
}

// Backspace 删除一个按键，或在剩余按键为空时回退上一次部分选词；会话本身为空时返回 false。
func (s *Session) Backspace() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.backspaceLocked()
}

func (s *Session) backspaceLocked() bool {
	if s.associating {
		s.clearLocked()
		return true
	}
	if s.caret > 0 {
		_, width := utf8.DecodeLastRuneInString(s.rawKeys[:s.caret])
		s.rawKeys = s.rawKeys[:s.caret-width] + s.rawKeys[s.caret:]
		s.caret -= width
		s.refreshLocked()
		return true
	}
	if len(s.committed) > 0 {
		last := s.committed[len(s.committed)-1]
		s.committed = s.committed[:len(s.committed)-1]
		s.rawKeys = last.rawKeys + s.rawKeys
		s.caret = len(last.rawKeys)
		s.refreshLocked()
		return true
	}
	return false
}

// Reset 清空会话（不提交文本，对应 Esc）。
func (s *Session) Reset() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Focus can return to the very same app and text. Forget the previous
	// context so the next SetContext can rebuild the idle candidates.
	s.appID, s.preceding = "", ""
	s.singleQuote, s.doubleQuote, s.lastDigit = false, false, false
	s.latin = latinOff
	s.latinLen = 0
	s.clearLocked()
	s.assocQuiet = false
}

// Finish or cancel without letting a host text echo immediately reopen the list.
func (s *Session) clearLocked() {
	s.rawKeys = ""
	s.caret = 0
	s.committed = nil
	s.cands = nil
	s.page, s.highlight = 0, 0
	s.associating = false
	s.assocQuiet = true
	s.assocPrev = ""
	s.assocPrev2 = ""
}

// CommitRaw 原始提交当前已选前缀 + 未提交按键并清空会话（对应 Enter）。
func (s *Session) CommitRaw() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.commitRawLocked()
}

func (s *Session) commitRawLocked() string {
	out := s.committedDisplayPrefixLocked() + s.rawKeys
	s.clearLocked()
	s.preceding = ""
	return out
}

// SelectOnPage 选择当前页第 indexInPage（0-based）条候选。
func (s *Session) SelectOnPage(indexInPage int) SelectResult {
	if s == nil || indexInPage < 0 {
		return SelectResult{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if indexInPage >= s.pageSize {
		return SelectResult{}
	}
	return s.selectLocked(s.page*s.pageSize + indexInPage)
}

// Select 按全局索引（0-based）选择候选。
func (s *Session) Select(globalIndex int) SelectResult {
	if s == nil {
		return SelectResult{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.selectLocked(globalIndex)
}

func (s *Session) selectLocked(idx int) SelectResult {
	if idx < 0 || idx >= len(s.cands) {
		return SelectResult{}
	}
	if s.associating {
		chosen := s.cands[idx]
		if s.engine != nil && chosen.Word != "" {
			if syls := strings.Fields(chosen.Pinyin); len(syls) > 0 {
				s.learnLocked(s.assocPrev, chosen.Word, syls)
			}
		}
		s.assocPrev2 = s.assocPrev
		s.assocPrev = chosen.Word
		if s.preceding == "" {
			s.preceding = chosen.Word
		} else if !strings.HasSuffix(s.preceding, chosen.Word) {
			s.preceding += chosen.Word
		}
		s.refreshAssocLocked()
		return SelectResult{Handled: true, Done: true, Committed: s.display(chosen.Word)}
	}
	chosen := s.cands[idx]
	consumed := chosen.ConsumedChars
	if chosen.Full || consumed <= 0 || consumed > len(s.rawKeys) {
		consumed = len(s.rawKeys)
	}
	consumedRaw := s.rawKeys[:consumed]
	rest := strings.TrimLeft(s.rawKeys[consumed:], "' \t")

	syls := strings.Fields(chosen.Pinyin)
	s.committed = append(s.committed, committedPart{
		word:    chosen.Word,
		syls:    syls,
		rawKeys: consumedRaw,
		src:     chosen.Src,
		vmode:   chosen.IsVMode(),
	})
	s.rawKeys = rest
	s.caret = len(rest)

	if s.rawKeys == "" {
		var wordBuf strings.Builder
		var dispBuf strings.Builder
		var allSyls []string
		hasRaw := false
		for _, p := range s.committed {
			wordBuf.WriteString(p.word)
			if p.vmode {
				dispBuf.WriteString(p.word)
			} else {
				dispBuf.WriteString(s.display(p.word))
			}
			allSyls = append(allSyls, p.syls...)
			if p.src == SourceRaw {
				hasRaw = true
			}
		}
		finalWord := wordBuf.String()
		committedText := dispBuf.String()
		lastWord := finalWord
		if len(s.committed) > 0 {
			lastWord = s.committed[len(s.committed)-1].word
		}
		if s.engine != nil && finalWord != "" && len(allSyls) > 0 && !hasRaw {
			_, prev := s.engine.ContextWords(s.preceding)
			s.learnLocked(prev, finalWord, allSyls)
		}
		s.clearLocked()
		if s.preceding == "" {
			s.preceding = lastWord
		} else if !strings.HasSuffix(s.preceding, finalWord) {
			s.preceding += finalWord
		}
		return SelectResult{Handled: true, Done: true, Committed: committedText}
	}

	s.refreshLocked()
	return SelectResult{Handled: true, Done: false}
}

// PageNext 翻到下一页，已到末页时返回 false。
func (s *Session) PageNext() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pageLocked(1)
}

func (s *Session) pageLocked(delta int) bool {
	page := s.page + delta
	if page < 0 || page >= s.totalPagesLocked() {
		return false
	}
	s.page, s.highlight = page, 0
	return true
}

// PagePrev 翻到上一页，已在首页时返回 false。
func (s *Session) PagePrev() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pageLocked(-1)
}

// SetPageSize 动态调整会话分页大小（1..20）。
func (s *Session) SetPageSize(n int) {
	if s == nil {
		return
	}
	if n < 1 {
		n = 1
	}
	if n > 20 {
		n = 20
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pageSize = n
	s.highlight = 0
	tp := s.totalPagesLocked()
	if tp == 0 {
		s.page = 0
	} else if s.page >= tp {
		s.page = tp - 1
	}
}

// SetContext 接收外层服务注入的宿主应用标识与光标前文。
// precedingText 是光标前的原文；core 负责切词，不读取窗口、应用目录或网络。
// 外层读不到前文时传空串，会话退回本轮已选词或无上下文路径。
func (s *Session) SetContext(appID, precedingText string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A separator or an empty field ends the active clause. Never reuse
	// the tail from a different position in the document.
	if last, _ := utf8.DecodeLastRuneInString(precedingText); isContextBreak(last) {
		precedingText = ""
	}
	precedingText = s.convertScript(precedingText, traditionalToSimplified)
	// Wrappers re-inject host context on every key. An unchanged context must
	// keep the current candidate page so paging and later-page selection work.
	if s.appID == appID && s.preceding == precedingText {
		return
	}
	s.appID = appID
	s.preceding = precedingText
	if s.rawKeys != "" || len(s.committed) > 0 {
		s.refreshLocked()
		return
	}
	// A finished commit stays quiet. Wrappers re-inject the new preceding
	// text after commit, and that must not reopen association.
	if s.assocQuiet {
		return
	}
	s.assocPrev2, s.assocPrev = s.engine.ContextWords(s.preceding)
	s.refreshAssocLocked()
}

// AllCandidates 返回当前会话全部候选的副本。
func (s *Session) AllCandidates() []Candidate {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.displayCandidatesLocked(s.cands)
}

func (s *Session) displayCandidatesLocked(cands []Candidate) []Candidate {
	out := make([]Candidate, len(cands))
	copy(out, cands)
	for i := range out {
		// v 模式按具体字形拆字或按笔画查字（目标本身可能就是简体“云/赟”或繁体“雲/贇”），保留精确命中字形不做 s2t 改写。
		if !out[i].IsVMode() {
			out[i].Word = s.display(out[i].Word)
		}
	}
	return out
}

// State 返回当前会话状态快照（含当前页候选与格式化 Preedit）。
func (s *Session) State() SessionState {
	if s == nil {
		return SessionState{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prefix := s.committedDisplayPrefixLocked()
	tp := s.totalPagesLocked()
	var pageCands []Candidate
	if len(s.cands) > 0 {
		start := s.page * s.pageSize
		if start < len(s.cands) {
			end := start + s.pageSize
			if end > len(s.cands) {
				end = len(s.cands)
			}
			pageCands = s.displayCandidatesLocked(s.cands[start:end])
		}
	}
	preedit := s.formatPreeditLocked(prefix)
	// Skip display-only separators when mapping the raw caret. Explicit
	// apostrophes are part of rawKeys and remain editable.
	cursor := len(prefix) + s.caret
	if len(preedit) > len(prefix)+len(s.rawKeys) {
		for i := len(prefix); i < cursor; i++ {
			if preedit[i] == '\'' {
				cursor++
			}
		}
	}
	var hint string
	if !s.associating {
		if len(s.committed) == 0 && s.rawKeys == "v" && s.engine != nil && !s.engine.Config().DisableVMode && s.engine.HasRadicalDict() {
			hint = vmodeBareGuideHint
		} else if s.highlight >= 0 && s.highlight < len(pageCands) {
			hint = pageCands[s.highlight].AuxHint()
		}
	}
	return SessionState{
		PreeditCursor:   cursor,
		Highlighted:     s.highlight,
		CorrectionHint:  hint,
		Composing:       len(s.rawKeys) > 0 || len(s.committed) > 0 || s.associating,
		Associating:     s.associating,
		RawKeys:         s.rawKeys,
		CommittedPrefix: prefix,
		Preedit:         preedit,
		Page:            s.page,
		TotalPages:      tp,
		PageSize:        s.pageSize,
		TotalCandidates: len(s.cands),
		Candidates:      pageCands,
	}
}

func (s *Session) refreshLocked() {
	s.page, s.highlight = 0, 0
	if s.associating {
		s.refreshAssocLocked()
		return
	}
	if s.rawKeys == "" || s.engine == nil {
		s.cands = nil
		return
	}
	prevWord := s.convertContextLocked()
	s.cands = s.engine.ConvertWithContext(s.rawKeys, prevWord)
	if s.prefs != nil && s.prefs.LongPinyinFirst && !(len(s.cands) > 0 && s.cands[0].IsVMode()) {
		preferLongPinyin(s.cands)
	}
}

func (s *Session) refreshAssocLocked() {
	s.page, s.highlight = 0, 0
	s.associating = false
	s.cands = nil
	if s.engine == nil || s.assocPrev == "" {
		return
	}
	cands := s.engine.AssociateWithContext(s.assocPrev2, s.assocPrev)
	if len(cands) == 0 {
		return
	}
	s.cands = cands
	s.associating = true
}

func (s *Session) convertContextLocked() string {
	if len(s.committed) > 0 {
		return s.preceding + s.committedPrefixLocked()
	}
	return s.preceding
}

func (s *Session) committedPrefixLocked() string {
	if len(s.committed) == 0 {
		return ""
	}
	var b strings.Builder
	for _, p := range s.committed {
		b.WriteString(p.word)
	}
	return b.String()
}

func (s *Session) committedDisplayPrefixLocked() string {
	if len(s.committed) == 0 {
		return ""
	}
	var b strings.Builder
	for _, p := range s.committed {
		if p.vmode {
			b.WriteString(p.word)
		} else {
			b.WriteString(s.display(p.word))
		}
	}
	return b.String()
}

func (s *Session) formatPreeditLocked(prefix string) string {
	if s.rawKeys == "" || strings.Contains(s.rawKeys, "'") {
		return prefix + s.rawKeys
	}
	// 用首选候选的音节划分或最佳精确切分把未提交按键格式化为带分隔符的 Preedit（如 ni'hao）。
	rem := s.rawKeys
	if len(s.cands) > 0 && s.cands[0].Full && s.cands[0].Aligned && s.cands[0].Pinyin != "" {
		rem = strings.ReplaceAll(s.cands[0].Pinyin, " ", "'")
	} else if segs := SegmentSyllables(s.rawKeys, false); len(segs) > 0 {
		rem = strings.Join(segs[0].Syls, "'")
	}
	// Keep abbreviations and mistyped keys editable as entered. Only
	// display automatic separators when every original key still matches.
	if strings.ReplaceAll(rem, "'", "") != s.rawKeys {
		rem = s.rawKeys
	}
	return prefix + rem
}

func (s *Session) totalPagesLocked() int {
	if len(s.cands) == 0 || s.pageSize <= 0 {
		return 0
	}
	return (len(s.cands) + s.pageSize - 1) / s.pageSize
}

// CandidatePinned reports the pin for the displayed reading on the current page.
func (s *Session) CandidatePinned(index int) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.page*s.pageSize + index
	if s.engine == nil || index < 0 || index >= s.pageSize || i >= len(s.cands) {
		return false
	}
	c := s.cands[i]
	return s.engine.UserDict().IsPinned(c.Word, strings.Fields(c.Pinyin))
}

// CandidateCorrected reports whether the zero-based candidate on the current page is a correction.
func (s *Session) CandidateCorrected(index int) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.page*s.pageSize + index
	if s.associating || index < 0 || index >= s.pageSize || i >= len(s.cands) {
		return false
	}
	return s.cands[i].correction
}

// CandidateReading returns the tone-marked reading annotation (e.g. "yàn") for a v-mode candidate on the current page, or "".
func (s *Session) CandidateReading(index int) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.page*s.pageSize + index
	if s.associating || index < 0 || index >= s.pageSize || i >= len(s.cands) {
		return ""
	}
	return s.cands[i].ReadingAnnotation
}

// SetAppID updates the host application identifier while preserving any
// session-tracked preceding words when the host cannot report surrounding text.
func (s *Session) SetAppID(appID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.appID = appID
	s.mu.Unlock()
}

// Modes returns the current session runtime toggles for width, ASCII punctuation, and Traditional output.
func (s *Session) Modes() (fullWidth, asciiPunct, traditional bool) {
	if s == nil {
		return false, false, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fullWidth, s.asciiPunct, s.traditional
}

// SetModes updates the session runtime toggles for width, ASCII punctuation, and Traditional output.
func (s *Session) SetModes(fullWidth, asciiPunct, traditional bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fullWidth = fullWidth
	if fullWidth {
		s.latin = latinOff
		s.latinLen = 0
	}
	if s.asciiPunct != asciiPunct {
		s.asciiPunct = asciiPunct
		s.singleQuote, s.doubleQuote = false, false
	}
	s.traditional = traditional
}

// SetPrivate toggles incognito/private mode; when enabled, selections are not recorded in UserDict.
func (s *Session) SetPrivate(private bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.private = private
	s.mu.Unlock()
}

// IsPrivate reports whether incognito/private mode is active on this session.
func (s *Session) IsPrivate() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.private
}

type UserWordAction int

const (
	PinWord UserWordAction = iota
	UnpinWord
	ForgetWord
)

// EditUserWord edits a zero-based, page-relative candidate without committing it.
func (s *Session) EditUserWord(index int, action UserWordAction) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.editUserWordLocked(index, action)
}

func (s *Session) editUserWordLocked(index int, action UserWordAction) bool {
	i := s.page*s.pageSize + index
	if s.engine == nil || s.associating || index < 0 || index >= s.pageSize || i >= len(s.cands) {
		return false
	}
	c := s.cands[i]
	if c.Src == SourceRaw || !c.Full {
		return false
	}
	u := s.engine.UserDict()
	syls := strings.Fields(c.Pinyin)
	var changed bool
	switch action {
	case PinWord, UnpinWord:
		changed = u.SetPinned(c.Word, syls, action == PinWord)
	case ForgetWord:
		changed = u.Delete(c.Word, syls)
	}
	if changed {
		s.refreshLocked()
	}
	return changed
}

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
)

type committedPart struct {
	word    string
	syls    []string
	rawKeys string
	src     int
}

// SessionState 是某一时刻的会话快照，可直接映射给 C ABI 与各 OS Wrapper 渲染。
type SessionState struct {
	Composing       bool
	Associating     bool
	RawKeys         string
	CommittedPrefix string
	Preedit         string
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
	mu          sync.Mutex
	engine      *Engine
	rawKeys     string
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

// PushKey 接收单个 ASCII 拼音按键（a-z/A-Z/'）。非拼音键返回 false 交由外层 Wrapper 路由。
func (s *Session) PushKey(ch byte) bool {
	if s == nil {
		return false
	}
	if ch >= 'A' && ch <= 'Z' {
		ch = ch - 'A' + 'a'
	}
	if !((ch >= 'a' && ch <= 'z') || ch == '\'') {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ch == '\'' && len(s.rawKeys) == 0 {
		return false
	}
	if len(s.rawKeys) >= 128 {
		return true
	}
	s.associating = false
	s.assocQuiet = false
	s.rawKeys += string(ch)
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
	s.committed = nil
	s.associating = false
	s.assocQuiet = false
	s.assocPrev = ""
	s.assocPrev2 = ""
	s.rawKeys = normalizeKeys(keys)
	s.refreshLocked()
}

// Backspace 删除一个按键，或在剩余按键为空时回退上一次部分选词；会话本身为空时返回 false。
func (s *Session) Backspace() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.associating {
		s.associating = false
		s.assocQuiet = true
		s.assocPrev = ""
		s.assocPrev2 = ""
		s.cands = nil
		s.page = 0
		return true
	}
	if len(s.rawKeys) > 0 {
		s.rawKeys = s.rawKeys[:len(s.rawKeys)-1]
		s.refreshLocked()
		return true
	}
	if len(s.committed) > 0 {
		last := s.committed[len(s.committed)-1]
		s.committed = s.committed[:len(s.committed)-1]
		s.rawKeys = last.rawKeys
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
	s.rawKeys = ""
	s.committed = nil
	s.cands = nil
	s.page = 0
	s.associating = false
	s.assocQuiet = false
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
	if s.associating {
		s.associating = false
		s.assocQuiet = true
		s.assocPrev = ""
		s.assocPrev2 = ""
		s.cands = nil
		s.page = 0
		return ""
	}
	out := s.committedPrefixLocked() + s.rawKeys
	s.rawKeys = ""
	s.committed = nil
	s.cands = nil
	s.page = 0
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
				s.engine.Learn(chosen.Word, syls)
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
		return SelectResult{Handled: true, Done: true, Committed: chosen.Word}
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
	})
	s.rawKeys = rest

	if s.rawKeys == "" {
		var wordBuf strings.Builder
		var allSyls []string
		hasRaw := false
		for _, p := range s.committed {
			wordBuf.WriteString(p.word)
			allSyls = append(allSyls, p.syls...)
			if p.src == SourceRaw {
				hasRaw = true
			}
		}
		finalWord := wordBuf.String()
		lastWord := finalWord
		if len(s.committed) > 0 {
			lastWord = s.committed[len(s.committed)-1].word
		}
		if s.engine != nil && finalWord != "" && len(allSyls) > 0 && !hasRaw {
			s.engine.Learn(finalWord, allSyls)
		}
		s.committed = nil
		s.cands = nil
		s.page = 0
		s.associating = false
		s.assocQuiet = true
		s.assocPrev = ""
		s.assocPrev2 = ""
		if s.preceding == "" {
			s.preceding = lastWord
		} else if !strings.HasSuffix(s.preceding, finalWord) {
			s.preceding += finalWord
		}
		return SelectResult{Handled: true, Done: true, Committed: finalWord}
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
	tp := s.totalPagesLocked()
	if s.page+1 >= tp {
		return false
	}
	s.page++
	return true
}

// PagePrev 翻到上一页，已在首页时返回 false。
func (s *Session) PagePrev() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.page <= 0 {
		return false
	}
	s.page--
	return true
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
	precedingText = strings.TrimSpace(precedingText)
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
	if s.associating || s.preceding != "" {
		s.assocPrev2, s.assocPrev = s.assocContextLocked()
		s.refreshAssocLocked()
	}
}

// AllCandidates 返回当前会话全部候选的副本。
func (s *Session) AllCandidates() []Candidate {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Candidate, len(s.cands))
	copy(out, s.cands)
	return out
}

// State 返回当前会话状态快照（含当前页候选与格式化 Preedit）。
func (s *Session) State() SessionState {
	if s == nil {
		return SessionState{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prefix := s.committedPrefixLocked()
	tp := s.totalPagesLocked()
	var pageCands []Candidate
	if len(s.cands) > 0 {
		start := s.page * s.pageSize
		if start < len(s.cands) {
			end := start + s.pageSize
			if end > len(s.cands) {
				end = len(s.cands)
			}
			pageCands = make([]Candidate, end-start)
			copy(pageCands, s.cands[start:end])
		}
	}
	return SessionState{
		Composing:       len(s.rawKeys) > 0 || len(s.committed) > 0 || s.associating,
		Associating:     s.associating,
		RawKeys:         s.rawKeys,
		CommittedPrefix: prefix,
		Preedit:         s.formatPreeditLocked(prefix),
		Page:            s.page,
		TotalPages:      tp,
		PageSize:        s.pageSize,
		TotalCandidates: len(s.cands),
		Candidates:      pageCands,
	}
}

func (s *Session) refreshLocked() {
	s.page = 0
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
}

func (s *Session) refreshAssocLocked() {
	s.page = 0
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

func (s *Session) assocContextLocked() (prev2, prev1 string) {
	if len(s.committed) > 0 {
		prev1 = s.committed[len(s.committed)-1].word
		if len(s.committed) >= 2 {
			prev2 = s.committed[len(s.committed)-2].word
			return prev2, prev1
		}
		if s.engine != nil {
			prev2, _ = s.engine.ContextWords(s.preceding)
		}
		return prev2, prev1
	}
	if s.engine != nil && s.preceding != "" {
		return s.engine.ContextWords(s.preceding)
	}
	return s.assocPrev2, s.assocPrev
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

func (s *Session) formatPreeditLocked(prefix string) string {
	if s.rawKeys == "" {
		return prefix
	}
	// 用首选候选的音节划分或最佳精确切分把未提交按键格式化为带分隔符的 Preedit（如 ni'hao）。
	rem := s.rawKeys
	if len(s.cands) > 0 && s.cands[0].Full && s.cands[0].Aligned && s.cands[0].Pinyin != "" {
		rem = strings.ReplaceAll(s.cands[0].Pinyin, " ", "'")
	} else if segs := SegmentSyllables(s.rawKeys, false); len(segs) > 0 {
		rem = strings.Join(segs[0].Syls, "'")
	}
	if prefix == "" {
		return rem
	}
	return prefix + rem
}

func (s *Session) totalPagesLocked() int {
	if len(s.cands) == 0 || s.pageSize <= 0 {
		return 0
	}
	return (len(s.cands) + s.pageSize - 1) / s.pageSize
}

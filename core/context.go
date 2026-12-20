package imecore

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ContextWords 把外层送入的光标前文切成上一词和再上一词。
// 前文由宿主或外层服务提供；core 只做本地词典切分，不读取窗口或网络。
func (d *Dict) ContextWords(text string) (prev2, prev1 string) {
	clause := trailingContextClause(text)
	if clause == "" {
		return "", ""
	}
	parts := d.segmentContextClause(clause)
	if len(parts) == 0 {
		return "", ""
	}
	prev1 = parts[len(parts)-1]
	if len(parts) >= 2 {
		prev2 = parts[len(parts)-2]
	}
	return prev2, prev1
}

// ContextWords 使用当前引擎词典切分光标前文。
func (e *Engine) ContextWords(text string) (prev2, prev1 string) {
	if e == nil {
		return "", ""
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.dict == nil {
		return "", trailingContextClause(text)
	}
	return e.dict.ContextWords(text)
}

func resolveConvertContext(dict *Dict, prevWord string) (prev1 string, contextLen int) {
	clause := trailingContextClause(prevWord)
	contextLen = utf8.RuneCountInString(clause)
	if dict == nil {
		return clause, contextLen
	}
	_, prev1 = dict.ContextWords(clause)
	if prev1 == "" {
		prev1 = clause
	}
	return prev1, contextLen
}

func trailingContextClause(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	rs := []rune(text)
	end := len(rs)
	for end > 0 && isContextBreak(rs[end-1]) {
		end--
	}
	start := end
	for start > 0 && !isContextBreak(rs[start-1]) {
		start--
	}
	return string(rs[start:end])
}

func isContextBreak(r rune) bool {
	if r <= 32 || unicode.IsSpace(r) {
		return true
	}
	switch r {
	case '，', '。', '！', '？', '；', '：', '、', ',', '.', '!', '?', ';', ':',
		'“', '”', '‘', '’', '"', '\'', '（', '）', '(', ')', '【', '】', '[', ']',
		'《', '》', '<', '>', '…', '—', '-', '～', '~':
		return true
	}
	return false
}

func (d *Dict) segmentContextClause(text string) []string {
	rs := []rune(text)
	if len(rs) == 0 {
		return nil
	}
	var out []string
	i := 0
	for i < len(rs) {
		matched := ""
		if i+2 <= len(rs) && d.hasContextWord(string(rs[i:i+2])) {
			matched = string(rs[i : i+2])
		} else {
			for _, n := range []int{3, 4, 1} {
				if i+n > len(rs) {
					continue
				}
				piece := string(rs[i : i+n])
				if n == 1 || d.hasContextWord(piece) {
					matched = piece
					break
				}
			}
		}
		if matched == "" {
			matched = string(rs[i])
		}
		out = append(out, matched)
		i += len([]rune(matched))
	}
	return out
}

func (d *Dict) hasContextWord(word string) bool {
	if d == nil || word == "" {
		return false
	}
	if _, ok := d.LookupWord(word); ok {
		return true
	}
	if d.bigram != nil {
		if id, ok := d.bigram.WordID(word); ok && id > 0 {
			return true
		}
	}
	return false
}

// stabilizeContextCandidates 用无前文首选稳住头部，再按前词 bigram 调整其余候选。
// 确认写入前文后，shi/de/wo 这类单音节查询仍保持无前文首选；尾部才按搭配重排。
func stabilizeContextCandidates(base, ctx []Candidate, prev1 string, dict *Dict) []Candidate {
	if prev1 == "" || len(base) == 0 {
		return ctx
	}
	pinned := base[0]
	seen := map[string]bool{pinned.Word: true}
	rest := make([]Candidate, 0, len(ctx)+len(base))
	add := func(c Candidate) {
		if c.Word == "" || seen[c.Word] {
			return
		}
		seen[c.Word] = true
		rest = append(rest, c)
	}
	for _, c := range ctx {
		add(c)
	}
	for _, c := range base {
		add(c)
	}

	fallback := DefaultBigramCost
	var bg *Bigram
	if dict != nil {
		bg = dict.bigram
	}
	if bg != nil {
		fallback = bg.fallbackCost()
	}
	type scored struct {
		c    Candidate
		cost float64
		hit  bool
	}
	ranked := make([]scored, len(rest))
	for i, c := range rest {
		cost := fallback
		hit := false
		if bg != nil {
			cost = bg.BigramCost(prev1, c.Word)
			hit = cost < fallback
		}
		ranked[i] = scored{c: c, cost: cost, hit: hit}
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].hit != ranked[j].hit {
			return ranked[i].hit
		}
		if ranked[i].hit && ranked[i].cost != ranked[j].cost {
			return ranked[i].cost < ranked[j].cost
		}
		return false
	})

	out := make([]Candidate, 0, 1+len(ranked))
	out = append(out, pinned)
	for _, item := range ranked {
		if item.hit {
			out = append(out, item.c)
		}
	}
	for _, item := range ranked {
		if !item.hit {
			out = append(out, item.c)
		}
	}
	limit := len(ctx)
	if len(base) > limit {
		limit = len(base)
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

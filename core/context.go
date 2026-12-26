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

// contextBigramCost 查找 (prev1→word) 的搭配代价（含 3+ 字复合词 2 字前缀/后缀回退）。
func contextBigramCost(dict *Dict, prev1, word string, fallback float64) (float64, bool) {
	if dict == nil || prev1 == "" || word == "" || dict.bigram == nil {
		return fallback, false
	}
	bg := dict.bigram
	prevID, _ := bg.WordID(prev1)
	curID, _ := bg.WordID(word)
	c, ok := findBigramWithBackoff(bg, prevID, prev1, curID, word, fallback)
	if !ok || c >= fallback {
		return fallback, false
	}
	return c, true
}

func hasContextBigramHit(dict *Dict, prev1, word string) bool {
	fb := DefaultBigramCost
	if dict != nil && dict.bigram != nil {
		fb = dict.bigram.fallbackCost()
	}
	if _, ok := contextBigramCost(dict, prev1, word, fb); ok {
		return true
	}
	if dict != nil && prev1 != "" && word != "" {
		if ent, ok := dict.LookupWord(prev1 + word); ok && (ent.RawCost == 0 || ent.RawCost <= 1450) {
			return true
		}
	}
	return false
}

// stabilizeContextCandidates 保持旧签名兼容（默认保守配置）。
func stabilizeContextCandidates(base, ctx []Candidate, prev1 string, dict *Dict) []Candidate {
	return stabilizeContextCandidatesWithConfig(base, ctx, "", prev1, dict, DefaultConfig())
}

// stabilizeContextCandidatesWithConfig 用无前文首选稳住单音节虚词头部，同时在多音节同音词
// 或 PreferCorrection 高置信纠错获得明确前词搭配支撑时，允许上下文首选胜出。
func stabilizeContextCandidatesWithConfig(base, ctx []Candidate, normKeys, prev1 string, dict *Dict, cfg Config) []Candidate {
	if prev1 == "" || len(base) == 0 {
		return ctx
	}
	fallback := DefaultBigramCost
	if dict != nil && dict.bigram != nil {
		fallback = dict.bigram.fallbackCost()
	}

	singleSyl := normKeys != "" && isSingleSyllableInput(normKeys, cfg)
	pinned := base[0]
	if !singleSyl && len(ctx) > 0 && ctx[0].Word != "" && ctx[0].Word != base[0].Word && utf8.RuneCountInString(ctx[0].Word) >= 2 {
		ctxCost, ctxHit := contextBigramCost(dict, prev1, ctx[0].Word, fallback)
		baseCost, baseHit := contextBigramCost(dict, prev1, base[0].Word, fallback)
		joinedOK := false
		if dict != nil {
			if jEnt, ok := dict.LookupWord(prev1 + ctx[0].Word); ok && (jEnt.RawCost == 0 || jEnt.RawCost <= 1400) {
				_, baseJoined := dict.LookupWord(prev1 + base[0].Word)
				joinedOK = !baseJoined
			}
		}
		if ctx[0].correction {
			// PreferCorrection 开启且前词搭配明确支撑该多字纠错（优于无前文首选至少 120 代价分）时，保留 ctx[0] 首选。
			if cfg.PreferCorrection && (joinedOK || (ctxHit && (!baseHit || baseCost-ctxCost >= 120))) {
				pinned = ctx[0]
			}
		} else if ctx[0].Full && ctx[0].Aligned {
			// >=2 音节正常同音词：前词形成已收录复合词（如 数据恢复/公司人事）或强搭配显著优于无前文首选时放行。
			if joinedOK || (ctxHit && ctxCost <= 240 && (!baseHit || baseCost-ctxCost >= 140)) {
				pinned = ctx[0]
			}
		}
	}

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

	type scored struct {
		c    Candidate
		cost float64
		hit  bool
	}
	ranked := make([]scored, len(rest))
	for i, c := range rest {
		cost, hit := contextBigramCost(dict, prev1, c.Word, fallback)
		if !hit && dict != nil {
			if jEnt, ok := dict.LookupWord(prev1 + c.Word); ok && (jEnt.RawCost == 0 || jEnt.RawCost <= 1450) {
				cost = min(fallback-40, jEnt.RawCost*0.25)
				hit = true
			}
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

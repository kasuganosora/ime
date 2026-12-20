package imecore

// segment.go — 音节全切分、模糊音与纠错展开，以及尾部前缀切分。

import (
	"strings"
	"unicode"
)

var (
	sylSet        map[string]bool
	sylPrefix     map[string]bool // 任意音节的前缀（含完整音节）
	sylExtends    map[string]bool // 自身是音节，且还是更长音节的真前缀（ha → hao）
	fuzzyAlts1Map map[string][]fuzzyAlt
	fuzzyAlts2Map map[string][]fuzzyAlt
	fuzzyOfMap    map[string][]string
)

func init() {
	sylSet = make(map[string]bool, len(baseSyllables))
	sylPrefix = make(map[string]bool)
	sylExtends = make(map[string]bool)
	for _, s := range baseSyllables {
		sylSet[s] = true
	}
	for _, s := range baseSyllables {
		for i := 1; i <= len(s); i++ {
			p := s[:i]
			sylPrefix[p] = true
			if i < len(s) && sylSet[p] {
				sylExtends[p] = true
			}
		}
	}
	fuzzyAlts1Map = make(map[string][]fuzzyAlt, len(sylPrefix))
	fuzzyAlts2Map = make(map[string][]fuzzyAlt, len(sylPrefix))
	fuzzyOfMap = make(map[string][]string, len(sylPrefix))
	for p := range sylPrefix {
		a1 := computeFuzzyAlts(p, 1)
		fuzzyAlts1Map[p] = a1
		fuzzyAlts2Map[p] = computeFuzzyAlts(p, 2)
		if len(a1) > 0 {
			ss := make([]string, len(a1))
			for i, a := range a1 {
				ss[i] = a.syl
			}
			fuzzyOfMap[p] = ss
		}
	}
}

func normalizeKeys(s string) string {
	return NormalizeSyllable(s)
}

const (
	maxSeg      = 64 // 精确切分上限
	maxFuzzySeg = 24 // 模糊/纠错切分上限（独立计数，不占精确名额）
	maxFuzzy    = 2  // 一条路径上最多两处模糊/纠错替换
)

// Seg 表示一种音节切分方案。
// Partial 表示最后一个 token 是未完成的音节前缀（niha → ni + ha*）。
// Fuzzy 与 Syls 等长，记录每个音节经过了几次模糊/纠错替换（0 表示精确）。
// RawLen 与 Syls 等长，记录每个音节消耗的原始按键字符数（不含分隔符）。
// RawEnd 与 Syls 等长，记录每个音节在规范化原始输入串中的结束字节偏移（含分隔符，供部分选词精确切片）。
type Seg struct {
	Syls    []string
	Fuzzy   []uint8
	RawLen  []uint8
	RawEnd  []int
	Partial bool
}

type keyChunk struct {
	text  string
	start int
}

// splitKeyChunks 按撇号（xi'an）和空白（ni hao）切开显式音节边界，并保留每段在原串中的起始偏移。
func splitKeyChunks(s string) []keyChunk {
	var out []keyChunk
	start := -1
	for i, r := range s {
		sep := r == '\'' || unicode.IsSpace(r)
		if sep {
			if start >= 0 {
				out = append(out, keyChunk{text: s[start:i], start: start})
				start = -1
			}
		} else if start < 0 {
			start = i
		}
	}
	if start >= 0 {
		out = append(out, keyChunk{text: s[start:], start: start})
	}
	return out
}

// SegmentSyllables 返回按键串的合法切分方案；enableFuzzy 控制是否展开模糊音与纠错。
func SegmentSyllables(keys string, enableFuzzy bool) []Seg {
	syls := normalizeKeys(keys)
	if syls == "" {
		return nil
	}
	budgetMax := 0
	if enableFuzzy {
		budgetMax = maxFuzzy
	}

	chunks := splitKeyChunks(syls)
	if len(chunks) == 0 {
		return nil
	}
	if len(chunks) == 1 {
		return segmentChunk(chunks[0].text, chunks[0].start, true, budgetMax)
	}

	// 多段显式分隔：仅最后一段允许尾部前缀。
	partSegs := make([][]Seg, len(chunks))
	for i, ch := range chunks {
		partSegs[i] = segmentChunk(ch.text, ch.start, i == len(chunks)-1, budgetMax)
		if len(partSegs[i]) == 0 {
			return nil
		}
	}

	var results []Seg
	seen := make(map[string]bool)
	exactCnt, fuzzyCnt := 0, 0

	var combine func(idx int, curS []string, curF, curR []uint8, curE []int, totalF int, partial bool)
	combine = func(idx int, curS []string, curF, curR []uint8, curE []int, totalF int, partial bool) {
		if totalF == 0 && exactCnt >= maxSeg {
			return
		}
		if totalF > 0 && fuzzyCnt >= maxFuzzySeg {
			return
		}
		if idx == len(partSegs) {
			k := segKey(curS, partial)
			if seen[k] {
				return
			}
			seen[k] = true
			if totalF > 0 {
				fuzzyCnt++
			} else {
				exactCnt++
			}
			sCopy := append([]string(nil), curS...)
			fCopy := append([]uint8(nil), curF...)
			rCopy := append([]uint8(nil), curR...)
			eCopy := append([]int(nil), curE...)
			results = append(results, Seg{Syls: sCopy, Fuzzy: fCopy, RawLen: rCopy, RawEnd: eCopy, Partial: partial})
			return
		}
		for _, p := range partSegs[idx] {
			pf := segFuzzySum(p.Fuzzy)
			if totalF+pf > budgetMax {
				continue
			}
			combine(idx+1,
				append(curS, p.Syls...),
				append(curF, p.Fuzzy...),
				append(curR, p.RawLen...),
				append(curE, p.RawEnd...),
				totalF+pf, p.Partial)
		}
	}
	combine(0, nil, nil, nil, nil, 0, false)
	return results
}

func segFuzzySum(f []uint8) int {
	n := 0
	for _, v := range f {
		n += int(v)
	}
	return n
}

func segKey(syls []string, partial bool) string {
	if !partial {
		return strings.Join(syls, " ")
	}
	return strings.Join(syls, " ") + "*"
}

func segmentChunk(syls string, baseOff int, allowPartial bool, budgetMax int) []Seg {
	if syls == "" {
		return nil
	}
	var results []Seg
	seen := make(map[string]bool)
	exactCnt, fuzzyCnt := 0, 0
	enableFuzzy := budgetMax > 0

	add := func(curS []string, curF, curR []uint8, curE []int, partial bool, totalF int) {
		if len(curS) == 0 {
			return
		}
		if totalF > 0 {
			if fuzzyCnt >= maxFuzzySeg {
				return
			}
		} else if exactCnt >= maxSeg {
			return
		}
		k := segKey(curS, partial)
		if seen[k] {
			return
		}
		seen[k] = true
		if totalF > 0 {
			fuzzyCnt++
		} else {
			exactCnt++
		}
		results = append(results, Seg{
			Syls:    append([]string(nil), curS...),
			Fuzzy:   append([]uint8(nil), curF...),
			RawLen:  append([]uint8(nil), curR...),
			RawEnd:  append([]int(nil), curE...),
			Partial: partial,
		})
	}

	var curS []string
	var curF, curR []uint8
	var curE []int
	var dfs func(pos, usedF, budget int)
	dfs = func(pos, usedF, budget int) {
		if budget == 0 {
			if exactCnt >= maxSeg {
				return
			}
		} else if fuzzyCnt >= maxFuzzySeg {
			return
		}
		rest := syls[pos:]
		if rest == "" {
			if usedF == budget {
				add(curS, curF, curR, curE, false, usedF)
			}
			return
		}
		maxL := 6
		if maxL > len(rest) {
			maxL = len(rest)
		}
		for L := maxL; L >= 1; L-- {
			s := rest[:L]
			endOff := baseOff + pos + L
			if sylSet[s] {
				curS = append(curS, s)
				curF = append(curF, 0)
				curR = append(curR, uint8(L))
				curE = append(curE, endOff)
				dfs(pos+L, usedF, budget)
				curS = curS[:len(curS)-1]
				curF = curF[:len(curF)-1]
				curR = curR[:len(curR)-1]
				curE = curE[:len(curE)-1]
				if budget == 0 && exactCnt >= maxSeg {
					return
				}
				if budget > 0 && fuzzyCnt >= maxFuzzySeg {
					return
				}
			}
			rem := budget - usedF
			if rem <= 0 {
				continue
			}
			for _, alt := range fuzzyAlts(s, rem) {
				if !sylSet[alt.syl] {
					continue
				}
				curS = append(curS, alt.syl)
				curF = append(curF, alt.cost)
				curR = append(curR, uint8(L))
				curE = append(curE, endOff)
				dfs(pos+L, usedF+int(alt.cost), budget)
				curS = curS[:len(curS)-1]
				curF = curF[:len(curF)-1]
				curR = curR[:len(curR)-1]
				curE = curE[:len(curE)-1]
				if fuzzyCnt >= maxFuzzySeg {
					return
				}
			}
		}
		if allowPartial && usedF == budget && restIsPartial(rest, enableFuzzy) {
			curS = append(curS, rest)
			curF = append(curF, 0)
			curR = append(curR, uint8(len(rest)))
			curE = append(curE, baseOff+len(syls))
			add(curS, curF, curR, curE, true, usedF)
			curS = curS[:len(curS)-1]
			curF = curF[:len(curF)-1]
			curR = curR[:len(curR)-1]
			curE = curE[:len(curE)-1]
		}
	}

	for budget := 0; budget <= budgetMax; budget++ {
		dfs(0, 0, budget)
	}
	return results
}

func restIsPartial(rest string, enableFuzzy bool) bool {
	if rest == "" || len(rest) > 6 {
		return false
	}
	if sylPrefix[rest] && (!sylSet[rest] || sylExtends[rest]) {
		return true
	}
	if !enableFuzzy || len(rest) < 2 {
		return false
	}
	for _, fz := range FuzzyOf(rest) {
		if len(fz) >= len(rest) && sylPrefix[fz] && (!sylSet[fz] || sylExtends[fz]) {
			return true
		}
	}
	return false
}

type fuzzyAlt struct {
	syl  string
	cost uint8
}

// fuzzyAlts 返回在 maxCost 预算内（1 或 2）的所有去重模糊/纠错候选。
//   - 声母：zh↔z, ch↔c, sh↔s, n↔l, l↔r, h↔f
//   - 韵母：in↔ing, en↔eng, an↔ang（含 ian↔iang, uan↔uang）
//   - 纠错（单向）：gn→ng, mg→ng, uen→un, iou→iu, uei→ui
func fuzzyAlts(s string, maxCost int) []fuzzyAlt {
	if maxCost <= 0 || s == "" {
		return nil
	}
	if maxCost == 1 {
		if cached, ok := fuzzyAlts1Map[s]; ok {
			return cached
		}
	} else if maxCost >= 2 {
		if cached, ok := fuzzyAlts2Map[s]; ok {
			return cached
		}
	}
	return computeFuzzyAlts(s, maxCost)
}

func computeFuzzyAlts(s string, maxCost int) []fuzzyAlt {
	if maxCost <= 0 || s == "" {
		return nil
	}
	var out []fuzzyAlt
	push := func(v string, c uint8) {
		if v == "" || v == s {
			return
		}
		for i := range out {
			if out[i].syl == v {
				if c < out[i].cost {
					out[i].cost = c
				}
				return
			}
		}
		out = append(out, fuzzyAlt{syl: v, cost: c})
	}

	var inits [2]string
	nInit := initialFuzzy(s, &inits)
	for i := 0; i < nInit; i++ {
		push(inits[i], 1)
	}

	var fins [2]string
	nFin := finalFuzzy(s, &fins)
	for i := 0; i < nFin; i++ {
		push(fins[i], 1)
	}

	if corr := correctionOf(s); corr != "" {
		push(corr, 1)
		if maxCost >= 2 {
			var cInits [2]string
			nc := initialFuzzy(corr, &cInits)
			for i := 0; i < nc; i++ {
				push(cInits[i], 2)
			}
		}
	}

	if maxCost >= 2 && nInit > 0 {
		for i := 0; i < nInit; i++ {
			var cf [2]string
			nf := finalFuzzy(inits[i], &cf)
			for j := 0; j < nf; j++ {
				push(cf[j], 2)
			}
		}
	}
	return out
}

func initialFuzzy(s string, dst *[2]string) int {
	switch {
	case strings.HasPrefix(s, "zh"):
		dst[0] = "z" + s[2:]
		return 1
	case strings.HasPrefix(s, "z"):
		dst[0] = "zh" + s[1:]
		return 1
	case strings.HasPrefix(s, "ch"):
		dst[0] = "c" + s[2:]
		return 1
	case strings.HasPrefix(s, "c"):
		dst[0] = "ch" + s[1:]
		return 1
	case strings.HasPrefix(s, "sh"):
		dst[0] = "s" + s[2:]
		return 1
	case strings.HasPrefix(s, "s"):
		dst[0] = "sh" + s[1:]
		return 1
	case strings.HasPrefix(s, "l"):
		dst[0] = "n" + s[1:]
		dst[1] = "r" + s[1:]
		return 2
	case strings.HasPrefix(s, "n"):
		dst[0] = "l" + s[1:]
		return 1
	case strings.HasPrefix(s, "r"):
		dst[0] = "l" + s[1:]
		return 1
	case strings.HasPrefix(s, "h"):
		dst[0] = "f" + s[1:]
		return 1
	case strings.HasPrefix(s, "f"):
		dst[0] = "h" + s[1:]
		return 1
	}
	return 0
}

func finalFuzzy(s string, dst *[2]string) int {
	switch {
	case strings.HasSuffix(s, "ing"):
		dst[0] = s[:len(s)-1]
		return 1
	case strings.HasSuffix(s, "in"):
		dst[0] = s + "g"
		return 1
	case strings.HasSuffix(s, "eng"):
		dst[0] = s[:len(s)-1]
		return 1
	case strings.HasSuffix(s, "en"):
		dst[0] = s + "g"
		return 1
	case strings.HasSuffix(s, "ang"):
		dst[0] = s[:len(s)-1]
		return 1
	case strings.HasSuffix(s, "an"):
		dst[0] = s + "g"
		return 1
	}
	return 0
}

func correctionOf(s string) string {
	switch {
	case strings.HasSuffix(s, "gn") && len(s) >= 3:
		return s[:len(s)-2] + "ng"
	case strings.HasSuffix(s, "mg") && len(s) >= 3:
		return s[:len(s)-2] + "ng"
	case strings.HasSuffix(s, "uen") && len(s) >= 4:
		return s[:len(s)-3] + "un"
	case strings.HasSuffix(s, "iou") && len(s) >= 4:
		return s[:len(s)-3] + "iu"
	case strings.HasSuffix(s, "uei") && len(s) >= 4:
		return s[:len(s)-3] + "ui"
	}
	return ""
}

// FuzzyOf 返回单步模糊/纠错候选（供前缀匹配与测试使用）。
func FuzzyOf(s string) []string {
	if cached, ok := fuzzyOfMap[s]; ok {
		return cached
	}
	alts := fuzzyAlts(s, 1)
	if len(alts) == 0 {
		return nil
	}
	out := make([]string, len(alts))
	for i, a := range alts {
		out[i] = a.syl
	}
	return out
}

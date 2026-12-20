package imecore

import (
	"strings"
	"unicode/utf8"
)

// Association is next-word prediction after commit. Phrase tails such as
// 和谐 / 了解 are completions of the committed token, not next words.
var assocClosedSingle = map[string]bool{
	"和": true, "与": true, "及": true, "或": true, "而": true, "但": true, "且": true,
	"把": true, "被": true, "让": true, "给": true, "对": true, "从": true, "向": true,
	"就": true, "都": true, "也": true, "又": true, "再": true, "很": true, "太": true,
	"更": true, "最": true, "不": true, "没": true, "了": true, "在": true, "是": true,
}

var assocOpenNext = map[string]bool{
	"的": true, "了": true, "着": true, "过": true, "吗": true, "呢": true, "吧": true,
	"啊": true, "呀": true, "哦": true, "嘛": true, "么": true, "啦": true, "呗": true,
	"哈": true, "哇": true, "我": true, "你": true, "他": true, "她": true, "它": true,
	"您": true, "这": true, "那": true, "哪": true,
}

const (
	assocMaxPhraseCost     = 1600
	assocMaxParticlePhrase = 1600
	assocMaxNextCost       = 1600
	assocMaxSuffixLen      = 6
	assocJoinedSingleCost  = 1700
)

var assocNumeralTail = map[rune]bool{
	'0': true, '1': true, '2': true, '3': true, '4': true,
	'5': true, '6': true, '7': true, '8': true, '9': true,
	'零': true, '一': true, '二': true, '三': true, '四': true,
	'五': true, '六': true, '七': true, '八': true, '九': true,
	'十': true, '两': true, '〇': true,
}

var assocDeNext = map[string]bool{
	"人": true, "是": true, "话": true, "事": true, "时": true, "地": true,
	"中": true, "上": true, "下": true, "里": true, "吗": true, "啊": true,
	"呢": true, "吧": true,
}

func assocRuneLen(s string) int {
	return utf8.RuneCountInString(s)
}

func (d *Dict) assocWordCost(word string) (Entry, bool) {
	ent, ok := d.LookupWord(word)
	if !ok {
		return Entry{}, false
	}
	return ent, true
}

// normalizeAssocSuffix turns a phrase tail into a usable next word.
// Incomplete tails such as 早上八 collapse to 早上 when that prefix is a word.
func (d *Dict) normalizeAssocSuffix(prev, suf string) (string, Entry, bool) {
	if d == nil || suf == "" || suf == prev {
		return "", Entry{}, false
	}
	if assocRuneLen(suf) > assocMaxSuffixLen {
		return "", Entry{}, false
	}
	if ent, ok := d.assocWordCost(suf); ok {
		if short, shortEnt, cut := d.collapseAssocFragment(suf, ent); cut {
			suf, ent = short, shortEnt
		}
		if short, shortEnt, cut := d.collapseUnattestedTail(prev, suf); cut {
			suf, ent = short, shortEnt
		}
		if !d.assocNextOK(prev, suf, ent) {
			return "", Entry{}, false
		}
		return suf, ent, true
	}
	if short, shortEnt, cut := d.collapseAssocFragment(suf, Entry{}); cut {
		if d.assocNextOK(prev, short, shortEnt) {
			return short, shortEnt, true
		}
	}
	return "", Entry{}, false
}

func (d *Dict) collapseAssocFragment(suf string, sufEnt Entry) (string, Entry, bool) {
	rs := []rune(suf)
	if len(rs) < 3 {
		return suf, sufEnt, false
	}
	last := string(rs[len(rs)-1])
	prefix := string(rs[:len(rs)-1])
	prefEnt, ok := d.assocWordCost(prefix)
	if !ok || prefEnt.RawCost <= 0 || prefEnt.RawCost > 900 {
		return suf, sufEnt, false
	}
	// A trailing digit, or a rare leftover character, usually means the
	// dictionary stored a truncated phrase such as 明天早上八.
	if isAssocFragmentTail(last) || (sufEnt.RawCost > 0 && sufEnt.RawCost+80 < prefEnt.RawCost) {
		return prefix, prefEnt, true
	}
	if _, lastOK := d.assocWordCost(last); !lastOK {
		return prefix, prefEnt, true
	}
	return suf, sufEnt, false
}

// collapseUnattestedTail shortens a two-character tail such as 久了 or 有没
// when prev+tail is absent from the open dictionary and the first character
// is itself a usable word. Joined phrases such as 已经有了 stay intact.
func (d *Dict) collapseUnattestedTail(prev, suf string) (string, Entry, bool) {
	rs := []rune(suf)
	if d == nil || len(rs) != 2 || prev == "" {
		return suf, Entry{}, false
	}
	if rs[1] != '了' && rs[1] != '没' {
		return suf, Entry{}, false
	}
	if _, joined := d.LookupWord(prev + suf); joined {
		return suf, Entry{}, false
	}
	prefix := string(rs[0])
	ent, ok := d.assocWordCost(prefix)
	if !ok || ent.RawCost <= 0 || ent.RawCost > 980 || prefix == prev {
		return suf, Entry{}, false
	}
	return prefix, ent, true
}

func isAssocFragmentTail(s string) bool {
	if s == "" {
		return false
	}
	return assocNumeralTail[[]rune(s)[0]]
}

func (d *Dict) assocNextOK(prev, next string, nextEnt Entry) bool {
	if next == "" || next == prev {
		return false
	}
	if nextEnt.RawCost > assocMaxNextCost {
		return false
	}
	if assocWeakDeTail(next) || assocCatalogTail[next] {
		return false
	}
	prevLen := assocRuneLen(prev)
	nextLen := assocRuneLen(next)
	if nextLen < prevLen && strings.HasSuffix(prev, next) && !assocOpenNext[next] {
		return false
	}
	if nextLen == 1 && !assocOpenNext[next] && !assocCommonSingle[next] {
		joined, ok := d.LookupWord(prev + next)
		if !ok || joined.RawCost <= 0 || joined.RawCost > assocJoinedSingleCost {
			return false
		}
	}
	if prevLen == 1 && nextLen == 1 {
		if joined, ok := d.LookupWord(prev + next); ok {
			if prev == "的" {
				return assocDeNext[next] || assocOpenNext[next]
			}
			if assocClosedSingle[prev] && !assocOpenNext[next] && !assocCommonSingle[next] {
				// 就是 / 在家 are next-word pairs. 和谐 / 了解 are completions of the committed token.
				if nextEnt.RawCost <= 0 || nextEnt.RawCost > 800 || joined.RawCost <= 0 || joined.RawCost > 900 {
					return false
				}
			}
		}
	}
	return true
}

var assocGreetingPrev = map[string]bool{
	"你好": true, "您好": true, "谢谢": true, "请问": true, "麻烦": true,
	"老师": true, "同学": true, "大家": true, "各位": true,
}

var assocCommonSingle = map[string]bool{
	"是": true, "在": true, "有": true, "要": true, "会": true, "说": true,
	"看": true, "去": true, "来": true, "到": true, "和": true, "与": true,
	"及": true, "或": true, "而": true, "但": true, "且": true, "把": true,
	"被": true, "让": true, "给": true, "对": true, "从": true, "向": true,
	"就": true, "都": true, "也": true, "又": true, "再": true, "很": true,
	"太": true, "更": true, "最": true, "不": true, "没": true, "还": true,
	"将": true, "已": true, "能": true, "可": true, "应": true, "只": true,
	"才": true, "正": true, "上": true, "下": true, "中": true, "里": true,
}

var assocKeepDeTail = map[string]bool{
	"好的": true, "真的": true, "我的": true, "你的": true, "他的": true, "是的": true,
}

var assocCatalogTail = map[string]bool{
	"类别": true, "大小": true, "简介": true, "名称": true, "介绍": true,
}

func assocPhraseCostLimit(prev, suf string) float64 {
	if assocOpenNext[suf] && assocGreetingPrev[prev] {
		return assocMaxParticlePhrase
	}
	return assocMaxPhraseCost
}

func assocWeakDeTail(next string) bool {
	rs := []rune(next)
	return len(rs) == 2 && rs[1] == '的' && !assocKeepDeTail[next]
}

func assocPhraseScore(phraseCost, nextCost float64, suffixLen int) float64 {
	if phraseCost <= 0 {
		phraseCost = 1200
	}
	if nextCost <= 0 {
		nextCost = 1200
	}
	// Common attested continuations stay ahead of generic bigram fillers.
	score := 2600 - phraseCost + 0.25*(1400-nextCost)
	switch {
	case suffixLen <= 1:
		score += 220
	case suffixLen == 2:
		score += 90
	default:
		score -= 70 * float64(suffixLen-2)
	}
	return score
}

func assocBigramScore(nextCost, bigramCost float64, joined bool) float64 {
	if nextCost <= 0 {
		nextCost = 1200
	}
	score := 1500 - nextCost - 0.55*bigramCost
	if joined {
		score += 60
	}
	return score
}

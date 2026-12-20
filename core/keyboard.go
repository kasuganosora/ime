package imecore

// keyboard.go — 按键纠错。按原样拼音排出的首选保持不动，
// 把相邻键误触、字母颠倒、多按一键、漏按一键后仍能成词的结果放到后续候选里。
// 例如 shenzhendi 的首选仍按 di 读出，深圳市排在后面；
// shenem 的首选仍按原样读出，什么排在后面。

import "sort"

// keyNeighbors 是 QWERTY 上的相邻键，含斜向相邻。
var keyNeighbors = [256]string{
	'q': "wa", 'w': "qeasd", 'e': "wrsdf", 'r': "etdfg", 't': "ryfgh",
	'y': "tughj", 'u': "yihjk", 'i': "uojkl", 'o': "ipkl", 'p': "ol",
	'a': "qwszx", 's': "qweadzxc", 'd': "wersfxcv", 'f': "ertdgcvb",
	'g': "rtyfhvbn", 'h': "tyugjbnm", 'j': "yuihknm", 'k': "uiojlm",
	'l': "iopk",
	'z': "asx", 'x': "zasdc", 'c': "xsdfv", 'v': "cdfgb", 'b': "vfghn",
	'n': "bghjm", 'm': "nhjk",
}

const (
	maxKeyboardInput   = 32
	maxKeyboardConvert = 3
	maxKeyboardKeep    = 8
	maxKeyboardSegs    = 8
	maxKeyboardHits    = 6
)

func keyboardCorrections(keys, prevWord string, contextLen int, dict *Dict, user *UserDict, mlp *RerankMLP, cfg Config) []Candidate {
	keys = normalizeKeys(keys)
	if len(keys) < 2 || len(keys) > maxKeyboardInput {
		return nil
	}
	for i := 0; i < len(keys); i++ {
		if keys[i] < 'a' || keys[i] > 'z' {
			return nil
		}
	}

	type promise struct {
		keys  string
		score float64
	}
	seenEdit := map[string]bool{keys: true}
	seenWord := map[string]bool{}
	var words []Candidate
	var promises []promise

	consider := func(edited string) {
		if edited == "" || seenEdit[edited] {
			return
		}
		seenEdit[edited] = true
		segs := SegmentSyllables(edited, cfg.EnableFuzzy)
		if len(segs) == 0 {
			return
		}
		best := 0.0
		limit := len(segs)
		if limit > maxKeyboardSegs {
			limit = maxKeyboardSegs
		}
		for _, seg := range segs[:limit] {
			if seg.Partial || len(seg.Syls) < 1 {
				continue
			}
			for _, ent := range exactEntries(seg.Syls, dict, user) {
				if ent.Word == "" || seenWord[ent.Word] {
					continue
				}
				seenWord[ent.Word] = true
				cand := candidateFromEntry(ent, len(keys))
				cand.Score = contextBoost(cand.Score, prevWord, cand.Word, dict)
				words = append(words, cand)
				if cand.Score > best {
					best = cand.Score
				}
			}
			// 长句的尾部词也可能单独成词，用来判断这次纠正值不值得整句重转。
			if len(seg.Syls) > 4 {
				tail := seg.Syls[len(seg.Syls)-3:]
				for _, ent := range exactEntries(tail, dict, user) {
					score := ent.Score
					if ent.RawCost > 0 {
						score = SysCostToScore(int(ent.RawCost))
					}
					score = contextBoost(score, prevWord, ent.Word, dict)
					if score > best {
						best = score
					}
				}
			}
		}
		if best > 0 {
			promises = append(promises, promise{keys: edited, score: best})
		}
	}

	buf := []byte(keys)
	for i := 0; i < len(buf); i++ {
		orig := buf[i]
		neighbors := keyNeighbors[orig]
		for j := 0; j < len(neighbors); j++ {
			buf[i] = neighbors[j]
			consider(string(buf))
		}
		buf[i] = orig
	}
	for i := 0; i+1 < len(buf); i++ {
		if buf[i] == buf[i+1] {
			continue
		}
		buf[i], buf[i+1] = buf[i+1], buf[i]
		consider(string(buf))
		buf[i], buf[i+1] = buf[i+1], buf[i]
	}
	for i := 0; i < len(keys); i++ {
		consider(keys[:i] + keys[i+1:])
	}
	for i := 0; i <= len(keys); i++ {
		for ch := byte('a'); ch <= 'z'; ch++ {
			consider(keys[:i] + string(ch) + keys[i:])
		}
	}

	if len(words) > 1 {
		sortCands(words)
	}
	sort.SliceStable(promises, func(i, j int) bool {
		return promises[i].score > promises[j].score
	})
	converted := 0
	for _, item := range promises {
		if converted >= maxKeyboardConvert {
			break
		}
		syls := exactOrFuzzySyllables(item.keys, cfg.EnableFuzzy)
		if len(syls) <= 4 {
			continue
		}
		converted++
		got := convertDecoded(item.keys, prevWord, contextLen, dict, user, mlp, cfg)
		if len(got) == 0 || got[0].Word == "" || seenWord[got[0].Word] {
			continue
		}
		seenWord[got[0].Word] = true
		top := got[0]
		top.ConsumedChars = len(keys)
		top.Score = contextBoost(top.Score, prevWord, top.Word, dict)
		words = append(words, top)
	}
	if len(words) > 1 {
		sortCands(words)
	}
	return words
}

func exactOrFuzzySyllables(keys string, enableFuzzy bool) []string {
	segs := SegmentSyllables(keys, enableFuzzy)
	if len(segs) == 0 || segs[0].Partial {
		return nil
	}
	return segs[0].Syls
}

func exactEntries(syls []string, dict *Dict, user *UserDict) []Entry {
	var out []Entry
	if user != nil {
		out = append(out, user.Lookup(syls, false)...)
	}
	if dict != nil {
		out = append(out, dict.LookupExact(syls)...)
	}
	if len(out) <= maxKeyboardHits {
		return out
	}
	out = append([]Entry(nil), out...)
	sort.SliceStable(out, func(i, j int) bool {
		si, sj := out[i].Score, out[j].Score
		if out[i].RawCost > 0 {
			si = SysCostToScore(int(out[i].RawCost))
		}
		if out[j].RawCost > 0 {
			sj = SysCostToScore(int(out[j].RawCost))
		}
		if si != sj {
			return si > sj
		}
		return out[i].Word < out[j].Word
	})
	return out[:maxKeyboardHits]
}

func candidateFromEntry(ent Entry, consumed int) Candidate {
	score := ent.Score
	if ent.RawCost > 0 {
		score = SysCostToScore(int(ent.RawCost))
	}
	return Candidate{
		Word:          ent.Word,
		Pinyin:        joinSyls(ent.Syls),
		Score:         score,
		Src:           ent.Src,
		ConsumedChars: consumed,
		Full:          true,
		Aligned:       true,
	}
}

func contextBoost(score float64, prevWord, word string, dict *Dict) float64 {
	if prevWord == "" || word == "" || dict == nil {
		return score
	}
	bg := dict.Bigram()
	if bg == nil {
		return score
	}
	cost := bg.BigramCost(prevWord, word)
	fallback := bg.fallbackCost()
	if cost >= fallback {
		return score
	}
	return score + (fallback - cost)
}

func joinSyls(syls []string) string {
	if len(syls) == 0 {
		return ""
	}
	n := len(syls) - 1
	for _, syl := range syls {
		n += len(syl)
	}
	buf := make([]byte, 0, n)
	for i, syl := range syls {
		if i > 0 {
			buf = append(buf, ' ')
		}
		buf = append(buf, syl...)
	}
	return string(buf)
}

// insertKeyboardCandidates 把纠正候选放在原有候选后面。
func insertKeyboardCandidates(normal, keyboard []Candidate) []Candidate {
	if len(keyboard) == 0 {
		return normal
	}
	if len(keyboard) > maxKeyboardKeep {
		keyboard = keyboard[:maxKeyboardKeep]
	}
	if len(normal) == 0 {
		return keyboard
	}
	seen := make(map[string]bool, len(normal)+len(keyboard))
	for _, c := range normal {
		seen[c.Word] = true
	}
	filtered := make([]Candidate, 0, len(keyboard))
	for _, c := range keyboard {
		if c.Word == "" || seen[c.Word] {
			continue
		}
		seen[c.Word] = true
		filtered = append(filtered, c)
	}
	keyboard = filtered
	if len(keyboard) == 0 {
		return normal
	}

	// 原有候选全部保留，纠正结果追加在后面，避免挤掉原来的排序差异。
	out := make([]Candidate, 0, len(normal)+len(keyboard))
	out = append(out, normal...)
	prev := out[len(out)-1].Score
	for _, c := range keyboard {
		if prev > 0 && c.Score >= prev {
			c.Score = prev * 0.99
			if c.Score <= 0 {
				c.Score = prev
			}
		}
		prev = c.Score
		out = append(out, c)
	}
	return out
}

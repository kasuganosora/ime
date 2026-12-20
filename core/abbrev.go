package imecore

// abbrev.go — 简拼与混拼。输入无法切成完整拼音音节时，先把按键划成音节片段，
// 再直接拿每个片段去对词条读音：片段等于该音节，或是该音节的前缀。
// 不把简拼展开成全拼再查词。例如 wcnm → 我草泥马，sruf / shrfa → 输入法，
// zhly / zly → 张靓颖。

import (
	"sort"
	"strings"
)

const (
	maxInitialPrefKeep = 16
	maxInitialLen      = 16
	maxAbbrevInput     = 48
	maxAbbrevParses    = 256
	maxSyllableLen     = 6
)

// syllableInitials 返回多音节词的首字母串，供按声母聚类的索引使用。
func syllableInitials(syls []string) string {
	if len(syls) < 2 || len(syls) > maxInitialLen {
		return ""
	}
	var b strings.Builder
	b.Grow(len(syls))
	for _, syl := range syls {
		if syl == "" || syl[0] < 'a' || syl[0] > 'z' {
			return ""
		}
		b.WriteByte(syl[0])
	}
	return b.String()
}

func fragmentInitials(frags []string) string {
	if len(frags) < 2 || len(frags) > maxInitialLen {
		return ""
	}
	var b strings.Builder
	b.Grow(len(frags))
	for _, frag := range frags {
		if frag == "" || frag[0] < 'a' || frag[0] > 'z' {
			return ""
		}
		b.WriteByte(frag[0])
	}
	return b.String()
}

// fragmentParses 把输入划成若干音节片段。每个片段都是某个合法音节的前缀，
// 因此既可以是全拼，也可以是声母或声母首字母。
func fragmentParses(keys string) [][]string {
	if len(keys) < 2 || len(keys) > maxAbbrevInput {
		return nil
	}
	for i := 0; i < len(keys); i++ {
		if keys[i] < 'a' || keys[i] > 'z' {
			return nil
		}
	}
	var out [][]string
	var cur []string
	var dfs func(int)
	dfs = func(i int) {
		if len(out) >= maxAbbrevParses {
			return
		}
		if i == len(keys) {
			if len(cur) >= 2 && len(cur) <= maxInitialLen {
				out = append(out, append([]string(nil), cur...))
			}
			return
		}
		if len(cur) >= maxInitialLen {
			return
		}
		maxL := len(keys) - i
		if maxL > maxSyllableLen {
			maxL = maxSyllableLen
		}
		// 先尝试更长的片段，让 sruf、shrfa 这类混拼划分尽早出现。
		for n := maxL; n >= 1; n-- {
			frag := keys[i : i+n]
			if !sylPrefix[frag] {
				continue
			}
			cur = append(cur, frag)
			dfs(i + n)
			cur = cur[:len(cur)-1]
			if len(out) >= maxAbbrevParses {
				return
			}
		}
	}
	dfs(0)
	return out
}

// syllablesMatch 判断词条读音是否覆盖这些输入片段。
// 每个片段必须是对应音节的前缀；词条音节可以更长，多出来的音节视为前缀续写。
func syllablesMatch(syls, frags []string) bool {
	if len(frags) == 0 || len(syls) < len(frags) {
		return false
	}
	for i, frag := range frags {
		if frag == "" || !strings.HasPrefix(syls[i], frag) {
			return false
		}
	}
	return true
}

func typedFullCount(syls, frags []string) int {
	n := 0
	for i, frag := range frags {
		if i < len(syls) && frag == syls[i] {
			n++
		}
	}
	return n
}

func (d *Dict) rebuildInitials() {
	if d == nil {
		return
	}
	exact := make(map[string][]Entry, 4096)
	pref := make(map[string][]Entry, 4096)
	for _, ent := range d.byWordBest {
		ini := syllableInitials(ent.Syls)
		if ini == "" {
			continue
		}
		exact[ini] = append(exact[ini], ent)
		for n := 2; n < len(ini); n++ {
			pref[ini[:n]] = insertTopEntries(pref[ini[:n]], ent, maxInitialPrefKeep)
		}
	}
	for key, list := range exact {
		sortEntriesDesc(list)
		exact[key] = list
	}
	d.byInitials = exact
	d.byInitialsPref = pref
}

// LookupInitials 返回首字母串完全相同的词条。调用方还要用输入片段核对读音。
func (d *Dict) LookupInitials(keys string) []Entry {
	if d == nil || len(keys) < 2 {
		return nil
	}
	exact := d.byInitials[keys]
	pref := d.byInitialsPref[keys]
	if len(exact) == 0 && len(pref) == 0 {
		return nil
	}
	out := make([]Entry, 0, len(exact)+len(pref))
	seen := make(map[string]bool, len(exact)+len(pref))
	for _, ent := range exact {
		if seen[ent.Word] {
			continue
		}
		seen[ent.Word] = true
		out = append(out, ent)
	}
	for _, ent := range pref {
		if seen[ent.Word] {
			continue
		}
		seen[ent.Word] = true
		out = append(out, ent)
	}
	return out
}

func (u *UserDict) abbrevEntries() []Entry {
	if u == nil {
		return nil
	}
	u.mu.RLock()
	defer u.mu.RUnlock()
	if len(u.words) == 0 {
		return nil
	}
	out := make([]Entry, 0, len(u.words))
	for _, w := range u.words {
		if syllableInitials(w.Syls) == "" {
			continue
		}
		out = append(out, Entry{
			Word:  w.Word,
			Syls:  append([]string(nil), w.Syls...),
			Score: float64(w.Count),
			Src:   SourceUser,
		})
	}
	return out
}

type abbrevHit struct {
	ent       Entry
	exact     bool
	typedFull int
}

func convertAbbreviations(keys string, dict *Dict, user *UserDict, cfg Config) []Candidate {
	parses := fragmentParses(keys)
	if len(parses) == 0 {
		return nil
	}
	maxOut := cfg.MaxCandidates
	if maxOut <= 0 {
		maxOut = 20
	}

	best := make(map[string]abbrevHit)
	consider := func(ent Entry, frags []string) {
		if ent.Word == "" || !syllablesMatch(ent.Syls, frags) {
			return
		}
		hit := abbrevHit{
			ent:       ent,
			exact:     len(ent.Syls) == len(frags),
			typedFull: typedFullCount(ent.Syls, frags),
		}
		prev, ok := best[ent.Word]
		if !ok || abbrevHitBetter(hit, prev) {
			best[ent.Word] = hit
		}
	}

	userEntries := user.abbrevEntries()
	for _, frags := range parses {
		key := fragmentInitials(frags)
		if key == "" {
			continue
		}
		for _, ent := range userEntries {
			consider(ent, frags)
		}
		if dict != nil {
			for _, ent := range dict.LookupInitials(key) {
				consider(ent, frags)
			}
		}
	}
	if len(best) == 0 {
		return nil
	}

	hits := make([]abbrevHit, 0, len(best))
	for _, hit := range best {
		hits = append(hits, hit)
	}
	sort.SliceStable(hits, func(i, j int) bool {
		return abbrevHitBetter(hits[i], hits[j])
	})
	if len(hits) > maxOut {
		hits = hits[:maxOut]
	}

	out := make([]Candidate, 0, len(hits))
	for _, hit := range hits {
		ent := hit.ent
		score := ent.Score
		if ent.RawCost > 0 {
			score = SysCostToScore(int(ent.RawCost))
		}
		out = append(out, Candidate{
			Word:          ent.Word,
			Pinyin:        strings.Join(ent.Syls, " "),
			Score:         score,
			rankScore:     score,
			fromAbbrev:    true,
			Src:           ent.Src,
			ConsumedChars: len(keys),
			Full:          true,
			Aligned:       true,
		})
	}
	return out
}

func abbrevHitBetter(a, b abbrevHit) bool {
	if a.exact != b.exact {
		return a.exact
	}
	aUser := a.ent.Src == SourceUser
	bUser := b.ent.Src == SourceUser
	if aUser != bUser {
		return aUser
	}
	if a.typedFull != b.typedFull {
		return a.typedFull > b.typedFull
	}
	if a.ent.RawCost > 0 && b.ent.RawCost > 0 && a.ent.RawCost != b.ent.RawCost {
		return a.ent.RawCost < b.ent.RawCost
	}
	if a.ent.Score != b.ent.Score {
		return a.ent.Score > b.ent.Score
	}
	return a.ent.Word < b.ent.Word
}

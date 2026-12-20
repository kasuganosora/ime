package imecore

// abbrev.go — 声母缩写。输入无法切成拼音音节时，按每个音节的首字母匹配词条，
// 例如 wcnm → 我操你妈 / 我草泥马，bjdx → 北京大学。

import (
	"sort"
	"strings"
)

const (
	maxInitialKeep     = 32
	maxInitialPrefKeep = 16
	maxInitialLen      = 16
)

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
		exact[ini] = insertTopEntries(exact[ini], ent, maxInitialKeep)
		for n := 2; n < len(ini); n++ {
			pref[ini[:n]] = insertTopEntries(pref[ini[:n]], ent, maxInitialPrefKeep)
		}
	}
	d.byInitials = exact
	d.byInitialsPref = pref
}

// LookupInitials 返回声母缩写命中的词条。完整缩写排在更长词的前缀缩写前面。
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

func (u *UserDict) LookupInitials(keys string) []Entry {
	if u == nil || len(keys) < 2 {
		return nil
	}
	u.mu.RLock()
	defer u.mu.RUnlock()
	if len(u.words) == 0 {
		return nil
	}
	var exact, pref []Entry
	for _, w := range u.words {
		ini := syllableInitials(w.Syls)
		if ini == "" || !strings.HasPrefix(ini, keys) {
			continue
		}
		ent := Entry{
			Word:  w.Word,
			Syls:  append([]string(nil), w.Syls...),
			Score: float64(w.Count),
			Src:   SourceUser,
		}
		if ini == keys {
			exact = append(exact, ent)
		} else {
			pref = append(pref, ent)
		}
	}
	sortEntriesDesc(exact)
	sortEntriesDesc(pref)
	return append(exact, pref...)
}

func convertAbbreviations(keys string, dict *Dict, user *UserDict, cfg Config) []Candidate {
	if len(keys) < 2 {
		return nil
	}
	for i := 0; i < len(keys); i++ {
		if keys[i] < 'a' || keys[i] > 'z' {
			return nil
		}
	}
	maxOut := cfg.MaxCandidates
	if maxOut <= 0 {
		maxOut = 20
	}
	var entries []Entry
	if user != nil {
		entries = append(entries, user.LookupInitials(keys)...)
	}
	if dict != nil {
		entries = append(entries, dict.LookupInitials(keys)...)
	}
	if len(entries) == 0 {
		return nil
	}

	seen := make(map[string]bool, len(entries))
	uniq := make([]Entry, 0, len(entries))
	for _, ent := range entries {
		if ent.Word == "" || seen[ent.Word] {
			continue
		}
		seen[ent.Word] = true
		uniq = append(uniq, ent)
	}
	sort.SliceStable(uniq, func(i, j int) bool {
		iExact := syllableInitials(uniq[i].Syls) == keys
		jExact := syllableInitials(uniq[j].Syls) == keys
		if iExact != jExact {
			return iExact
		}
		iUser := uniq[i].Src == SourceUser
		jUser := uniq[j].Src == SourceUser
		if iUser != jUser {
			return iUser
		}
		return false
	})

	if len(uniq) > maxOut {
		uniq = uniq[:maxOut]
	}
	out := make([]Candidate, 0, len(uniq))
	for _, ent := range uniq {
		score := ent.Score
		if ent.RawCost > 0 {
			score = SysCostToScore(int(ent.RawCost))
		}
		out = append(out, Candidate{
			Word:          ent.Word,
			Pinyin:        strings.Join(ent.Syls, " "),
			Score:         score,
			Src:           ent.Src,
			ConsumedChars: len(keys),
			Full:          true,
			Aligned:       true,
		})
	}
	return out
}

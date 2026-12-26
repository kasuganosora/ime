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
	var buf [maxInitialLen]byte
	for i, syl := range syls {
		if syl == "" || syl[0] < 'a' || syl[0] > 'z' {
			return ""
		}
		buf[i] = syl[0]
	}
	return string(buf[:len(syls)])
}

func fragmentInitials(frags []string) string {
	if len(frags) < 2 || len(frags) > maxInitialLen {
		return ""
	}
	var buf [maxInitialLen]byte
	for i, frag := range frags {
		if frag == "" || frag[0] < 'a' || frag[0] > 'z' {
			return ""
		}
		buf[i] = frag[0]
	}
	return string(buf[:len(frags)])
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
				if op := orthographicPrefixOf(frag); op == "" || !sylPrefix[op] {
					continue
				}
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
		if frag == "" {
			return false
		}
		if !strings.HasPrefix(syls[i], frag) {
			op := orthographicPrefixOf(frag)
			if op == "" || !strings.HasPrefix(syls[i], op) {
				return false
			}
		}
	}
	return true
}

func typedFullCount(syls, frags []string) int {
	n := 0
	for i, frag := range frags {
		if i < len(syls) {
			if frag == syls[i] || orthographicUmlautOf(frag) == syls[i] {
				n++
			}
		}
	}
	return n
}

func (d *Dict) rebuildInitials() {
	if d == nil {
		return
	}
	// 1. 动态覆盖层（仅动态 Add / YAML 词条；无动态词条时保持 nil 零分配）
	if len(d.byWordBest) == 0 {
		d.byInitials = nil
		d.byInitialsPref = nil
	} else {
		dynCap := max(16, len(d.byWordBest))
		exactDyn := make(map[string][]Entry, dynCap)
		prefDyn := make(map[string][]Entry, dynCap)
		for _, ent := range d.byWordBest {
			if ent.RawCost > float64(maxIndexRawCost) {
				continue
			}
			ini := syllableInitials(ent.Syls)
			if ini == "" {
				continue
			}
			exactDyn[ini] = append(exactDyn[ini], ent)
			for n := 2; n < len(ini); n++ {
				sub := ini[:n]
				prefDyn[sub] = insertTopEntries(prefDyn[sub], ent, maxInitialPrefKeep)
			}
		}
		for key, list := range exactDyn {
			if len(list) > 1 {
				sortEntriesDesc(list)
			}
			exactDyn[key] = list
		}
		d.byInitials = exactDyn
		d.byInitialsPref = prefDyn
	}

	// IMCD v2 的静态简拼索引已在 mmap 中预建完成，无需运行期构建。
	if d.hasV2 {
		return
	}

	// 2. IMCD v1 紧凑原生热词层
	if len(d.hotCompactIdx) == 0 {
		d.compactInitials = nil
		d.compactInitialsPref = nil
		return
	}
	capHint := len(d.hotCompactIdx)/4 + 16
	cExact := make(map[uint64][]uint32, capHint)
	cPref := make(map[uint64][]uint32, capHint)
	sylIDs := d.sylIDs
	first := d.sylFirstByte

	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	for _, cIdx := range d.hotCompactIdx {
		c := &d.compact[cIdx]
		kLen := int(c.sylLen)
		if kLen < 2 || kLen > maxInitialLen {
			continue
		}
		base := int(c.sylOff)
		h := uint64(offset64)
		valid := true
		for j := 0; j < kLen; j++ {
			ch := first[sylIDs[base+j]]
			if ch < 'a' || ch > 'z' {
				valid = false
				break
			}
			h ^= uint64(ch)
			h *= prime64
			if j >= 1 && j+1 < kLen {
				cur := cPref[h]
				if len(cur) < maxInitialPrefKeep {
					cPref[h] = append(cur, cIdx)
				}
			}
		}
		if !valid {
			continue
		}
		cExact[h] = append(cExact[h], cIdx)
	}
	d.compactInitials = cExact
	d.compactInitialsPref = cPref
}

func (d *Dict) v2EntryMatchesInitialPrefix(idx uint32, keys string, exactLen bool) bool {
	if uint64(idx) >= uint64(len(d.v2Entries)) {
		return false
	}
	if _, wOK := d.v2WordChecked(idx); !wOK {
		return false
	}
	e := &d.v2Entries[idx]
	kLen := len(keys)
	sLen := e.sylLen()
	if exactLen {
		if sLen != kLen {
			return false
		}
	} else if sLen <= kLen {
		return false
	}
	pos := int(e.sylOff())
	sb := d.v2SylBytes
	first := d.sylFirstByte
	for j := 0; j < kLen; j++ {
		sid, next, ok := decodeV2SylIDChecked(sb, pos, len(first))
		if !ok || first[sid] != keys[j] {
			return false
		}
		pos = next
	}
	return true
}

func (d *Dict) compactEntryMatchesInitialPrefix(idx int, keys string, exactLen bool) bool {
	c := &d.compact[idx]
	kLen := len(keys)
	if exactLen {
		if int(c.sylLen) != kLen {
			return false
		}
	} else if int(c.sylLen) <= kLen {
		return false
	}
	base := int(c.sylOff)
	sylIDs := d.sylIDs
	first := d.sylFirstByte
	for j := 0; j < kLen; j++ {
		if first[sylIDs[base+j]] != keys[j] {
			return false
		}
	}
	return true
}

// lookupCompactTailInitials 通过预建的 O(1) tailInitials 表在纳秒内补齐低频精确声母词条（如 wcnm→我草泥马、laing→来南宫）。
func (d *Dict) lookupCompactTailInitials(keys string) []Entry {
	kLen := len(keys)
	if d == nil || kLen < 2 || kLen > maxInitialLen {
		return nil
	}
	if d.hasV2 {
		var single [1]uint32
		list := d.v2TailInitials.lookup(fnv64aStr(keys), &single)
		if len(list) == 0 {
			return nil
		}
		hits := make([]Entry, 0, len(list))
		for _, cIdx := range list {
			if d.v2EntryMatchesInitialPrefix(cIdx, keys, true) {
				if ent, ok := d.materializeV2Checked(cIdx, nil); ok {
					hits = append(hits, ent)
				}
			}
		}
		return hits
	}
	if len(d.tailInitials) == 0 {
		return nil
	}
	list := d.tailInitials[fnv64aStr(keys)]
	if len(list) == 0 {
		return nil
	}
	hits := make([]Entry, 0, len(list))
	for _, cIdx := range list {
		if d.compactEntryMatchesInitialPrefix(int(cIdx), keys, true) {
			hits = append(hits, d.materializeCompact(int(cIdx)))
		}
	}
	return hits
}

// LookupInitials 返回首字母串匹配的词条。调用方还要用输入片段核对读音。
func (d *Dict) LookupInitials(keys string) []Entry {
	if d == nil || len(keys) < 2 {
		return nil
	}
	h := fnv64aStr(keys)
	var dynExact, dynPref []Entry
	if len(d.byInitials) > 0 {
		dynExact = d.byInitials[keys]
	}
	if len(d.byInitialsPref) > 0 {
		dynPref = d.byInitialsPref[keys]
	}

	if d.hasV2 {
		var s1, s2 [1]uint32
		cExact := d.v2Initials.lookup(h, &s1)
		cPref := d.v2InitialsPref.lookup(h, &s2)
		var tail []Entry
		// 统计真正命中 keys 的热词精确声母数，防止哈希桶合并不必要地掩盖 tailInitials
		exactHitsCount := len(dynExact)
		for _, cIdx := range cExact {
			if d.v2EntryMatchesInitialPrefix(cIdx, keys, true) {
				exactHitsCount++
				if exactHitsCount >= 8 {
					break
				}
			}
		}
		if exactHitsCount < 8 {
			tail = d.lookupCompactTailInitials(keys)
		}
		totalCap := len(dynExact) + len(cExact) + len(tail) + len(dynPref) + len(cPref)
		if totalCap == 0 {
			return nil
		}
		out := make([]Entry, 0, totalCap)
		seen := make(map[string]bool, totalCap)
		push := func(ent Entry) {
			if !seen[ent.Word] {
				seen[ent.Word] = true
				out = append(out, ent)
			}
		}
		for _, ent := range dynExact {
			push(ent)
		}
		for _, cIdx := range cExact {
			if d.v2EntryMatchesInitialPrefix(cIdx, keys, true) {
				if ent, ok := d.materializeV2Checked(cIdx, nil); ok {
					push(ent)
				}
			}
		}
		for _, ent := range tail {
			push(ent)
		}
		for _, ent := range dynPref {
			push(ent)
		}
		for _, cIdx := range cPref {
			if d.v2EntryMatchesInitialPrefix(cIdx, keys, false) {
				if ent, ok := d.materializeV2Checked(cIdx, nil); ok {
					push(ent)
				}
			}
		}
		return out
	}

	cExact := d.compactInitials[h]
	cPref := d.compactInitialsPref[h]
	var tail []Entry
	if len(dynExact)+len(cExact) < 8 && len(d.tailInitials) > 0 {
		tail = d.lookupCompactTailInitials(keys)
	}
	totalCap := len(dynExact) + len(cExact) + len(tail) + len(dynPref) + len(cPref)
	if totalCap == 0 {
		return nil
	}
	out := make([]Entry, 0, totalCap)
	seen := make(map[string]bool, totalCap)
	push := func(ent Entry) {
		if !seen[ent.Word] {
			seen[ent.Word] = true
			out = append(out, ent)
		}
	}
	for _, ent := range dynExact {
		push(ent)
	}
	for _, cIdx := range cExact {
		if d.compactEntryMatchesInitialPrefix(int(cIdx), keys, true) {
			push(d.materializeCompact(int(cIdx)))
		}
	}
	for _, ent := range tail {
		push(ent)
	}
	for _, ent := range dynPref {
		push(ent)
	}
	for _, cIdx := range cPref {
		if d.compactEntryMatchesInitialPrefix(int(cIdx), keys, false) {
			push(d.materializeCompact(int(cIdx)))
		}
	}
	return out
}

type abbrevHit struct {
	ent       Entry
	exact     bool
	typedFull int
	fragCount int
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
			fragCount: len(frags),
		}
		prev, ok := best[ent.Word]
		if !ok || abbrevHitBetter(hit, prev) {
			best[ent.Word] = hit
		}
	}

	for _, frags := range parses {
		key := fragmentInitials(frags)
		if key == "" {
			continue
		}
		if user != nil {
			for _, ent := range user.bucket(user.byInitials, key, 0) {
				consider(ent, frags)
			}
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
		fc := hit.fragCount
		if fc > 255 {
			fc = 255
		}
		out = append(out, Candidate{
			Word:          ent.Word,
			Pinyin:        strings.Join(ent.Syls, " "),
			Score:         score,
			rankScore:     score,
			rawCost:       int(ent.RawCost),
			fromAbbrev:    true,
			abbrevFrags:   uint8(fc),
			Src:           ent.Src,
			ConsumedChars: len(keys),
			Full:          true,
			Aligned:       hit.exact,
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

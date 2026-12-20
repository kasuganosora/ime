package imecore

// dict.go — 多级词典索引（精确匹配、top-K 末音节前缀匹配、top-K 延伸预测）。

import (
	"sort"
	"strings"
)

// 词条来源常量（与 include/imecore.h 中的 IME_SRC_* 对齐）。
const (
	SourceRaw    = -1
	SourceSys    = 0
	SourcePhrase = 1
	SourceUser   = 2
)

const (
	sysMaxCost = 2048
)

// SysCostToScore 将词典原始代价映射为越大越优的排序分。
func SysCostToScore(rawCost int) float64 {
	if rawCost <= 0 {
		rawCost = 2046
	}
	if rawCost >= sysMaxCost {
		return 1.0
	}
	return float64(sysMaxCost - rawCost)
}

type Entry struct {
	Word     string
	Syls     []string
	Score    float64 // 词频分，越大越优（用于桶内排序与裁剪）
	RawCost  float64 // >0 时为词典原始 unigram 代价，越小越优
	BigramID int     // >0 时为搭配表词 ID
	Src      int     // SourceSys / SourcePhrase / SourceUser / SourceRaw
}

const (
	maxContExtra       = 2     // 延伸预测最多比已输入音节多 2 个音节
	maxContKeep        = 8     // 每个延伸前缀桶最多保留词频最高的 8 条词
	maxPrefixKeep      = 16    // 每个末音节前缀桶最多保留词频最高的 16 条词
	maxPhrasePrefKeep  = 32    // 每个联想前缀额外保留 rawCost 最低的短语
	maxPhraseShortKeep = 48    // 每个联想前缀优先保留的 1～2 字后继短语
	maxIndexRawCost    = 1600  // 更稀有的补词仍可精确命中，但不进入前缀/联想索引
	maxSpanNodes       = 24    // Viterbi 非整串区间每跨度最多展开 24 个高频词
	maxFullNodes       = 64    // 覆盖全串的单跨度（仅有 BOS 一个前驱）放宽到 64 条
	costScale          = 400.0 // bigram 未命中回退代价 400 对应 1.0
)

var sylIntern = func() map[string]string {
	m := make(map[string]string, len(baseSyllables))
	for _, s := range baseSyllables {
		m[s] = s
	}
	return m
}()

func internSyl(s string) string {
	if v, ok := sylIntern[s]; ok {
		return v
	}
	return s
}

// Dict 保存系统词库与细胞词库的只读索引（Finalize 后并发只读安全）。
type Dict struct {
	byKey          map[string][]Entry
	byLastPrefix   map[string][]Entry
	bySylPrefix    map[string][]Entry
	byWord         map[string]bool
	byWordBest     map[string]Entry
	phrasePrefix   map[string][]string
	byInitials     map[string][]Entry
	byInitialsPref map[string][]Entry
	bigram         *Bigram
	hasSys         bool
	dirtySort      bool
	maxSyl         int
	nEntry         int
}

func NewDict() *Dict {
	return &Dict{
		byKey:          make(map[string][]Entry),
		byLastPrefix:   make(map[string][]Entry),
		bySylPrefix:    make(map[string][]Entry),
		byWord:         make(map[string]bool),
		byWordBest:     make(map[string]Entry),
		phrasePrefix:   make(map[string][]string),
		byInitials:     make(map[string][]Entry),
		byInitialsPref: make(map[string][]Entry),
	}
}

func (d *Dict) Len() int {
	if d == nil {
		return 0
	}
	return d.nEntry
}

func (d *Dict) MaxSyl() int {
	if d == nil {
		return 0
	}
	return d.maxSyl
}

func (d *Dict) SetBigram(b *Bigram) {
	if d == nil {
		return
	}
	d.bigram = b
}

func (d *Dict) Bigram() *Bigram {
	if d == nil {
		return nil
	}
	return d.bigram
}

func (d *Dict) Add(word string, syls []string, score float64, src int) {
	d.addEntry(word, syls, score, 0, 0, src, false)
}

func (d *Dict) AddSysWord(word string, syls []string, rawCost int, bigramID int) {
	if rawCost <= 0 {
		rawCost = 2046
	}
	d.hasSys = true
	d.addEntry(word, syls, SysCostToScore(rawCost), float64(rawCost), bigramID, SourceSys, true)
}

func (d *Dict) Finalize() {
	if d == nil {
		return
	}
	if d.dirtySort {
		for _, list := range d.byKey {
			if len(list) > 1 {
				sortEntriesDesc(list)
			}
		}
		d.dirtySort = false
	}
	d.rebuildPhrasePrefix()
	d.rebuildInitials()
}

func (d *Dict) rebuildPhrasePrefix() {
	if d == nil {
		return
	}
	idx := make(map[string][]string, 4096)
	for word, ent := range d.byWordBest {
		rs := []rune(word)
		if len(rs) < 2 || len(rs) > 8 {
			continue
		}
		if ent.RawCost > float64(maxIndexRawCost) {
			continue
		}
		maxPref := 4
		if len(rs)-1 < maxPref {
			maxPref = len(rs) - 1
		}
		for n := 1; n <= maxPref; n++ {
			p := string(rs[:n])
			idx[p] = append(idx[p], word)
		}
	}
	for p, words := range idx {
		sort.Slice(words, func(i, j int) bool {
			ci, cj := d.byWordBest[words[i]].RawCost, d.byWordBest[words[j]].RawCost
			if ci != cj {
				return ci < cj
			}
			return words[i] < words[j]
		})
		prefLen := len([]rune(p))
		kept := make([]string, 0, maxPhrasePrefKeep+maxPhraseShortKeep)
		seen := make(map[string]bool, maxPhrasePrefKeep+maxPhraseShortKeep)
		shortN := 0
		for _, word := range words {
			sufLen := len([]rune(word)) - prefLen
			if sufLen < 1 || sufLen > 2 || shortN >= maxPhraseShortKeep {
				continue
			}
			kept = append(kept, word)
			seen[word] = true
			shortN++
		}
		cheapN := 0
		for _, word := range words {
			if cheapN >= maxPhrasePrefKeep {
				break
			}
			if seen[word] {
				continue
			}
			kept = append(kept, word)
			seen[word] = true
			cheapN++
		}
		idx[p] = kept
	}
	d.phrasePrefix = idx
}

func sortEntriesDesc(list []Entry) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].Score != list[j].Score {
			return list[i].Score > list[j].Score
		}
		return list[i].Word < list[j].Word
	})
}

func (d *Dict) addEntry(word string, syls []string, score, rawCost float64, bigramID, src int, bulk bool) {
	if d == nil || word == "" || len(syls) == 0 {
		return
	}
	norm := make([]string, len(syls))
	for i, s := range syls {
		ns := NormalizeSyllable(s)
		if ns == "" {
			return
		}
		norm[i] = internSyl(ns)
	}
	e := Entry{
		Word:     word,
		Syls:     norm,
		Score:    score,
		RawCost:  rawCost,
		BigramID: bigramID,
		Src:      src,
	}
	key := strings.Join(norm, " ")

	existing := d.byKey[key]
	for i := range existing {
		if existing[i].Word == word {
			better := false
			if existing[i].RawCost > 0 && rawCost > 0 {
				better = rawCost < existing[i].RawCost
			} else if existing[i].RawCost == 0 && rawCost > 0 {
				better = true
			} else if existing[i].RawCost == 0 && rawCost == 0 {
				better = score > existing[i].Score
			}
			if better {
				if e.BigramID == 0 {
					e.BigramID = existing[i].BigramID
				}
				existing[i] = e
				if bulk {
					d.dirtySort = true
				} else {
					sortEntriesDesc(existing)
				}
				if prev, ok := d.byWordBest[word]; !ok || e.Score > prev.Score || (e.Score == prev.Score && e.RawCost > 0 && (prev.RawCost == 0 || e.RawCost < prev.RawCost)) {
					d.byWordBest[word] = e
				}
				d.addIndexes(e)
			} else if existing[i].BigramID == 0 && bigramID > 0 {
				existing[i].BigramID = bigramID
				d.addIndexes(existing[i])
			}
			return
		}
	}

	existing = append(existing, e)
	if bulk {
		d.dirtySort = true
	} else if len(existing) > 1 {
		for i := len(existing) - 1; i > 0 && existing[i].Score > existing[i-1].Score; i-- {
			existing[i], existing[i-1] = existing[i-1], existing[i]
		}
	}
	d.byKey[key] = existing
	d.byWord[word] = true
	if prev, ok := d.byWordBest[word]; !ok || e.Score > prev.Score || (e.Score == prev.Score && e.RawCost > 0 && (prev.RawCost == 0 || e.RawCost < prev.RawCost)) {
		d.byWordBest[word] = e
	}
	d.addIndexes(e)
	if len(norm) > d.maxSyl {
		d.maxSyl = len(norm)
	}
	d.nEntry++
}

func (d *Dict) addIndexes(e Entry) {
	if e.RawCost > float64(maxIndexRawCost) {
		return
	}
	n := len(e.Syls)
	lead := ""
	if n > 1 {
		lead = strings.Join(e.Syls[:n-1], " ")
	}
	last := e.Syls[n-1]
	for p := 1; p <= len(last); p++ {
		pk := lead + "\x00" + last[:p]
		d.byLastPrefix[pk] = insertTopEntries(d.byLastPrefix[pk], e, maxPrefixKeep)
	}
	startK := n - maxContExtra
	if startK < 1 {
		startK = 1
	}
	for k := startK; k < n; k++ {
		pk := strings.Join(e.Syls[:k], " ")
		d.bySylPrefix[pk] = insertTopEntries(d.bySylPrefix[pk], e, maxContKeep)
	}
}

func insertTopEntries(list []Entry, e Entry, capLimit int) []Entry {
	for i := range list {
		if list[i].Word == e.Word && sameSyls(list[i].Syls, e.Syls) {
			if e.Score <= list[i].Score {
				if list[i].BigramID == 0 && e.BigramID > 0 {
					list[i].BigramID = e.BigramID
				}
				return list
			}
			list[i] = e
			for i > 0 && list[i].Score > list[i-1].Score {
				list[i], list[i-1] = list[i-1], list[i]
				i--
			}
			return list
		}
	}
	if len(list) == capLimit && e.Score <= list[len(list)-1].Score {
		return list
	}
	list = append(list, e)
	for i := len(list) - 1; i > 0 && list[i].Score > list[i-1].Score; i-- {
		list[i], list[i-1] = list[i-1], list[i]
	}
	if len(list) > capLimit {
		list = list[:capLimit]
	}
	return list
}

func sameSyls(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// joinSylsKey 将音节切片以空格拼接到 buf（若溢出则回退到新分配切片），配合 m[string(b)] 触发编译器零分配查找。
func joinSylsKey(buf []byte, syls []string) []byte {
	need := 0
	for i, s := range syls {
		if i > 0 {
			need++
		}
		need += len(s)
	}
	if need > len(buf) {
		buf = make([]byte, need)
	}
	n := 0
	for i, s := range syls {
		if i > 0 {
			buf[n] = ' '
			n++
		}
		n += copy(buf[n:], s)
	}
	return buf[:n]
}

// joinPrefixKey 将 lead 音节切片与尾部前缀以 "\x00" 拼接到 buf（供 byLastPrefix 零分配查找）。
func joinPrefixKey(buf []byte, lead []string, tail string) []byte {
	need := 1 + len(tail)
	for i, s := range lead {
		if i > 0 {
			need++
		}
		need += len(s)
	}
	if need > len(buf) {
		buf = make([]byte, need)
	}
	n := 0
	for i, s := range lead {
		if i > 0 {
			buf[n] = ' '
			n++
		}
		n += copy(buf[n:], s)
	}
	buf[n] = '\x00'
	n++
	n += copy(buf[n:], tail)
	return buf[:n]
}

// PhraseSuffixes 返回以 prefix 开头的词典短语后缀，供上屏联想优先使用。
func (d *Dict) PhraseSuffixes(prefix string, limit int) []Entry {
	if d == nil || prefix == "" || d.byWordBest == nil {
		return nil
	}
	if limit <= 0 {
		limit = 20
	}
	var out []Entry
	words := d.phrasePrefix[prefix]
	if len(words) == 0 {
		for word := range d.byWordBest {
			if word != prefix && strings.HasPrefix(word, prefix) {
				words = append(words, word)
			}
		}
	}
	for _, word := range words {
		ent, ok := d.byWordBest[word]
		if !ok || word == prefix || !strings.HasPrefix(word, prefix) {
			continue
		}
		suf := strings.TrimPrefix(word, prefix)
		if suf == "" {
			continue
		}
		item := Entry{Word: suf, Score: ent.Score, RawCost: ent.RawCost, Src: ent.Src}
		if sufEnt, ok := d.byWordBest[suf]; ok {
			item.Syls = sufEnt.Syls
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].RawCost > 0 && out[j].RawCost > 0 && out[i].RawCost != out[j].RawCost {
			return out[i].RawCost < out[j].RawCost
		}
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Word < out[j].Word
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// LookupWord 返回该词面当前最高分词条，供联想反查拼音。
func (d *Dict) LookupWord(word string) (Entry, bool) {
	if d == nil || word == "" || d.byWordBest == nil {
		return Entry{}, false
	}
	e, ok := d.byWordBest[word]
	return e, ok
}

// LookupExact 返回音节完全匹配的词条（按词频降序）。
func (d *Dict) LookupExact(syls []string) []Entry {
	if d == nil || len(syls) == 0 {
		return nil
	}
	var stack [128]byte
	return d.byKey[string(joinSylsKey(stack[:], syls))]
}

func (d *Dict) lookup(syls []string, partial, enableFuzzy bool) []Entry {
	if d == nil || len(syls) == 0 {
		return nil
	}
	var stack [128]byte
	if !partial {
		return d.byKey[string(joinSylsKey(stack[:], syls))]
	}
	lead := syls[:len(syls)-1]
	typed := syls[len(syls)-1]
	exact := d.byLastPrefix[string(joinPrefixKey(stack[:], lead, typed))]
	if !enableFuzzy || len(typed) < 2 {
		return exact
	}
	alts := FuzzyOf(typed)
	var out []Entry
	for _, alt := range alts {
		if len(alt) < len(typed) {
			continue
		}
		if hits := d.byLastPrefix[string(joinPrefixKey(stack[:], lead, alt))]; len(hits) > 0 {
			if out == nil && len(exact) > 0 {
				out = make([]Entry, 0, len(exact)+len(hits))
				out = append(out, exact...)
			}
			out = append(out, hits...)
		}
	}
	if out == nil {
		return exact
	}
	return out
}

func (d *Dict) lookupCont(syls []string) []Entry {
	if d == nil || len(syls) == 0 {
		return nil
	}
	var stack [128]byte
	return d.bySylPrefix[string(joinSylsKey(stack[:], syls))]
}

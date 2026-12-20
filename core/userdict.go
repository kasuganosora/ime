package imecore

// userdict.go — 线程安全的用户自学习词库（多音字保留 + O(1) 哈希索引 + LRU 排序 + 原子文件持久化）。

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

type UserWord struct {
	Word  string
	Syls  []string
	Count int
	seq   uint64
}

type UserDict struct {
	mu           sync.RWMutex
	words        map[string]*UserWord   // key = word + "\x00" + pinyin
	byKey        map[string][]*UserWord // 精确拼音 -> 词条
	byLastPrefix map[string][]*UserWord // lead+"\x00"+tailPrefix -> 词条
	bySylPrefix  map[string][]*UserWord // 前 k 个音节 -> 更长词条（续写）
	maxWordCount map[string]int         // word -> 最大使用次数（供 MLP 特征 O(1) 查询）
	dirtyKey     map[string]bool        // 延迟重排标记（byKey）
	dirtyPrefix  map[string]bool        // 延迟重排标记（byLastPrefix）
	dirtyCont    map[string]bool        // 延迟重排标记（bySylPrefix）
	nextSeq      uint64
	maxSyl       int
}

func NewUserDict() *UserDict {
	return &UserDict{
		words:        make(map[string]*UserWord),
		byKey:        make(map[string][]*UserWord),
		byLastPrefix: make(map[string][]*UserWord),
		bySylPrefix:  make(map[string][]*UserWord),
		maxWordCount: make(map[string]int),
		dirtyKey:     make(map[string]bool),
		dirtyPrefix:  make(map[string]bool),
		dirtyCont:    make(map[string]bool),
	}
}

func userWordKey(word string, syls []string) string {
	return word + "\x00" + strings.Join(syls, " ")
}

func (u *UserDict) Len() int {
	if u == nil {
		return 0
	}
	u.mu.RLock()
	defer u.mu.RUnlock()
	return len(u.words)
}

func (u *UserDict) MaxSyl() int {
	if u == nil {
		return 0
	}
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.maxSyl
}

// WordCount 并发安全地查询单个词的最大使用次数（O(1)，零分配）。
func (u *UserDict) WordCount(word string) int {
	if u == nil || word == "" {
		return 0
	}
	u.mu.RLock()
	c := u.maxWordCount[word]
	u.mu.RUnlock()
	return c
}

// snapshotWordCounts 并发安全地导出「词 → 最大使用次数」快照。
func (u *UserDict) snapshotWordCounts() map[string]int {
	if u == nil {
		return nil
	}
	u.mu.RLock()
	defer u.mu.RUnlock()
	if len(u.maxWordCount) == 0 {
		return nil
	}
	out := make(map[string]int, len(u.maxWordCount))
	for k, v := range u.maxWordCount {
		out[k] = v
	}
	return out
}

func (u *UserDict) Learn(word string, syls []string) {
	u.learnCount(word, syls, 1)
}

func (u *UserDict) learnCount(word string, syls []string, delta int) {
	if u == nil || word == "" || len(syls) == 0 || delta <= 0 || strings.ContainsAny(word, "\x00\t\r\n") {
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
	pyKey := strings.Join(norm, " ")
	k := word + "\x00" + pyKey

	u.mu.Lock()
	defer u.mu.Unlock()
	u.nextSeq++
	if w, ok := u.words[k]; ok {
		w.Count += delta
		w.seq = u.nextSeq
		if w.Count > u.maxWordCount[word] {
			u.maxWordCount[word] = w.Count
		}
		u.markDirtyLocked(norm, pyKey)
		return
	}

	w := &UserWord{Word: word, Syls: norm, Count: delta, seq: u.nextSeq}
	u.words[k] = w
	if w.Count > u.maxWordCount[word] {
		u.maxWordCount[word] = w.Count
	}
	if len(norm) > u.maxSyl {
		u.maxSyl = len(norm)
	}

	u.byKey[pyKey] = append(u.byKey[pyKey], w)
	u.dirtyKey[pyKey] = true

	lead := ""
	if len(norm) > 1 {
		lead = strings.Join(norm[:len(norm)-1], " ")
	}
	last := norm[len(norm)-1]
	for plen := 1; plen <= len(last); plen++ {
		pk := lead + "\x00" + last[:plen]
		u.byLastPrefix[pk] = append(u.byLastPrefix[pk], w)
		u.dirtyPrefix[pk] = true
	}
	for kLen := 1; kLen < len(norm); kLen++ {
		if len(norm)-kLen > maxContExtra {
			continue
		}
		ck := strings.Join(norm[:kLen], " ")
		u.bySylPrefix[ck] = append(u.bySylPrefix[ck], w)
		u.dirtyCont[ck] = true
	}
}

func (u *UserDict) markDirtyLocked(norm []string, pyKey string) {
	u.dirtyKey[pyKey] = true
	lead := ""
	if len(norm) > 1 {
		lead = strings.Join(norm[:len(norm)-1], " ")
	}
	last := norm[len(norm)-1]
	for plen := 1; plen <= len(last); plen++ {
		u.dirtyPrefix[lead+"\x00"+last[:plen]] = true
	}
	for kLen := 1; kLen < len(norm); kLen++ {
		if len(norm)-kLen > maxContExtra {
			continue
		}
		u.dirtyCont[strings.Join(norm[:kLen], " ")] = true
	}
}

func sortUserBucketDesc(list []*UserWord, nextSeq uint64) {
	sort.Slice(list, func(i, j int) bool {
		si := userScore(list[i].Count, list[i].seq, nextSeq)
		sj := userScore(list[j].Count, list[j].seq, nextSeq)
		if si != sj {
			return si > sj
		}
		return list[i].seq > list[j].seq
	})
}

func (u *UserDict) ensureSortedBucket(m map[string][]*UserWord, dirty map[string]bool, key string) []*UserWord {
	u.mu.RLock()
	list := m[key]
	isDirty := dirty[key]
	u.mu.RUnlock()
	if len(list) == 0 || !isDirty {
		return list
	}
	u.mu.Lock()
	list = m[key]
	if dirty[key] {
		if len(list) > 1 {
			sortUserBucketDesc(list, u.nextSeq)
		}
		delete(dirty, key)
	}
	u.mu.Unlock()
	return list
}

func (u *UserDict) Lookup(syls []string, partial bool) []Entry {
	return u.lookupLimit(syls, partial, true, 0)
}

func (u *UserDict) lookup(syls []string, partial, enableFuzzy bool) []Entry {
	return u.lookupLimit(syls, partial, enableFuzzy, 0)
}

func (u *UserDict) lookupLimit(syls []string, partial, enableFuzzy bool, limit int) []Entry {
	if u == nil || len(syls) == 0 {
		return nil
	}
	u.mu.RLock()
	empty := len(u.words) == 0
	u.mu.RUnlock()
	if empty {
		return nil
	}

	var stack [128]byte
	if !partial {
		pyKey := joinSylsKey(stack[:], syls)
		// Fast path: check if key exists under RLock without allocating string if possible.
		u.mu.RLock()
		list := u.byKey[string(pyKey)]
		isDirty := u.dirtyKey[string(pyKey)]
		nextSeq := u.nextSeq
		if len(list) == 0 {
			u.mu.RUnlock()
			return nil
		}
		if !isDirty {
			n := len(list)
			if limit > 0 && n > limit {
				n = limit
			}
			out := make([]Entry, n)
			for i := 0; i < n; i++ {
				uw := list[i]
				out[i] = Entry{Word: uw.Word, Syls: uw.Syls, Score: userScore(uw.Count, uw.seq, nextSeq), Src: SourceUser}
			}
			u.mu.RUnlock()
			return out
		}
		u.mu.RUnlock()

		keyStr := string(pyKey)
		u.ensureSortedBucket(u.byKey, u.dirtyKey, keyStr)
		u.mu.RLock()
		list = u.byKey[keyStr]
		nextSeq = u.nextSeq
		n := len(list)
		if limit > 0 && n > limit {
			n = limit
		}
		out := make([]Entry, n)
		for i := 0; i < n; i++ {
			uw := list[i]
			out[i] = Entry{Word: uw.Word, Syls: uw.Syls, Score: userScore(uw.Count, uw.seq, nextSeq), Src: SourceUser}
		}
		u.mu.RUnlock()
		return out
	}

	// Partial match on last syllable (+ optional fuzzy variants)
	typed := syls[len(syls)-1]
	appendBucket := func(out []Entry, lastPart string) []Entry {
		pk := joinPrefixKey(stack[:], syls[:len(syls)-1], lastPart)
		u.mu.RLock()
		list := u.byLastPrefix[string(pk)]
		isDirty := u.dirtyPrefix[string(pk)]
		nextSeq := u.nextSeq
		if len(list) == 0 {
			u.mu.RUnlock()
			return out
		}
		if !isDirty {
			n := len(list)
			if limit > 0 && n > limit {
				n = limit
			}
			for i := 0; i < n; i++ {
				uw := list[i]
				out = append(out, Entry{Word: uw.Word, Syls: uw.Syls, Score: userScore(uw.Count, uw.seq, nextSeq), Src: SourceUser})
			}
			u.mu.RUnlock()
			return out
		}
		u.mu.RUnlock()

		pkStr := string(pk)
		u.ensureSortedBucket(u.byLastPrefix, u.dirtyPrefix, pkStr)
		u.mu.RLock()
		list = u.byLastPrefix[pkStr]
		nextSeq = u.nextSeq
		n := len(list)
		if limit > 0 && n > limit {
			n = limit
		}
		for i := 0; i < n; i++ {
			uw := list[i]
			out = append(out, Entry{Word: uw.Word, Syls: uw.Syls, Score: userScore(uw.Count, uw.seq, nextSeq), Src: SourceUser})
		}
		u.mu.RUnlock()
		return out
	}

	out := appendBucket(nil, typed)
	if enableFuzzy && len(typed) >= 2 {
		for _, alt := range FuzzyOf(typed) {
			if len(alt) < len(typed) {
				continue
			}
			out = appendBucket(out, alt)
		}
	}
	if limit > 0 && len(out) > limit {
		sortEntriesDesc(out)
		out = out[:limit]
	}
	return out
}

func (u *UserDict) LookupCont(syls []string) []Entry {
	return u.lookupContLimit(syls, 0)
}

func (u *UserDict) lookupContLimit(syls []string, limit int) []Entry {
	if u == nil || len(syls) == 0 {
		return nil
	}
	u.mu.RLock()
	empty := len(u.words) == 0
	u.mu.RUnlock()
	if empty {
		return nil
	}

	var stack [128]byte
	ck := joinSylsKey(stack[:], syls)
	u.mu.RLock()
	list := u.bySylPrefix[string(ck)]
	isDirty := u.dirtyCont[string(ck)]
	nextSeq := u.nextSeq
	if len(list) == 0 {
		u.mu.RUnlock()
		return nil
	}
	if !isDirty {
		n := len(list)
		if limit > 0 && n > limit {
			n = limit
		}
		out := make([]Entry, n)
		for i := 0; i < n; i++ {
			uw := list[i]
			out[i] = Entry{Word: uw.Word, Syls: uw.Syls, Score: userScore(uw.Count, uw.seq, nextSeq), Src: SourceUser}
		}
		u.mu.RUnlock()
		return out
	}
	u.mu.RUnlock()

	ckStr := string(ck)
	u.ensureSortedBucket(u.bySylPrefix, u.dirtyCont, ckStr)
	u.mu.RLock()
	list = u.bySylPrefix[ckStr]
	nextSeq = u.nextSeq
	n := len(list)
	if limit > 0 && n > limit {
		n = limit
	}
	out := make([]Entry, n)
	for i := 0; i < n; i++ {
		uw := list[i]
		out[i] = Entry{Word: uw.Word, Syls: uw.Syls, Score: userScore(uw.Count, uw.seq, nextSeq), Src: SourceUser}
	}
	u.mu.RUnlock()
	return out
}

// SaveFile 以原子方式（写临时文件后 rename）将用户词库按 LRU 顺序持久化为 UTF-8 TSV。
func (u *UserDict) SaveFile(path string) error {
	if u == nil {
		return fmt.Errorf("userdict: nil UserDict")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("userdict: mkdir %s: %w", dir, err)
	}

	u.mu.RLock()
	items := make([]*UserWord, 0, len(u.words))
	for _, uw := range u.words {
		items = append(items, uw)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].seq < items[j].seq })
	lines := make([]string, 0, len(items)+1)
	lines = append(lines, "# imecore userdict v1")
	for _, uw := range items {
		lines = append(lines, fmt.Sprintf("%s\t%s\t%d", uw.Word, strings.Join(uw.Syls, " "), uw.Count))
	}
	u.mu.RUnlock()

	tmp, err := os.CreateTemp(dir, ".imecore-userdict-*.tmp")
	if err != nil {
		return fmt.Errorf("userdict: create temp: %w", err)
	}
	tmpPath := tmp.Name()
	bw := bufio.NewWriter(tmp)
	for _, ln := range lines {
		if _, err := bw.WriteString(ln + "\n"); err != nil {
			tmp.Close()
			os.Remove(tmpPath)
			return err
		}
	}
	if err := bw.Flush(); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("userdict: rename to %s: %w", path, err)
	}
	return nil
}

// LoadFile 从 TSV 文件加载持久化用户词库（保持文件中的 LRU 顺序）。
func (u *UserDict) LoadFile(path string) (int, error) {
	if u == nil {
		return 0, fmt.Errorf("userdict: nil UserDict")
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, fmt.Errorf("userdict: open %s: %w", path, err)
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	loaded := 0
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 3 {
			continue
		}
		word := strings.TrimSpace(parts[0])
		syls := strings.Fields(parts[1])
		cnt, err := strconv.Atoi(strings.TrimSpace(parts[2]))
		if err != nil || cnt <= 0 || word == "" || len(syls) == 0 {
			continue
		}
		u.learnCount(word, syls, cnt)
		loaded++
	}
	if err := sc.Err(); err != nil {
		return loaded, err
	}
	return loaded, nil
}

func userScore(count int, seq, nextSeq uint64) float64 {
	if count > 200 {
		count = 200
	}
	var age uint64
	if nextSeq > seq {
		age = nextSeq - seq
	}
	recency := 0.5 / (1.0 + float64(age)*1e-3)
	return 120 + float64(count) + recency
}

package imecore

import (
	"container/heap"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	DefaultUserCapacity = 50000
	userBaseScore       = 120
	pinScore            = 1000
	frequencyHalfLife   = 30 * 24 * time.Hour
	recentWindow        = 10 * time.Minute
	maxContexts         = 8
)

type UserWord struct {
	Word        string
	Syls        []string
	Count       int // lifetime selections, independent of the decaying ranking weight
	Pinned      bool
	LastUsed    int64 // Unix seconds
	Weight      float64
	Contexts    map[string]float64
	seq         uint64
	heapIndex   int
	retainUntil float64
}

func (w *UserWord) decay(now int64) float64 {
	age := max(0, now-w.LastUsed)
	return math.Exp2(-float64(age) / frequencyHalfLife.Seconds())
}

func (w *UserWord) score(now int64, seq uint64) float64 {
	if w.Pinned {
		return pinScore
	}
	age := max(0, now-w.LastUsed)
	// Keep short-term recall bounded so a single choice cannot permanently
	// displace a frequently used alternative.
	recent := 4 * max(0, 1-float64(age)/recentWindow.Seconds())
	return userBaseScore + min(200, w.Weight*w.decay(now)) + recent/(1+float64(seq-w.seq))
}

// The oldest entry wins eviction ties. Each doubling of effective frequency
// buys a week of protection; recency eventually wins even for very hot words.
type evictionQueue []*UserWord

func (q evictionQueue) Len() int { return len(q) }
func (q evictionQueue) Less(i, j int) bool {
	if q[i].retainUntil == q[j].retainUntil {
		return q[i].seq < q[j].seq
	}
	return q[i].retainUntil < q[j].retainUntil
}
func (q evictionQueue) Swap(i, j int) {
	q[i], q[j] = q[j], q[i]
	q[i].heapIndex = i
	q[j].heapIndex = j
}
func (q *evictionQueue) Push(v any) {
	w := v.(*UserWord)
	w.heapIndex = len(*q)
	*q = append(*q, w)
}
func (q *evictionQueue) Pop() any {
	i := len(*q) - 1
	w := (*q)[i]
	(*q)[i] = nil
	*q = (*q)[:i]
	w.heapIndex = -1
	return w
}

type userBucket struct {
	items       []*UserWord
	sortedUntil int64
	revision    uint64
}

type userIndex map[string]*userBucket

type UserDict struct {
	mu           sync.RWMutex
	words        map[string]*UserWord
	byKey        userIndex
	byLastPrefix userIndex
	bySylPrefix  userIndex
	byInput      userIndex
	byInitials   userIndex
	byWord       userIndex
	byContext    userIndex
	lengths      map[int]int
	nextSeq      uint64
	maxSyl       int
	capacity     int
	victims      evictionQueue
	now          func() time.Time
	// pending is allocated only for a dictionary with an active writer.
	pending map[string]bool
	store   userStore
}

func NewUserDict() *UserDict {
	return &UserDict{
		words: make(map[string]*UserWord), byKey: userIndex{}, byLastPrefix: userIndex{},
		bySylPrefix: userIndex{}, byInput: userIndex{}, byInitials: userIndex{}, byWord: userIndex{}, byContext: userIndex{},
		lengths: make(map[int]int), capacity: DefaultUserCapacity, now: time.Now,
	}
}

func userWordKey(word string, syls []string) string {
	return word + "\x00" + strings.Join(syls, " ")
}

func normalizeReading(word string, syls []string) []string {
	if word == "" || len(syls) == 0 || strings.ContainsAny(word, "\x00\t\r\n") || !utf8.ValidString(word) {
		return nil
	}
	norm := make([]string, len(syls))
	for i, syl := range syls {
		if strings.ContainsAny(syl, "\x00\t\r\n") {
			return nil
		}
		ns := NormalizeSyllable(syl)
		if ns == "" || strings.Contains(ns, " ") || !utf8.ValidString(ns) {
			return nil
		}
		norm[i] = internSyl(ns)
	}
	return norm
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

// WordCount reports the largest lifetime count across readings of word.
func (u *UserDict) WordCount(word string) int {
	if u == nil {
		return 0
	}
	u.mu.RLock()
	defer u.mu.RUnlock()
	var count int
	if b := u.byWord[word]; b != nil {
		for _, w := range b.items {
			count = max(count, w.Count)
		}
	}
	return count
}

func (u *UserDict) effectiveCount(word string) int {
	if u == nil {
		return 0
	}
	u.mu.RLock()
	defer u.mu.RUnlock()
	var best float64
	if b := u.byWord[word]; b != nil {
		now := u.now().Unix()
		for _, w := range b.items {
			best = max(best, w.Weight*w.decay(now))
		}
	}
	return int(math.Round(best))
}

// SetCapacity includes pinned words in the limit and never discards a pin.
func (u *UserDict) SetCapacity(n int) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if n < 1 || n < len(u.words)-len(u.victims) {
		return false
	}
	u.capacity = n
	for len(u.words) > n {
		u.removeLocked(u.victims[0])
	}
	return true
}

func (u *UserDict) Learn(word string, syls []string) {
	u.LearnWithContext("", word, syls)
}

// LearnWithContext stores at most one segmented Han token per selection.
// Application names, whole text fields and Latin input are never context keys.
func (u *UserDict) LearnWithContext(prev, word string, syls []string) {
	if u == nil {
		return
	}
	norm := normalizeReading(word, syls)
	if norm == nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	w := u.words[userWordKey(word, norm)]
	if w == nil {
		w = &UserWord{Word: word, Syls: norm, heapIndex: -1}
		if !u.insertLocked(w) {
			return
		}
	}
	now := u.now().Unix()
	decay := w.decay(now)
	w.Weight = w.Weight*decay + 1
	for key, n := range w.Contexts {
		w.Contexts[key] = n * decay
	}
	if prev != "" && prev != word && utf8.RuneCountInString(prev) <= 8 && strings.IndexFunc(prev, func(r rune) bool { return !unicode.Is(unicode.Han, r) }) < 0 {
		u.learnContextLocked(w, prev)
	}
	w.LastUsed = now
	w.Count++
	u.nextSeq++
	w.seq = u.nextSeq
	u.updateLocked(w)
}

func (u *UserDict) learnContextLocked(w *UserWord, prev string) {
	if w.Contexts == nil {
		w.Contexts = make(map[string]float64)
	}
	if _, ok := w.Contexts[prev]; !ok {
		if len(w.Contexts) >= maxContexts {
			weak := ""
			for k, n := range w.Contexts {
				if weak == "" || n < w.Contexts[weak] || n == w.Contexts[weak] && k < weak {
					weak = k
				}
			}
			delete(w.Contexts, weak)
			u.byContext.remove(weak, w)
		}
		u.byContext.add(prev, w)
	}
	w.Contexts[prev]++
}

func (m userIndex) add(k string, w *UserWord) {
	b := m[k]
	if b == nil {
		b = &userBucket{}
		m[k] = b
	}
	b.items = append(b.items, w)
	b.sortedUntil = 0
}

func (m userIndex) remove(k string, w *UserWord) {
	b := m[k]
	i := slices.Index(b.items, w)
	if i < 0 {
		return
	}
	last := len(b.items) - 1
	b.items[i] = b.items[last]
	b.items[last] = nil
	b.items = b.items[:last]
	b.sortedUntil = 0
	if last == 0 {
		delete(m, k)
	}
}

// All mutations use the same set of secondary indexes, including eviction.
func (u *UserDict) indexes(w *UserWord, visit func(userIndex, string, *UserWord)) {
	s := w.Syls
	visit(u.byWord, w.Word, w)
	visit(u.byKey, strings.Join(s, " "), w)
	visit(u.byInput, strings.Join(s, ""), w)
	ini := syllableInitials(s)
	for n := 2; n <= len(ini); n++ {
		visit(u.byInitials, ini[:n], w)
	}
	last := s[len(s)-1]
	lead := strings.Join(s[:len(s)-1], " ") + "\x00"
	for i := 1; i <= len(last); i++ {
		visit(u.byLastPrefix, lead+last[:i], w)
	}
	for i := max(1, len(s)-maxContExtra); i < len(s); i++ {
		visit(u.bySylPrefix, strings.Join(s[:i], " "), w)
	}
	for k := range w.Contexts {
		visit(u.byContext, k, w)
	}
}

func (u *UserDict) insertLocked(w *UserWord) bool {
	if len(u.words) >= u.capacity {
		if len(u.victims) == 0 {
			return false
		}
		u.removeLocked(u.victims[0])
	}
	u.words[userWordKey(w.Word, w.Syls)] = w
	u.lengths[len(w.Syls)]++
	u.maxSyl = max(u.maxSyl, len(w.Syls))
	u.indexes(w, userIndex.add)
	return true
}

func (u *UserDict) removeLocked(w *UserWord) {
	if w.heapIndex >= 0 {
		heap.Remove(&u.victims, w.heapIndex)
	}
	key := userWordKey(w.Word, w.Syls)
	delete(u.words, key)
	u.indexes(w, userIndex.remove)
	u.lengths[len(w.Syls)]--
	for u.maxSyl > 0 && u.lengths[u.maxSyl] == 0 {
		u.maxSyl--
	}
	if u.pending != nil {
		u.pending[key] = true
	}
}

func (u *UserDict) updateLocked(w *UserWord) {
	w.retainUntil = float64(w.LastUsed) + math.Log2(max(1, w.Weight))*7*86400
	switch {
	case w.Pinned && w.heapIndex >= 0:
		heap.Remove(&u.victims, w.heapIndex)
	case !w.Pinned && w.heapIndex < 0:
		heap.Push(&u.victims, w)
	case !w.Pinned:
		heap.Fix(&u.victims, w.heapIndex)
	}
	u.indexes(w, func(m userIndex, k string, _ *UserWord) { m[k].sortedUntil = 0 })
	if u.pending != nil {
		u.pending[userWordKey(w.Word, w.Syls)] = true
	}
}

func (u *UserDict) Delete(word string, syls []string) bool {
	key := userWordKey(word, normalizeReading(word, syls))
	u.mu.Lock()
	defer u.mu.Unlock()
	w := u.words[key]
	if w == nil {
		return false
	}
	u.removeLocked(w)
	return true
}

func (u *UserDict) IsPinned(word string, syls []string) bool {
	key := userWordKey(word, normalizeReading(word, syls))
	u.mu.RLock()
	defer u.mu.RUnlock()
	w := u.words[key]
	return w != nil && w.Pinned
}

// SetPinned allows one pin per full spelling. A system candidate is copied
// into the personal dictionary on first pin; unpinning retains its history.
func (u *UserDict) SetPinned(word string, syls []string, pin bool) bool {
	norm := normalizeReading(word, syls)
	if norm == nil {
		return false
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	w := u.words[userWordKey(word, norm)]
	if pin {
		if b := u.byInput[strings.Join(norm, "")]; b != nil {
			for _, other := range b.items {
				if other.Pinned && other != w {
					u.unpinLocked(other)
					break
				}
			}
		}
	}
	if w == nil {
		if !pin {
			return false
		}
		u.nextSeq++
		w = &UserWord{Word: word, Syls: norm, seq: u.nextSeq, heapIndex: -1, LastUsed: u.now().Unix()}
		if !u.insertLocked(w) {
			return false
		}
	}
	if !pin {
		if !w.Pinned {
			return false
		}
		u.unpinLocked(w)
	} else {
		w.Pinned = true
		u.updateLocked(w)
	}
	return true
}

func (u *UserDict) unpinLocked(w *UserWord) {
	if w.Count == 0 {
		u.removeLocked(w)
		return
	}
	w.Pinned = false
	u.updateLocked(w)
}

func (u *UserDict) bucket(index userIndex, key string, limit int) []Entry {
	u.mu.RLock()
	b := index[key]
	if b == nil {
		u.mu.RUnlock()
		return nil
	}
	now := u.now().Unix()
	if len(b.items) > 1 && (b.sortedUntil <= now || b.revision != u.nextSeq) {
		u.mu.RUnlock()
		u.mu.Lock()
		defer u.mu.Unlock()
		b = index[key]
		if b == nil {
			return nil
		}
		if b.sortedUntil <= now || b.revision != u.nextSeq {
			sort.Slice(b.items, func(i, j int) bool {
				a, z := b.items[i], b.items[j]
				x, y := a.score(now, u.nextSeq), z.score(now, u.nextSeq)
				if x != y {
					return x > y
				}
				return a.seq > z.seq
			})
			b.sortedUntil = now + 60
			b.revision = u.nextSeq
		}
	} else {
		defer u.mu.RUnlock()
	}
	n := len(b.items)
	if limit > 0 {
		n = min(n, limit)
	}
	out := make([]Entry, n)
	for i, w := range b.items[:n] {
		out[i] = Entry{Word: w.Word, Syls: w.Syls, Score: w.score(now, u.nextSeq), Src: SourceUser}
	}
	return out
}

func (u *UserDict) Lookup(syls []string, partial bool) []Entry {
	return u.lookupOptsLimit(syls, partial, true, true, 0)
}
func (u *UserDict) lookup(syls []string, partial, enableFuzzy bool) []Entry {
	return u.lookupOptsLimit(syls, partial, enableFuzzy, enableFuzzy, 0)
}
func (u *UserDict) lookupLimit(syls []string, partial, enableFuzzy bool, limit int) []Entry {
	return u.lookupOptsLimit(syls, partial, enableFuzzy, enableFuzzy, limit)
}
func (u *UserDict) lookupOptsLimit(syls []string, partial, enableFuzzy, enablePhoneticCor bool, limit int) []Entry {
	if u == nil || len(syls) == 0 {
		return nil
	}
	if !partial {
		return u.bucket(u.byKey, strings.Join(syls, " "), limit)
	}
	typed := syls[len(syls)-1]
	lead := strings.Join(syls[:len(syls)-1], " ") + "\x00"
	out := u.bucket(u.byLastPrefix, lead+typed, limit)
	if len(typed) >= 2 {
		for _, alt := range prefixLookupAlts(typed, enableFuzzy, enablePhoneticCor) {
			if len(alt) >= len(typed) {
				out = append(out, u.bucket(u.byLastPrefix, lead+alt, limit)...)
			}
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
	return u.bucket(u.bySylPrefix, strings.Join(syls, " "), limit)
}

package japanese

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/kasuganosora/ime/core/ja"
	"github.com/kasuganosora/ime/internal/fileutil"
)

const (
	userDictHeader         = "# sora-ja-user-dict v1"
	userBigramPrefix       = "@bigram"
	maxUserDictBytes       = 16 << 20
	maxUserDictEntries     = 50000
	maxUserBigrams         = 20000
	defaultUserDictMaxCost = 3500
)

// UserEntry records learned frequency, recency, and POS class for one
// (reading, surface) conversion choice.
type UserEntry struct {
	Reading  string
	Surface  string
	Count    uint32
	LastUsed int64 // Unix seconds
	Pinned   bool
	Lid      int
	Rid      int
}

// UserBigram records a learned sequential surface transition prev -> next for
// contextual ranking and post-commit next-word association.
type UserBigram struct {
	Prev     string
	Next     string
	Count    uint32
	LastUsed int64 // Unix seconds
}

// UserDict is an independent Japanese user learning dictionary persisted to
// ja_user.dict (separate from Chinese user.dict). It implements ja.Lexicon,
// ja.AppendLexicon, and CandidateRewriter so learned choices both enter lattice
// decoding and boost matching candidates, while respecting Session.private.
type UserDict struct {
	mu          sync.RWMutex
	path        string
	byKey       map[string]map[string]*UserEntry  // reading -> surface -> entry
	surfReading map[string]string                 // surface -> most recent reading
	bigrams     map[string]map[string]*UserBigram // prevSurface -> nextSurface -> bigram
	total       atomic.Int32
	bigramTotal atomic.Int32
	epoch       atomic.Uint64
	dirty       bool
	nowFunc     func() time.Time
}

// NewUserDict creates an in-memory Japanese user dictionary bound to path (which
// may be empty for ephemeral/test usage). Call Load() to read an existing file.
func NewUserDict(path string) *UserDict {
	return &UserDict{
		path:        path,
		byKey:       make(map[string]map[string]*UserEntry),
		surfReading: make(map[string]string),
		bigrams:     make(map[string]map[string]*UserBigram),
		nowFunc:     time.Now,
	}
}

// Epoch returns a monotonic counter incremented on every UserDict mutation.
func (u *UserDict) Epoch() uint64 {
	if u == nil {
		return 0
	}
	return u.epoch.Load()
}

// Path returns the configured persistence path.
func (u *UserDict) Path() string {
	if u == nil {
		return ""
	}
	return u.path
}

// Entries returns the total number of stored (reading, surface) pairs.
func (u *UserDict) Entries() int {
	if u == nil {
		return 0
	}
	return int(u.total.Load())
}

// IsEmpty implements ja.EmptyLexicon without acquiring RWMutex.
func (u *UserDict) IsEmpty() bool {
	return u == nil || u.total.Load() == 0
}

// Bigrams returns the total number of stored sequential surface bigrams.
func (u *UserDict) Bigrams() int {
	if u == nil {
		return 0
	}
	return int(u.bigramTotal.Load())
}

// RecordBigram records a sequential transition prevSurface -> nextSurface.
// Callers must skip this in private/incognito sessions.
func (u *UserDict) RecordBigram(prevSurface, nextSurface string) {
	if u == nil || prevSurface == "" || nextSurface == "" {
		return
	}
	if !utf8.ValidString(prevSurface) || !utf8.ValidString(nextSurface) ||
		strings.ContainsAny(prevSurface, "\t\r\n\x00") || strings.ContainsAny(nextSurface, "\t\r\n\x00") {
		return
	}
	if utf8.RuneCountInString(prevSurface) > 32 || utf8.RuneCountInString(nextSurface) > 32 {
		return
	}
	now := u.nowFunc().Unix()
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.bigrams == nil {
		u.bigrams = make(map[string]map[string]*UserBigram)
	}
	bucket := u.bigrams[prevSurface]
	if bucket == nil {
		if u.bigramTotal.Load() >= maxUserBigrams {
			return
		}
		bucket = make(map[string]*UserBigram, 4)
		u.bigrams[prevSurface] = bucket
	}
	if b, exists := bucket[nextSurface]; exists {
		if b.Count < math.MaxUint32 {
			b.Count++
		}
		b.LastUsed = now
		u.dirty = true
		u.epoch.Add(1)
		return
	}
	if u.bigramTotal.Load() >= maxUserBigrams {
		return
	}
	bucket[nextSurface] = &UserBigram{
		Prev:     prevSurface,
		Next:     nextSurface,
		Count:    1,
		LastUsed: now,
	}
	u.bigramTotal.Add(1)
	u.dirty = true
	u.epoch.Add(1)
}

func (u *UserDict) bigramScore(b *UserBigram, now int64) float64 {
	ageHours := float64(now-b.LastUsed) / 3600.0
	if ageHours < 0 {
		ageHours = 0
	}
	return math.Log2(float64(b.Count)+1)*2.0 + 1.0/(1.0+ageHours/48.0)
}

// PredictNext returns up to limit learned next surfaces following prevSurface,
// ordered by frequency and recency.
func (u *UserDict) PredictNext(prevSurface string, limit int) []string {
	items := u.predictNextItems(prevSurface, limit)
	if len(items) == 0 {
		return nil
	}
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Surface
	}
	return out
}

func (u *UserDict) predictNextItems(prevSurface string, limit int) []continuationItem {
	if u == nil || prevSurface == "" || limit <= 0 || u.bigramTotal.Load() == 0 {
		return nil
	}
	u.mu.RLock()
	bucket := u.bigrams[prevSurface]
	if len(bucket) == 0 {
		u.mu.RUnlock()
		return nil
	}
	type bgWithRead struct {
		bg      UserBigram
		reading string
	}
	list := make([]bgWithRead, 0, len(bucket))
	for _, b := range bucket {
		list = append(list, bgWithRead{bg: *b, reading: u.surfReading[b.Next]})
	}
	u.mu.RUnlock()

	now := u.nowFunc().Unix()
	sort.Slice(list, func(i, j int) bool {
		si := u.bigramScore(&list[i].bg, now)
		sj := u.bigramScore(&list[j].bg, now)
		if si != sj {
			return si > sj
		}
		if list[i].bg.LastUsed != list[j].bg.LastUsed {
			return list[i].bg.LastUsed > list[j].bg.LastUsed
		}
		return list[i].bg.Next < list[j].bg.Next
	})
	if len(list) > limit {
		list = list[:limit]
	}
	out := make([]continuationItem, len(list))
	for i, b := range list {
		out[i] = continuationItem{Surface: b.bg.Next, Reading: b.reading}
	}
	return out
}

func (u *UserDict) predictNextMatchingPrefix(prevSurface, readingPrefix string, limit int) []continuationItem {
	if u == nil || prevSurface == "" || readingPrefix == "" || limit <= 0 || u.bigramTotal.Load() == 0 {
		return nil
	}
	all := u.predictNextItems(prevSurface, limit*4)
	if len(all) == 0 {
		return nil
	}
	var out []continuationItem
	for _, it := range all {
		if it.Reading != "" && strings.HasPrefix(it.Reading, readingPrefix) {
			out = append(out, it)
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}

// SearchPrefix returns up to limit learned entries whose reading strictly
// extends prefix, ordered by pinned flag then lowest entry cost.
func (u *UserDict) SearchPrefix(prefix string, limit int) []UserEntry {
	if u == nil || prefix == "" || limit <= 0 {
		return nil
	}
	u.mu.RLock()
	var matches []UserEntry
	for r, bucket := range u.byKey {
		if len(r) <= len(prefix) || !strings.HasPrefix(r, prefix) {
			continue
		}
		for _, e := range bucket {
			matches = append(matches, *e)
		}
	}
	u.mu.RUnlock()
	if len(matches) == 0 {
		return nil
	}
	now := u.nowFunc().Unix()
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].Pinned != matches[j].Pinned {
			return matches[i].Pinned
		}
		ci := u.entryCost(&matches[i], now)
		cj := u.entryCost(&matches[j], now)
		if ci != cj {
			return ci < cj
		}
		if matches[i].LastUsed != matches[j].LastUsed {
			return matches[i].LastUsed > matches[j].LastUsed
		}
		return matches[i].Surface < matches[j].Surface
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}
	return matches
}

// Dirty reports whether unpersisted changes exist.
func (u *UserDict) Dirty() bool {
	if u == nil {
		return false
	}
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.dirty
}

// Record increments usage count and updates LastUsed for (reading, surface).
// Invalid or empty inputs are ignored.
func (u *UserDict) Record(reading, surface string, lid, rid int) {
	if u == nil || reading == "" || surface == "" {
		return
	}
	norm, ok := ja.NormalizeReading(reading)
	if !ok || !utf8.ValidString(surface) || strings.ContainsAny(surface, "\t\r\n\x00") {
		return
	}
	if lid < 0 {
		lid = 0
	}
	if rid < 0 {
		rid = 0
	}
	now := u.nowFunc().Unix()

	u.mu.Lock()
	defer u.mu.Unlock()
	if u.surfReading == nil {
		u.surfReading = make(map[string]string)
	}
	bucket := u.byKey[norm]
	if bucket == nil {
		if u.total.Load() >= maxUserDictEntries {
			return
		}
		bucket = make(map[string]*UserEntry, 4)
		u.byKey[norm] = bucket
	}
	if e, exists := bucket[surface]; exists {
		if e.Count < math.MaxUint32 {
			e.Count++
		}
		e.LastUsed = now
		if lid > 0 || e.Lid == 0 {
			e.Lid = lid
		}
		if rid > 0 || e.Rid == 0 {
			e.Rid = rid
		}
		u.surfReading[surface] = norm
		u.dirty = true
		u.epoch.Add(1)
		return
	}
	if u.total.Load() >= maxUserDictEntries {
		return
	}
	bucket[surface] = &UserEntry{
		Reading:  norm,
		Surface:  surface,
		Count:    1,
		LastUsed: now,
		Lid:      lid,
		Rid:      rid,
	}
	u.surfReading[surface] = norm
	u.total.Add(1)
	u.dirty = true
	u.epoch.Add(1)
}

// Pin marks (reading, surface) as pinned at top priority.
func (u *UserDict) Pin(reading, surface string, lid, rid int) {
	if u == nil || reading == "" || surface == "" {
		return
	}
	norm, ok := ja.NormalizeReading(reading)
	if !ok || !utf8.ValidString(surface) || strings.ContainsAny(surface, "\t\r\n\x00") {
		return
	}
	u.Record(norm, surface, lid, rid)
	u.mu.Lock()
	defer u.mu.Unlock()
	if bucket := u.byKey[norm]; bucket != nil {
		if e := bucket[surface]; e != nil {
			e.Pinned = true
			u.dirty = true
			u.epoch.Add(1)
		}
	}
}

// Forget removes one learned (reading, surface) entry.
func (u *UserDict) Forget(reading, surface string) bool {
	if u == nil || reading == "" || surface == "" {
		return false
	}
	norm, ok := ja.NormalizeReading(reading)
	if !ok {
		return false
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	bucket := u.byKey[norm]
	if bucket == nil {
		return false
	}
	if _, exists := bucket[surface]; !exists {
		return false
	}
	delete(bucket, surface)
	if len(bucket) == 0 {
		delete(u.byKey, norm)
	}
	if u.surfReading[surface] == norm {
		delete(u.surfReading, surface)
	}
	u.total.Add(-1)
	u.dirty = true
	u.epoch.Add(1)
	return true
}

func (u *UserDict) entryCost(e *UserEntry, now int64) int64 {
	if e.Pinned {
		return 0
	}
	// Logarithmic frequency boost + recency decay into a small positive cost.
	freqBonus := int64(math.Log2(float64(e.Count)+1) * 400)
	ageHours := float64(now-e.LastUsed) / 3600.0
	if ageHours < 0 {
		ageHours = 0
	}
	recencyBonus := int64(600.0 / (1.0 + ageHours/24.0))
	cost := int64(defaultUserDictMaxCost) - freqBonus - recencyBonus
	if cost < 100 {
		cost = 100
	}
	return cost
}

// Lookup implements ja.Lexicon.
func (u *UserDict) Lookup(reading string) []ja.Entry {
	return u.AppendLookup(nil, reading)
}

// AppendLookup implements ja.AppendLexicon.
func (u *UserDict) AppendLookup(dst []ja.Entry, reading string) []ja.Entry {
	if u == nil || reading == "" || u.total.Load() == 0 {
		return dst
	}
	u.mu.RLock()
	defer u.mu.RUnlock()
	bucket := u.byKey[reading]
	if len(bucket) == 0 {
		return dst
	}
	now := u.nowFunc().Unix()
	for _, e := range bucket {
		dst = append(dst, ja.Entry{
			Surface:  e.Surface,
			Cost:     u.entryCost(e, now),
			Lid:      e.Lid,
			Rid:      e.Rid,
			POS:      "名詞",
			POSRight: "名詞",
		})
	}
	return dst
}

// Rewrite implements CandidateRewriter: promotes pinned and learned choices
// for exact reading while preserving overall candidate budget and deduplication.
func (u *UserDict) Rewrite(reading string, candidates []JapaneseCandidate, max int) []JapaneseCandidate {
	return u.RewriteWithContext("", reading, candidates, max)
}

// RewriteWithContext promotes pinned choices, then learned contextual bigram
// continuations matching prevSurface, then learned unigram choices for reading.
func (u *UserDict) RewriteWithContext(prevSurface, reading string, candidates []JapaneseCandidate, max int) []JapaneseCandidate {
	if u == nil || reading == "" || max <= 0 {
		return candidates
	}
	if u.total.Load() == 0 && (prevSurface == "" || u.bigramTotal.Load() == 0) {
		return candidates
	}
	u.mu.RLock()
	bucket := u.byKey[reading]
	var learned []*UserEntry
	if len(bucket) > 0 {
		learned = make([]*UserEntry, 0, len(bucket))
		for _, e := range bucket {
			cp := *e
			learned = append(learned, &cp)
		}
	}
	var bigramHits map[string]UserBigram
	if prevSurface != "" && len(u.bigrams) > 0 {
		if bb := u.bigrams[prevSurface]; len(bb) > 0 {
			bigramHits = make(map[string]UserBigram, len(bb))
			for k, v := range bb {
				bigramHits[k] = *v
			}
		} else {
			for _, k := range trailingContextKeys(prevSurface) {
				if bb := u.bigrams[k]; len(bb) > 0 {
					bigramHits = make(map[string]UserBigram, len(bb))
					for nk, v := range bb {
						bigramHits[nk] = *v
					}
					break
				}
			}
		}
	}
	u.mu.RUnlock()

	if len(learned) == 0 && len(bigramHits) == 0 {
		return candidates
	}

	now := u.nowFunc().Unix()
	sort.Slice(learned, func(i, j int) bool {
		if learned[i].Pinned != learned[j].Pinned {
			return learned[i].Pinned
		}
		ci := u.entryCost(learned[i], now)
		cj := u.entryCost(learned[j], now)
		if ci != cj {
			return ci < cj
		}
		if learned[i].LastUsed != learned[j].LastUsed {
			return learned[i].LastUsed > learned[j].LastUsed
		}
		return learned[i].Surface < learned[j].Surface
	})

	bySurface := make(map[string]JapaneseCandidate, len(candidates))
	for _, c := range candidates {
		bySurface[c.Surface] = c
	}

	out := make([]JapaneseCandidate, 0, max)
	added := make(map[string]struct{}, max)

	// 1. Pinned user entries always stay first.
	for _, e := range learned {
		if len(out) >= max {
			break
		}
		if !e.Pinned {
			continue
		}
		if existing, ok := bySurface[e.Surface]; ok {
			out = append(out, existing)
		} else {
			out = append(out, JapaneseCandidate{
				Surface:  e.Surface,
				Reading:  reading,
				Cost:     u.entryCost(e, now),
				HasCost:  true,
				Unlisted: false,
			})
		}
		added[e.Surface] = struct{}{}
	}

	// 2. Contextual bigram matches among existing decoded candidates.
	if len(bigramHits) > 0 && len(out) < max {
		type bgCand struct {
			cand  JapaneseCandidate
			score float64
			last  int64
		}
		var matched []bgCand
		for _, c := range candidates {
			if _, dup := added[c.Surface]; dup {
				continue
			}
			if b, ok := bigramHits[c.Surface]; ok {
				matched = append(matched, bgCand{
					cand:  c,
					score: u.bigramScore(&b, now),
					last:  b.LastUsed,
				})
			}
		}
		sort.SliceStable(matched, func(i, j int) bool {
			if matched[i].score != matched[j].score {
				return matched[i].score > matched[j].score
			}
			return matched[i].last > matched[j].last
		})
		for _, m := range matched {
			if len(out) >= max {
				break
			}
			out = append(out, m.cand)
			added[m.cand.Surface] = struct{}{}
		}
	}

	// 3. Remaining learned unigram choices for reading.
	for _, e := range learned {
		if len(out) >= max {
			break
		}
		if _, dup := added[e.Surface]; dup {
			continue
		}
		if existing, ok := bySurface[e.Surface]; ok {
			out = append(out, existing)
		} else {
			out = append(out, JapaneseCandidate{
				Surface:  e.Surface,
				Reading:  reading,
				Cost:     u.entryCost(e, now),
				HasCost:  true,
				Unlisted: false,
			})
		}
		added[e.Surface] = struct{}{}
	}

	// 4. All remaining candidates in original order.
	for _, c := range candidates {
		if len(out) >= max {
			break
		}
		if _, dup := added[c.Surface]; dup {
			continue
		}
		out = append(out, c)
		added[c.Surface] = struct{}{}
	}
	return out
}

// Load reads a persisted ja_user.dict file. Missing file is not an error.
func (u *UserDict) Load() error {
	if u == nil || u.path == "" {
		return nil
	}
	data, err := fileutil.ReadFileLimited(u.path, 0, maxUserDictBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("japanese: load user dict %s: %w", u.path, err)
	}
	byKey := make(map[string]map[string]*UserEntry)
	surfReading := make(map[string]string)
	bigrams := make(map[string]map[string]*UserBigram)
	total := 0
	bigramTotal := 0
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) >= 4 && parts[0] == userBigramPrefix {
			prev := parts[1]
			next := parts[2]
			if prev == "" || next == "" || !utf8.ValidString(prev) || !utf8.ValidString(next) ||
				strings.ContainsAny(prev, "\t\r\n\x00") || strings.ContainsAny(next, "\t\r\n\x00") {
				continue
			}
			cnt, err := strconv.ParseUint(parts[3], 10, 32)
			if err != nil || cnt == 0 {
				cnt = 1
			}
			var lastUsed int64
			if len(parts) >= 5 {
				lastUsed, _ = strconv.ParseInt(parts[4], 10, 64)
			}
			bb := bigrams[prev]
			if bb == nil {
				if bigramTotal >= maxUserBigrams {
					continue
				}
				bb = make(map[string]*UserBigram, 2)
				bigrams[prev] = bb
			}
			if _, exists := bb[next]; !exists {
				if bigramTotal >= maxUserBigrams {
					continue
				}
				bigramTotal++
			}
			bb[next] = &UserBigram{
				Prev:     prev,
				Next:     next,
				Count:    uint32(cnt),
				LastUsed: lastUsed,
			}
			continue
		}
		if len(parts) < 3 {
			continue
		}
		norm, ok := ja.NormalizeReading(parts[0])
		if !ok {
			continue
		}
		surface := parts[1]
		if surface == "" || !utf8.ValidString(surface) || strings.ContainsAny(surface, "\t\r\n\x00") {
			continue
		}
		cnt, err := strconv.ParseUint(parts[2], 10, 32)
		if err != nil || cnt == 0 {
			cnt = 1
		}
		var lastUsed int64
		if len(parts) >= 4 {
			lastUsed, _ = strconv.ParseInt(parts[3], 10, 64)
		}
		var pinned bool
		if len(parts) >= 5 {
			pinned = parts[4] == "1"
		}
		var lid, rid int
		if len(parts) >= 7 {
			lid, _ = strconv.Atoi(parts[5])
			rid, _ = strconv.Atoi(parts[6])
			if lid < 0 {
				lid = 0
			}
			if rid < 0 {
				rid = 0
			}
		}
		bucket := byKey[norm]
		if bucket == nil {
			if total >= maxUserDictEntries {
				continue
			}
			bucket = make(map[string]*UserEntry, 2)
			byKey[norm] = bucket
		}
		if _, exists := bucket[surface]; !exists {
			if total >= maxUserDictEntries {
				continue
			}
			total++
		}
		bucket[surface] = &UserEntry{
			Reading:  norm,
			Surface:  surface,
			Count:    uint32(cnt),
			LastUsed: lastUsed,
			Pinned:   pinned,
			Lid:      lid,
			Rid:      rid,
		}
		surfReading[surface] = norm
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("japanese: scan user dict %s: %w", u.path, err)
	}
	u.mu.Lock()
	u.byKey = byKey
	u.surfReading = surfReading
	u.bigrams = bigrams
	u.total.Store(int32(total))
	u.bigramTotal.Store(int32(bigramTotal))
	u.dirty = false
	u.epoch.Add(1)
	u.mu.Unlock()
	return nil
}

// Save atomically persists the user dictionary to disk with mode 0600 and fsync.
func (u *UserDict) Save() error {
	if u == nil || u.path == "" {
		return nil
	}
	u.mu.RLock()
	if !u.dirty {
		u.mu.RUnlock()
		return nil
	}
	entries := make([]UserEntry, 0, int(u.total.Load()))
	for _, bucket := range u.byKey {
		for _, e := range bucket {
			entries = append(entries, *e)
		}
	}
	bigrams := make([]UserBigram, 0, int(u.bigramTotal.Load()))
	for _, bucket := range u.bigrams {
		for _, b := range bucket {
			bigrams = append(bigrams, *b)
		}
	}
	u.mu.RUnlock()

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Reading != entries[j].Reading {
			return entries[i].Reading < entries[j].Reading
		}
		return entries[i].Surface < entries[j].Surface
	})
	sort.Slice(bigrams, func(i, j int) bool {
		if bigrams[i].Prev != bigrams[j].Prev {
			return bigrams[i].Prev < bigrams[j].Prev
		}
		return bigrams[i].Next < bigrams[j].Next
	})
	var buf bytes.Buffer
	buf.WriteString(userDictHeader)
	buf.WriteByte('\n')
	for _, e := range entries {
		pin := 0
		if e.Pinned {
			pin = 1
		}
		fmt.Fprintf(&buf, "%s\t%s\t%d\t%d\t%d\t%d\t%d\n",
			e.Reading, e.Surface, e.Count, e.LastUsed, pin, e.Lid, e.Rid)
	}
	if len(bigrams) > 0 {
		buf.WriteString("# bigrams\n")
		for _, b := range bigrams {
			fmt.Fprintf(&buf, "%s\t%s\t%s\t%d\t%d\n",
				userBigramPrefix, b.Prev, b.Next, b.Count, b.LastUsed)
		}
	}
	if err := fileutil.WriteAtomic(u.path, buf.Bytes(), 0o600, 0o700, true); err != nil {
		return fmt.Errorf("japanese: save user dict %s: %w", u.path, err)
	}
	u.mu.Lock()
	u.dirty = false
	u.mu.Unlock()
	return nil
}

var (
	_ ja.Lexicon        = (*UserDict)(nil)
	_ ja.AppendLexicon  = (*UserDict)(nil)
	_ CandidateRewriter = (*UserDict)(nil)
)

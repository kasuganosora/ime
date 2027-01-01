package imecore

import (
	"strings"
	"unicode/utf8"
)

// Compute the shortest prohibited continuation for periods of one to four
// characters once per commit. Repetitions already typed by the user do not
// disqualify unrelated continuations.
type assocRepeatGuard struct {
	prev   string
	prefix [4]string
}

func repeatGuard(prev string) assocRepeatGuard {
	guard := assocRepeatGuard{prev: prev}
	var suffix [11]rune
	k := len(suffix)
	for len(prev) > 0 && k > 0 {
		ch, n := utf8.DecodeLastRuneInString(prev)
		k--
		suffix[k] = ch
		prev = prev[:len(prev)-n]
	}
	tail := suffix[k:]
	for size := 1; size <= min(4, len(tail)); size++ {
		count := size
		for count < len(tail) && count < 3*size-1 && tail[len(tail)-1-count] == tail[len(tail)-1-count+size] {
			count++
		}
		var pattern [8]rune
		need := 3*size - count
		for i := 0; i < need; i++ {
			pattern[i] = tail[len(tail)-size+i%size]
		}
		guard.prefix[size-1] = string(pattern[:need])
	}
	return guard
}

func (g *assocRepeatGuard) blocks(word string) bool {
	if g.prev == "" {
		return false
	}
	for _, prefix := range g.prefix {
		if prefix != "" && strings.HasPrefix(word, prefix) {
			return true
		}
	}
	// If the left side supplies less than one period, the right side
	// contains at least two complete periods and one more character.
	if utf8.RuneCountInString(word) < 5 {
		return false
	}
	tail := []rune(word)
	for n := 2; n <= 4 && 2*n < len(tail); n++ {
		j := n
		for j < min(3*n-1, len(tail)) && tail[j] == tail[j-n] {
			j++
		}
		for left := 3*n - j; left < n; left++ {
			if strings.HasSuffix(g.prev, string(tail[n-left:n])) {
				return true
			}
		}
	}
	return false
}

// Frequent standalone words that are often absent as compound suffixes.
// Only a direct bigram in a table built with independent evidence qualifies.
// This list is also read by tools/dicts/assoc_recall.py.
const assocStandaloneSingles = "等为后时之大新以多并地人小做好高所用其由前于比日月年天次个件名位本点元种类面间外内分较如至按需请据因无仍约每近使想爱走见问买吃写听找早晚久错出进回得快慢难真美旧强少长短低清差开关刚未曾该则须经连共即全同似成达叫学完"

func (t *AssocTable) allowsStandalone(prev, key, word string, score uint16) bool {
	return t != nil && t.attestedSingles && score > 0 && prev == key &&
		assocRuneLen(word) == 1 && strings.Contains(assocStandaloneSingles, word)
}

// Keep only the most recent bigram row while the engine read lock is held.
// A large or untrusted table falls back to ordinary direct lookup.
type assocBiCache struct {
	key      string
	scores   map[string]uint16
	overflow bool
}

// Once all table hits are represented, the remaining IMCB scores cannot
// exceed 1800 in a non-conversational single-word query. Require enough
// high-scoring words to fill the display even after diversification.
// Full scoring, shadow mode and export must still visit every candidate.
func (r *assocRankState) fallbackCannotEnter(prev string, ranked []assocScored, limit int) bool {
	if len(ranked) < limit || len(assocConversationalBoostMap[prev]) > 0 {
		return false
	}
	required := limit
	if r.active() {
		if r.mode != AssocRankEnabled || r.scale <= 0 || r.limit <= 0 || r.limit > 2000 {
			return false
		}
		if r.topPairOnly {
			required = max(required, 2)
		} else if r.window > 0 {
			required = max(required, r.window)
		} else {
			return false
		}
	}
	if len(ranked) < required {
		return false
	}
	// Count at most two longer words sharing a two-rune prefix. When
	// limit <= 3 the stricter count is conservative and still sufficient.
	var prefixes map[string]uint8
	for i := range ranked {
		if ranked[i].score < 4000 {
			continue
		}
		if p, ok := assocTwoRunePrefix(ranked[i].word); ok {
			if prefixes == nil {
				prefixes = make(map[string]uint8)
			}
			if prefixes[p] >= 2 {
				continue
			}
			prefixes[p]++
		}
		required--
		if required == 0 {
			return true
		}
	}
	return false
}

func (c *assocBiCache) reset() {
	clear(c.scores)
	c.key = ""
	c.overflow = false
}

func (c *assocBiCache) score(table *AssocTable, prev, next string) uint16 {
	if table == nil || prev == "" || next == "" {
		return 0
	}
	if c.key != prev {
		c.reset()
		c.key = prev
		table.ForEachBigram(prev, func(w string, s uint16) bool {
			if len(c.scores) >= 64 {
				c.overflow = true
				return false
			}
			if c.scores == nil {
				c.scores = make(map[string]uint16, 24)
			}
			if _, exists := c.scores[w]; !exists {
				c.scores[w] = s
			}
			return true
		})
	}
	if c.overflow {
		return table.BigramScore(prev, next)
	}
	return c.scores[next]
}

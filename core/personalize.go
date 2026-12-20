package imecore

import "strings"

// Reconcile exact personal choices after decoding, context stabilization and
// MLP truncation. An explicit syllable boundary must still match the reading.
func (u *UserDict) personalize(keys, prev string, out []Candidate, cfg Config) []Candidate {
	if u == nil || keys == "" {
		return out
	}
	input := normalizeKeys(keys)
	index, key, separator := u.byInput, input, ""
	if strings.ContainsAny(input, "' ") {
		index, separator = u.byKey, " "
		key = strings.Join(strings.Fields(strings.ReplaceAll(input, "'", " ")), separator)
	}
	entries := u.bucket(index, key, 1)
	if len(entries) == 0 {
		return out
	}
	best := entries[0]
	if cfg.DisablePersonalization && best.Score < pinScore {
		return out
	}
	if prev != "" && best.Score < pinScore {
		u.mu.RLock()
		if b := u.byContext[prev]; b != nil {
			now := u.now().Unix()
			for _, w := range b.items {
				if strings.Join(w.Syls, separator) != key {
					continue
				}
				score := w.score(now, u.nextSeq) + 6*min(3, w.Contexts[prev]*w.decay(now))
				if score > best.Score {
					best = Entry{Word: w.Word, Syls: w.Syls, Score: score}
				}
			}
		}
		u.mu.RUnlock()
	}
	if best.Score < userBaseScore+0.5 {
		return out
	}
	top := Candidate{Word: best.Word, Pinyin: strings.Join(best.Syls, " "), Score: best.Score,
		rankScore: best.Score, Src: SourceUser, ConsumedChars: len(input), Full: true, Aligned: true}
	for i, c := range out {
		if c.Word == top.Word {
			out = append(out[:i], out[i+1:]...)
			break
		}
	}
	if len(out) < cfg.MaxCandidates {
		out = append(out, Candidate{})
	}
	copy(out[1:], out)
	out[0] = top
	finalizePresentationScores(out)
	return out
}

// Only previously committed pairs can introduce new continuations. Global
// frequency on its own may only rerank suggestions already in the list.
func (u *UserDict) continuations(prev string) []Entry {
	if u == nil {
		return nil
	}
	u.mu.RLock()
	defer u.mu.RUnlock()
	b := u.byContext[prev]
	if b == nil {
		return nil
	}
	now := u.now().Unix()
	var out []Entry
	for _, w := range b.items {
		if weight := w.Contexts[prev] * w.decay(now); weight >= 0.25 {
			out = append(out, Entry{Word: w.Word, Syls: w.Syls, Src: SourceUser, Score: 5000 + 1000*min(4, weight)})
		}
	}
	return out
}

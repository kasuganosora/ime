package japanese

import "github.com/kasuganosora/ime/core/ja"

// JapaneseCandidate is the adapter-level projection of one decoded candidate.
// It is never an imecore.Candidate and its cost never competes with Chinese
// scores.
type JapaneseCandidate struct {
	Surface            string
	Reading            string
	Cost               int64
	HasCost            bool
	Segments           []ja.Segment
	Unlisted           bool
	SpellingCorrection bool
}

func cloneCandidate(c JapaneseCandidate) JapaneseCandidate {
	out := c
	if c.Segments != nil {
		out.Segments = append([]ja.Segment(nil), c.Segments...)
	}
	return out
}

// buildCandidates applies the §5.3 candidate budget:
//   - keep the best legal decoded candidate first;
//   - reserve the whole-reading hiragana and then katakana surfaces, reusing
//     an existing decoded candidate with the same surface when there is one;
//   - fill remaining slots with other decoded candidates in decode order;
//   - display selected decoded candidates in their original decode order and
//     append purely synthesized kana entries at the end.
//
// Synthesized entries have HasCost=false and no segments. Existing entries
// (including unlisted decoder output) retain their real cost and details.
func buildCandidates(decoded []ja.Candidate, reading, katakana string, max int) []JapaneseCandidate {
	if max <= 0 || reading == "" {
		return nil
	}
	if max > MaxCandidateLimit {
		max = MaxCandidateLimit
	}
	var baseBuf [MaxCandidateLimit]JapaneseCandidate
	var base []JapaneseCandidate
	if len(decoded) <= len(baseBuf) {
		base = baseBuf[:0]
	} else {
		base = make([]JapaneseCandidate, 0, len(decoded))
	}
	for _, c := range decoded {
		if c.Surface == "" {
			continue
		}
		item := JapaneseCandidate{
			Surface:  c.Surface,
			Reading:  c.Reading,
			Cost:     c.Cost,
			HasCost:  true,
			Segments: c.Segments,
		}
		for _, seg := range c.Segments {
			if seg.Unlisted {
				item.Unlisted = true
			}
			if seg.SpellingCorrection {
				item.SpellingCorrection = true
			}
		}
		base = append(base, item)
	}
	var chosenBuf [64]bool
	var chosen []bool
	if len(base) <= len(chosenBuf) {
		chosen = chosenBuf[:len(base)]
	} else {
		chosen = make([]bool, len(base))
	}
	used := 0
	if len(base) > 0 {
		chosen[0] = true
		used = 1
	}
	var insertedBuf [2]JapaneseCandidate
	inserted := insertedBuf[:0]
	surfaceSelected := func(surface string) bool {
		for i, c := range base {
			if chosen[i] && c.Surface == surface {
				return true
			}
		}
		for _, c := range inserted {
			if c.Surface == surface {
				return true
			}
		}
		return false
	}
	requiredKana := [2]string{reading, katakana}
	for _, required := range requiredKana {
		if required == "" || used >= max {
			continue
		}
		if surfaceSelected(required) {
			continue
		}
		found := -1
		for i := range base {
			if !chosen[i] && base[i].Surface == required {
				found = i
				break
			}
		}
		if found >= 0 {
			chosen[found] = true
			used++
			continue
		}
		inserted = append(inserted, JapaneseCandidate{
			Surface:  required,
			Reading:  reading,
			HasCost:  false,
			Unlisted: true,
		})
		used++
	}
	for i := range base {
		if used >= max {
			break
		}
		if !chosen[i] {
			chosen[i] = true
			used++
		}
	}
	out := make([]JapaneseCandidate, 0, used)
	for i, c := range base {
		if chosen[i] {
			out = append(out, c)
		}
	}
	out = append(out, inserted...)
	return out
}

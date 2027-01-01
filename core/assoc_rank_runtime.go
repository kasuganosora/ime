package imecore

import (
	"encoding/binary"
	"errors"
	"math"
	"os"
	"strings"
	"sync/atomic"
)

// AssocFeatureVersion identifies the public IMAR input layout, independently
// of the binary format. Column 5 stays zero without a compatible auxiliary model.
const AssocFeatureVersion = 1

// AssocRankMode controls IMAR scoring for unpersonalized single-word context.
type AssocRankMode uint8

const (
	AssocRankOff    AssocRankMode = iota
	AssocRankShadow               // Score the same rows but leave the original results intact.
	AssocRankEnabled
)

// AssocRankStatus describes the model in the current data directory.
// ScoredRows counts both online and explicit export evaluations since loading.
type AssocRankStatus struct {
	Mode          AssocRankMode
	Loaded        bool
	Diagnostic    string
	ScoredRows    uint64
	AuxLoaded     bool
	AuxDiagnostic string
}

type assocRankState struct {
	mode         AssocRankMode
	model        *AssocRanker
	aux          assocAux
	diagnostic   string
	scoredRows   atomic.Uint64
	scale, limit float64
	customBlend  bool
	topPairOnly  bool
	window       int
}

func (r *assocRankState) reset(model *AssocRanker, aux assocAux, diagnostic string) {
	r.model, r.aux, r.diagnostic = model, aux, diagnostic
	r.scoredRows.Store(0)
	if !r.customBlend {
		r.scale, r.limit = 1, 100
	}
}

func (r *assocRankState) active() bool {
	return r.mode != AssocRankOff && r.model != nil
}

func loadOptionalAssocRanker(path, auxPath string) (*AssocRanker, assocAux, string) {
	data, mapped, err := mmapReadOnly(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, assocAux{}, "assoc-rank: missing imecore_assoc_rank.bin"
		}
		return nil, assocAux{}, "assoc-rank: " + err.Error()
	}
	defer func() { _ = munmapReadOnly(data, mapped) }()
	model, err := ParseAssocRanker(data)
	if err != nil {
		return nil, assocAux{}, err.Error()
	}
	// Inputs are bounded by 65535/2046. With at most 16*32*16 paths,
	// this bound also prevents finite but corrupt weights overflowing float32.
	for i := imarHeaderSize; i < len(data); i += 4 {
		v := math.Float32frombits(binary.LittleEndian.Uint32(data[i:]))
		if !(v >= -1e10 && v <= 1e10) {
			return nil, assocAux{}, "assoc-rank: non-finite or out-of-range weight"
		}
	}
	return model, readAssocAux(auxPath, data), ""
}

// SetAssocRankMode can be called before or after LoadDataDir. The zero value
// keeps rule-only ranking. A missing or invalid model always falls back.
func (e *Engine) SetAssocRankMode(mode AssocRankMode) error {
	if mode > AssocRankEnabled {
		return errors.New("assoc-rank: invalid mode")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.imar.mode = mode
	return nil
}

// SetAssocRankBlend bounds the correction relative to the rule winner in
// rule-score units. Defaults are scale 1 and limit 100. Zero disables mixing.
func (e *Engine) SetAssocRankBlend(scale, limit float64) error {
	if !(scale >= 0 && scale <= math.MaxFloat64 && limit >= 0 && limit <= math.MaxFloat64) {
		return errors.New("assoc-rank: expected finite nonnegative scale and limit")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.imar.scale, e.imar.limit, e.imar.customBlend = scale, limit, true
	return nil
}

// SetAssocRankTopPairOnly restricts enabled ranking to a bounded promotion of
// the rule runner-up. Ties keep the original winner, and all later scores and
// the set of visible candidates are preserved. Shadow and export still score
// the complete pool. The default is false.
func (e *Engine) SetAssocRankTopPairOnly(only bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.imar.topPairOnly = only
}

// SetAssocRankWindow limits online reranking to the leading n rule candidates
// before diversification. Zero restores full scoring. Top-pair mode takes
// precedence. Bounded mode preserves hand-ranked conversational heads.
// Shadow scoring and sample export always retain the full pool.
func (e *Engine) SetAssocRankWindow(n int) error {
	if n < 0 || n == 1 {
		return errors.New("assoc-rank: window must be zero or at least two")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.imar.window = n
	return nil
}

// AssocRankStatus reports whether IMAR is available, including optional-load errors.
func (e *Engine) AssocRankStatus() AssocRankStatus {
	e.mu.RLock()
	defer e.mu.RUnlock()
	r := &e.imar
	return AssocRankStatus{Mode: r.mode, Loaded: r.model != nil, Diagnostic: r.diagnostic, ScoredRows: r.scoredRows.Load(),
		AuxLoaded: r.aux.table != nil, AuxDiagnostic: r.aux.diagnostic}
}

// AssocSource records an accepted path before max-score deduplication.
// Kind is phrase, imca, imcb, or conversation. Prev can be a suffix key.
type AssocSource struct {
	Kind    string
	Prev    string
	RawWord string
	Score   float64
}

// AssocSample records a distinct normalized word. OriginalIndex is zero-based
// in descending rule score order, breaking ties by word. MainHit is an exact
// (original previous word, normalized candidate) IMCA bigram lookup.
type AssocSample struct {
	Word          string
	BaseScore     float64
	Features      [assocFeatDim]float32
	ModelScore    float32
	Scored        bool
	MainHit       bool
	OriginalIndex int
	Sources       []AssocSource
}

type assocTrace struct {
	source AssocSource
	paths  map[string][]AssocSource
}

func (t *assocTrace) from(kind, prev, raw string) {
	if t != nil {
		t.source = AssocSource{Kind: kind, Prev: prev, RawWord: raw}
	}
}

func (t *assocTrace) record(word string, score float64) {
	// Both strings can outlive the memory-mapped dictionaries.
	s := t.source
	s.Prev, s.RawWord = strings.Clone(s.Prev), strings.Clone(s.RawWord)
	s.Score = score
	t.paths[word] = append(t.paths[word], s)
}

// ExtractAssocSamples runs the engine's single-word recall without user
// history. It returns the complete rule-sorted pool before model mixing,
// diversification and display truncation. Set shadow mode to obtain scores.
func (e *Engine) ExtractAssocSamples(prevWord string) []AssocSample {
	e.mu.RLock()
	defer e.mu.RUnlock()
	var samples []AssocSample
	e.associateWithContextLocked("", prevWord, &samples)
	return samples
}

func (d *Dict) assocRankCost(word string) uint16 {
	if cost, _, ok := d.LookupWordMeta(word); ok {
		return cost
	}
	return 1400
}

// Keep the public tools/dicts/build_assoc.py feat_row column layout. In
// particular the particle and greeting sets here are specific to this model.
func assocRankFeatures(prev, next string, prevCost, nextCost, bi, tri uint16, phrase, joined bool) [assocFeatDim]float32 {
	n := assocRuneLen(next)
	x := [assocFeatDim]float32{
		0: 1,
		1: float32(prevCost) / 2046,
		2: float32(nextCost) / 2046,
		3: float32(bi) / 65535,
		4: float32(tri) / 65535,
		8: float32(min(n, 6)) / 6,
		9: float32(min(assocRuneLen(prev), 6)) / 6,
	}
	if phrase {
		x[6] = 1
	}
	if joined {
		x[7] = 1
	}
	switch next {
	case "的", "了", "吗", "呢", "吧", "啊", "呀":
		x[10] = 1
	}
	switch prev {
	case "你好", "您好", "谢谢", "请问", "麻烦":
		x[11] = 1
	}
	if bi != 0 {
		x[12] = 1
	}
	if tri != 0 {
		x[13] = 1
	}
	if n == 1 {
		x[15] = 1
	}
	return x
}

// scoreAssocRows runs with the engine read lock held. Only the export path
// builds a trace or retains features. Online mixing precedes diversification.
func (e *Engine) scoreAssocRows(prev string, sc *assocScratch, phraseCount int, trace *assocTrace) []AssocSample {
	ranked := sc.ranked
	r := &e.imar
	active := r.active()
	mix := trace == nil && active && r.mode == AssocRankEnabled && r.scale > 0 && r.limit > 0
	pair := mix && r.topPairOnly
	if mix && !pair && r.window > 0 && len(ranked) > 0 && assocConversationalBoost(prev, ranked[0].word) > 0 {
		return nil
	}
	floor := math.Inf(-1)
	if pair {
		if len(ranked) < 2 || ranked[0].score-ranked[1].score >= r.limit {
			return nil
		}
		ranked = ranked[:2]
	} else if mix && r.window > 0 && len(ranked) > r.window {
		// A penalty must not cross the untouched boundary.
		floor = ranked[r.window].score
		ranked = ranked[:r.window]
	}
	var rows []AssocSample
	if trace != nil {
		rows = make([]AssocSample, len(ranked))
	}
	prevCost := e.dict.assocRankCost(prev)
	aux := r.aux.lookup(prev)
	var anchor float64
	for i := range ranked {
		c := &ranked[i]
		bi := sc.bi.score(e.assoc, prev, c.word)
		_, _, joined := e.dict.LookupWordMeta(prev + c.word)
		phrase := sc.index[c.word] < phraseCount
		x := assocRankFeatures(prev, c.word, prevCost, e.dict.assocRankCost(c.word), bi, 0, phrase, joined)
		x[5] = aux.score(c.word)
		var modelScore float32
		if active {
			modelScore = r.model.Score(&x)
		}
		if trace != nil {
			rows[i] = AssocSample{
				Word: strings.Clone(c.word), BaseScore: c.score, Features: x,
				ModelScore: modelScore, Scored: active, MainHit: bi != 0,
				OriginalIndex: i, Sources: trace.paths[c.word],
			}
		} else if mix {
			if i == 0 {
				anchor = float64(modelScore)
			}
			delta := (float64(modelScore) - anchor) * r.scale
			if pair && c.score+min(r.limit, delta) <= ranked[0].score {
				continue
			}
			c.score = max(floor, c.score+max(-r.limit, min(r.limit, delta)))
			c.cost = -c.score
		}
	}
	if active {
		r.scoredRows.Add(uint64(len(ranked)))
	}
	if mix {
		sortAssocCandidates(ranked)
	}
	return rows
}

// Package japanese implements the session-level state machine for Sora's
// independent Japanese input backend. It owns the raw ASCII key buffer,
// caret, candidate snapshot and key semantics; romaji composition and lattice
// decoding live in core/ja.
package japanese

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/kasuganosora/ime/core/conn"
	"github.com/kasuganosora/ime/core/ja"
	"github.com/kasuganosora/ime/core/jadict"
)

const (
	DefaultMaxCandidates = 20
	MaxCandidateLimit    = 32
	DefaultPageSize      = 9
	MaxPageSize          = 9
	MaxRawBytes          = 128
)

// RuntimeOptions configures optional Japanese dictionary overlays, learning,
// prediction, and post-lattice candidate rewriters when loading a pack.
type RuntimeOptions struct {
	UserDictPath       string
	CustomDictPath     string
	EnableSymbols      bool
	EnableHalfWidthKat bool
	EnableCollocations bool
	EnableDateTime     bool
	EnablePredict      bool
	// SkipFileHash skips SHA-256 verification of pack binaries when the caller
	// trusts the installed pack directory (e.g. an embedded read-only asset
	// bundle) and wants sub-5ms startup. Manifest metadata, header/section
	// bounds, and class-id bounds are still enforced.
	SkipFileHash bool
	Rewriters    []CandidateRewriter
}

// Runtime holds immutable per-pack Japanese conversion resources plus optional
// thread-safe overlays (UserDict, CustomDict, CandidateRewriters). Callers that
// share one Runtime across independent lifecycles (such as C API engine + live
// sessions) should pair Retain() with Release(); a single owner can simply call
// Close().
type Runtime struct {
	conv          *ja.Converter
	packID        string
	manifest      *ja.PackManifest
	dict          *jadict.Dict
	matrix        *conn.Matrix
	bosCosts      []int64
	minBOS        int64
	userDict      *UserDict
	customDict    *CustomDict
	enablePredict bool

	rewMu     sync.RWMutex
	rewriters []CandidateRewriter
	epoch     atomic.Uint64

	refs      atomic.Int32
	closeOnce sync.Once
}

func NewRuntime(conv *ja.Converter) (*Runtime, error) {
	if conv == nil {
		return nil, errors.New("japanese: nil converter")
	}
	rt := &Runtime{conv: conv}
	rt.refs.Store(1)
	return rt, nil
}

func NewRuntimeWithPackID(conv *ja.Converter, packID string) (*Runtime, error) {
	rt, err := NewRuntime(conv)
	if err != nil {
		return nil, err
	}
	rt.packID = packID
	return rt, nil
}

func (r *Runtime) overlayEpoch() uint64 {
	if r == nil {
		return 0
	}
	ep := r.epoch.Load()
	if r.userDict != nil {
		ep += r.userDict.Epoch()
	}
	return ep
}

// Retain increments the reference count if the runtime has not already been
// released. Returns false if the runtime is already closed.
func (r *Runtime) Retain() bool {
	if r == nil {
		return false
	}
	for {
		cur := r.refs.Load()
		if cur <= 0 {
			return false
		}
		if r.refs.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

// Release decrements the reference count and closes underlying mmap resources
// (and saves any dirty UserDict) once the last reference is dropped.
func (r *Runtime) Release() error {
	if r == nil {
		return nil
	}
	for {
		cur := r.refs.Load()
		if cur <= 0 {
			return nil
		}
		if r.refs.CompareAndSwap(cur, cur-1) {
			if cur == 1 {
				return r.closeResources()
			}
			return nil
		}
	}
}

// Close releases the owner's reference to the runtime. Safe to call multiple
// times (subsequent calls on an already-closed runtime are no-ops).
func (r *Runtime) Close() error {
	return r.Release()
}

func (r *Runtime) closeResources() error {
	var firstErr error
	r.closeOnce.Do(func() {
		if r.userDict != nil {
			if err := r.userDict.Save(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if r.dict != nil {
			if err := r.dict.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if r.matrix != nil {
			if err := r.matrix.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	})
	return firstErr
}

func (r *Runtime) PackID() string {
	if r == nil {
		return ""
	}
	return r.packID
}

// Manifest returns the loaded pack manifest (nil for synthetic runtimes).
func (r *Runtime) Manifest() *ja.PackManifest {
	if r == nil {
		return nil
	}
	return r.manifest
}

// Dict returns the underlying jadict dictionary (nil for synthetic runtimes).
func (r *Runtime) Dict() *jadict.Dict {
	if r == nil {
		return nil
	}
	return r.dict
}

// UserDict returns the attached Japanese user dictionary, or nil.
func (r *Runtime) UserDict() *UserDict {
	if r == nil {
		return nil
	}
	return r.userDict
}

// CustomDict returns the attached Japanese custom overlay dictionary, or nil.
func (r *Runtime) CustomDict() *CustomDict {
	if r == nil {
		return nil
	}
	return r.customDict
}

// ReloadCustomDict reloads the attached custom_ja.dict.yaml if configured.
func (r *Runtime) ReloadCustomDict() error {
	if r == nil || r.customDict == nil {
		return nil
	}
	err := r.customDict.Reload()
	r.epoch.Add(1)
	return err
}

// SetRewriters replaces the runtime's post-lattice candidate rewriter pipeline.
func (r *Runtime) SetRewriters(rewriters ...CandidateRewriter) {
	if r == nil {
		return
	}
	cp := append([]CandidateRewriter(nil), rewriters...)
	r.rewMu.Lock()
	r.rewriters = cp
	r.rewMu.Unlock()
	r.epoch.Add(1)
}

func (r *Runtime) applyRewriters(reading string, candidates []JapaneseCandidate, max int, private bool) []JapaneseCandidate {
	return r.applyRewritersWithContext("", reading, candidates, max, private)
}

func (r *Runtime) applyRewritersWithContext(prevSurface, reading string, candidates []JapaneseCandidate, max int, private bool) []JapaneseCandidate {
	if r == nil {
		return candidates
	}
	if private {
		prevSurface = ""
	}
	r.rewMu.RLock()
	rews := r.rewriters
	r.rewMu.RUnlock()
	out := candidates
	for _, rw := range rews {
		if rw == nil {
			continue
		}
		if ud, isUser := rw.(*UserDict); isUser {
			// Never apply user-history boosting in private/incognito sessions.
			if private {
				continue
			}
			out = ud.RewriteWithContext(prevSurface, reading, out, max)
			continue
		}
		if crw, ok := rw.(ContextualCandidateRewriter); ok {
			out = crw.RewriteWithContext(prevSurface, reading, out, max)
			continue
		}
		out = rw.Rewrite(reading, out, max)
	}
	return out
}

const (
	minPredictRunes     = 2
	maxPrefixCandidates = 4
	prefixKeepExact     = 3
	prefixSearchLimit   = 160
)

// appendPrefixPredictions inserts contextual next-word prefix completions
// (matching prevSurface even on 1-kana prefixes) and high-frequency longer-
// reading completions from UserDict, common multi-morpheme phrases, and system
// jadict (>= 2 kana). It always preserves candidate #0 and whole-reading
// hiragana/katakana fallbacks within max.
func (r *Runtime) appendPrefixPredictions(prevSurface, reading string, candidates []JapaneseCandidate, max int, private bool) []JapaneseCandidate {
	if r == nil || !r.enablePredict || max <= 0 || reading == "" {
		return candidates
	}
	if private {
		prevSurface = ""
	}
	runeCount := utf8.RuneCountInString(reading)
	if runeCount < minPredictRunes && prevSurface == "" {
		return candidates
	}

	top0 := ""
	if len(candidates) > 0 {
		top0 = candidates[0].Surface
	}

	// 1. Contextual prefix completions from learned UserDict bigrams and
	// built-in continuations (active even for 1-kana prefixes when prevSurface
	// is present, e.g. "ありがとう" + "ご" -> "ございます").
	var ctxFreshBuf [maxPrefixCandidates]JapaneseCandidate
	ctxFresh := ctxFreshBuf[:0]
	hasSurfaceIn := func(list []JapaneseCandidate, surf string) bool {
		for i := range list {
			if list[i].Surface == surf {
				return true
			}
		}
		return false
	}

	if prevSurface != "" {
		keys := trailingContextKeys(prevSurface)
		if !private && r.userDict != nil {
			for _, k := range keys {
				for _, it := range r.userDict.predictNextMatchingPrefix(k, reading, maxPrefixCandidates) {
					if len(ctxFresh) >= maxPrefixCandidates {
						break
					}
					if it.Surface == "" || it.Surface == top0 || hasSurfaceIn(ctxFresh, it.Surface) {
						continue
					}
					ctxFresh = append(ctxFresh, JapaneseCandidate{
						Surface:  it.Surface,
						Reading:  it.Reading,
						HasCost:  false,
						Unlisted: false,
					})
				}
				if len(ctxFresh) >= maxPrefixCandidates {
					break
				}
			}
		}
		if len(ctxFresh) < maxPrefixCandidates {
			for _, k := range keys {
				items := jaCommonContinuations[k]
				if len(items) == 0 {
					continue
				}
				for _, it := range items {
					if len(ctxFresh) >= maxPrefixCandidates {
						break
					}
					if !strings.HasPrefix(it.Reading, reading) {
						continue
					}
					if it.Surface == "" || it.Surface == top0 || hasSurfaceIn(ctxFresh, it.Surface) {
						continue
					}
					// If an existing candidate already has this surface (e.g. buried on page 2),
					// reuse its decoded metadata when promoting onto page 1.
					promoted := JapaneseCandidate{
						Surface:  it.Surface,
						Reading:  it.Reading,
						HasCost:  false,
						Unlisted: false,
					}
					for _, existing := range candidates {
						if existing.Surface == it.Surface {
							promoted = existing
							break
						}
					}
					ctxFresh = append(ctxFresh, promoted)
				}
				// Stop at the longest matching context suffix that yielded continuations.
				if len(ctxFresh) > 0 {
					break
				}
			}
		}
	}

	// 2. General prefix completions for >= 2-kana prefixes.
	var genFreshBuf [maxPrefixCandidates]JapaneseCandidate
	genFresh := genFreshBuf[:0]
	if runeCount >= minPredictRunes {
		isDup := func(surf string) bool {
			return surf == "" || hasSurfaceIn(candidates, surf) || hasSurfaceIn(ctxFresh, surf) || hasSurfaceIn(genFresh, surf)
		}

		// 2a. User-learned longer readings first (skipped in private mode).
		if !private && r.userDict != nil {
			for _, ue := range r.userDict.SearchPrefix(reading, maxPrefixCandidates) {
				if len(genFresh) >= maxPrefixCandidates {
					break
				}
				if isDup(ue.Surface) {
					continue
				}
				genFresh = append(genFresh, JapaneseCandidate{
					Surface:  ue.Surface,
					Reading:  ue.Reading,
					HasCost:  true,
					Unlisted: false,
				})
			}
		}

		// 2b. High-frequency multi-morpheme polite phrases (for >= 3-kana prefixes,
		// plus "ござ" -> "ございます").
		if (runeCount >= 3 || reading == "ござ") && len(ctxFresh)+len(genFresh) < maxPrefixCandidates {
			for _, ph := range jaHighFreqPhraseCompletions {
				if len(ctxFresh)+len(genFresh) >= maxPrefixCandidates {
					break
				}
				if len(ph.Reading) <= len(reading) || !strings.HasPrefix(ph.Reading, reading) {
					continue
				}
				if isDup(ph.Surface) {
					continue
				}
				genFresh = append(genFresh, JapaneseCandidate{
					Surface:  ph.Surface,
					Reading:  ph.Reading,
					HasCost:  false,
					Unlisted: false,
				})
			}
		}

		// 2c. System dictionary global lowest-cost prefix completions ranked by
		// utterance-initial CRF cost (BOS -> lid + wordCost).
		if r.dict != nil && len(ctxFresh)+len(genFresh) < maxPrefixCandidates {
			rem := maxPrefixCandidates - len(ctxFresh) - len(genFresh)
			for _, e := range r.dict.SearchPrefixLowestCostWithBOS(reading, rem+len(candidates)/2+4, r.bosCosts, r.minBOS) {
				if len(ctxFresh)+len(genFresh) >= maxPrefixCandidates {
					break
				}
				if isDup(e.Surface) {
					continue
				}
				genFresh = append(genFresh, JapaneseCandidate{
					Surface:  e.Surface,
					Reading:  e.Reading,
					Cost:     e.Cost,
					HasCost:  true,
					Unlisted: false,
				})
			}
		}
	}

	if len(ctxFresh) == 0 && len(genFresh) == 0 {
		return candidates
	}

	// Preserve #0; contextual predictions sit right after #0 (rank #1..), while
	// general prefix predictions sit after the top prefixKeepExact exact items.
	keep := prefixKeepExact
	if len(ctxFresh) > 0 {
		keep = 1
	}
	if keep > len(candidates) {
		keep = len(candidates)
	}

	kata := ja.HiraganaToKatakana(reading)
	var tailKanaBuf [2]JapaneseCandidate
	var tailOtherBuf [MaxCandidateLimit]JapaneseCandidate
	tailKana := tailKanaBuf[:0]
	tailOther := tailOtherBuf[:0]

	for _, c := range candidates[keep:] {
		if hasSurfaceIn(ctxFresh, c.Surface) || hasSurfaceIn(genFresh, c.Surface) {
			continue
		}
		if (c.Surface == reading || c.Surface == kata) && len(tailKana) < len(tailKanaBuf) {
			tailKana = append(tailKana, c)
		} else {
			tailOther = append(tailOther, c)
		}
	}

	out := make([]JapaneseCandidate, 0, max)
	for i := 0; i < keep; i++ {
		out = append(out, candidates[i])
	}

	avail := max - len(out) - len(tailKana)
	if avail < 0 {
		avail = 0
	}
	for i := 0; i < len(ctxFresh) && avail > 0; i++ {
		out = append(out, ctxFresh[i])
		avail--
	}
	// If contextual predictions used keep=1, preserve exact #1 and #2 before general predictions.
	if keep == 1 && len(genFresh) > 0 {
		placed := 0
		for len(tailOther) > 0 && placed < 2 && avail > len(genFresh) {
			out = append(out, tailOther[0])
			tailOther = tailOther[1:]
			avail--
			placed++
		}
	}
	for i := 0; i < len(genFresh) && avail > 0; i++ {
		out = append(out, genFresh[i])
		avail--
	}
	for _, c := range tailOther {
		if len(out)+len(tailKana) >= max {
			break
		}
		out = append(out, c)
	}
	for _, c := range tailKana {
		if len(out) >= max {
			break
		}
		out = append(out, c)
	}
	return out
}

// Convert runs the read-only lattice decoder on a complete kana reading. It
// does not apply the session's kana fallback budget; use a Session for the
// visible candidate list. Intended for the minimal debug CLI and diagnostics.
func (r *Runtime) Convert(reading string) []ja.Candidate {
	if r == nil || r.conv == nil {
		return nil
	}
	return r.conv.Convert(reading)
}

// VisibleCandidates returns the candidate list a session would show for a
// complete kana reading: the best decoded candidate, the whole-reading
// hiragana/katakana guard entries, and the remaining decoded candidates up to
// max. It normalizes the reading like Converter.Convert but never mutates any
// session state. Intended for quality diagnostics and regression tests; max
// defaults to DefaultMaxCandidates and is capped at MaxCandidateLimit.
func (r *Runtime) VisibleCandidates(reading string, max int) []JapaneseCandidate {
	if r == nil || r.conv == nil {
		return nil
	}
	norm, ok := ja.NormalizeReading(reading)
	if !ok {
		return nil
	}
	if max <= 0 {
		max = DefaultMaxCandidates
	}
	cands := buildCandidates(r.conv.Convert(norm), norm, ja.HiraganaToKatakana(norm), max)
	return r.applyRewriters(norm, cands, max, false)
}

// SessionOptions are the session-local presentation and lifecycle options.
// MaxCandidates follows the C ABI normalization: non-positive means the
// default 20 and values above 32 are capped at 32. PageSize zero means the
// default 9; explicit values must be 1..9.
type SessionOptions struct {
	MaxCandidates int
	PageSize      int
	ShowReading   bool
	FullWidth     bool
	ASCIIPunct    bool
	Private       bool
}

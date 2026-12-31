// Package japanese implements the session-level state machine for Sora's
// independent Japanese input backend. It owns the raw ASCII key buffer,
// caret, candidate snapshot and key semantics; romaji composition and lattice
// decoding live in core/ja.
package japanese

import (
	"errors"
	"sort"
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
	userDict      *UserDict
	customDict    *CustomDict
	enablePredict bool

	rewMu     sync.RWMutex
	rewriters []CandidateRewriter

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
	return r.customDict.Reload()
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

// appendPrefixPredictions inserts up to maxPrefixCandidates high-frequency
// longer-reading completions from UserDict and system jadict when composing
// raw kana (>= 2 runes). It preserves candidate #0, the top exact candidates,
// and the whole-reading hiragana/katakana fallbacks within max.
func (r *Runtime) appendPrefixPredictions(reading string, candidates []JapaneseCandidate, max int, private bool) []JapaneseCandidate {
	if r == nil || !r.enablePredict || max <= 0 {
		return candidates
	}
	if utf8.RuneCountInString(reading) < minPredictRunes {
		return candidates
	}
	seen := make(map[string]struct{}, len(candidates)+maxPrefixCandidates)
	for _, c := range candidates {
		seen[c.Surface] = struct{}{}
	}
	fresh := make([]JapaneseCandidate, 0, maxPrefixCandidates)

	// 1. User-learned longer readings first (skipped in private mode).
	if !private && r.userDict != nil {
		for _, ue := range r.userDict.SearchPrefix(reading, maxPrefixCandidates) {
			if len(fresh) >= maxPrefixCandidates {
				break
			}
			if _, dup := seen[ue.Surface]; dup {
				continue
			}
			seen[ue.Surface] = struct{}{}
			fresh = append(fresh, JapaneseCandidate{
				Surface:  ue.Surface,
				Reading:  ue.Reading,
				HasCost:  true,
				Unlisted: false,
			})
		}
	}

	// 2. System dictionary prefix completions ranked by lowest word cost.
	if r.dict != nil && len(fresh) < maxPrefixCandidates {
		hits := r.dict.SearchPrefixTop(reading, prefixSearchLimit, 2)
		type predItem struct {
			surface string
			reading string
			cost    int64
		}
		var preds []predItem
		for _, h := range hits {
			if len(h.Reading) <= len(reading) || len(h.Entries) == 0 {
				continue
			}
			// Pick best non-spelling-corrected entry (entries are sorted by cost).
			var best *jadict.Entry
			for i := range h.Entries {
				e := &h.Entries[i]
				if e.Surface == "" || e.SpellingCorrection {
					continue
				}
				if _, dup := seen[e.Surface]; dup {
					continue
				}
				best = e
				break
			}
			if best != nil {
				preds = append(preds, predItem{
					surface: best.Surface,
					reading: h.Reading,
					cost:    best.Cost,
				})
			}
		}
		sort.SliceStable(preds, func(i, j int) bool {
			if preds[i].cost != preds[j].cost {
				return preds[i].cost < preds[j].cost
			}
			return len(preds[i].reading) < len(preds[j].reading)
		})
		for _, p := range preds {
			if len(fresh) >= maxPrefixCandidates {
				break
			}
			if _, dup := seen[p.surface]; dup {
				continue
			}
			seen[p.surface] = struct{}{}
			fresh = append(fresh, JapaneseCandidate{
				Surface:  p.surface,
				Reading:  p.reading,
				Cost:     p.cost,
				HasCost:  true,
				Unlisted: false,
			})
		}
	}
	if len(fresh) == 0 {
		return candidates
	}

	keep := prefixKeepExact
	if keep > len(candidates) {
		keep = len(candidates)
	}
	kata := ja.HiraganaToKatakana(reading)
	var tailKana []JapaneseCandidate
	var tailOther []JapaneseCandidate
	for _, c := range candidates[keep:] {
		if c.Surface == reading || c.Surface == kata {
			tailKana = append(tailKana, c)
		} else {
			tailOther = append(tailOther, c)
		}
	}
	out := make([]JapaneseCandidate, 0, max)
	out = append(out, candidates[:keep]...)
	avail := max - len(out) - len(tailKana)
	if avail < 0 {
		avail = 0
	}
	if len(fresh) > avail {
		fresh = fresh[:avail]
	}
	out = append(out, fresh...)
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

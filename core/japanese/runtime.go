// Package japanese implements the session-level state machine for Sora's
// independent Japanese input backend. It owns the raw ASCII key buffer,
// caret, candidate snapshot and key semantics; romaji composition and lattice
// decoding live in core/ja.
package japanese

import (
	"errors"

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

// Runtime holds immutable per-pack Japanese conversion resources. A published
// Runtime must not have its converter mutated; sessions hold a strong
// reference to it, so an engine can be closed without invalidating live
// sessions.
type Runtime struct {
	conv     *ja.Converter
	packID   string
	manifest *ja.PackManifest
	dict     *jadict.Dict
	matrix   *conn.Matrix
}

func NewRuntime(conv *ja.Converter) (*Runtime, error) {
	if conv == nil {
		return nil, errors.New("japanese: nil converter")
	}
	return &Runtime{conv: conv}, nil
}

func NewRuntimeWithPackID(conv *ja.Converter, packID string) (*Runtime, error) {
	rt, err := NewRuntime(conv)
	if err != nil {
		return nil, err
	}
	rt.packID = packID
	return rt, nil
}

func (r *Runtime) PackID() string {
	if r == nil {
		return ""
	}
	return r.packID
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
	return buildCandidates(r.conv.Convert(norm), norm, ja.ToKatakana(norm), max)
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

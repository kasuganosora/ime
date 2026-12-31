package ja

import (
	"errors"

	"github.com/kasuganosora/ime/core/conn"
	"github.com/kasuganosora/ime/core/jadict"
)

// AppendLexicon is an optional fast-path interface implemented by lexicons
// that can append lookup hits directly into a caller-provided slice without
// allocating a fresh slice per span. Implementations may omit POS/POSRight
// strings during lattice expansion when they also implement POSResolver.
type AppendLexicon interface {
	Lexicon
	AppendLookup(dst []Entry, reading string) []Entry
}

// POSResolver resolves left/right POS label strings lazily for winning
// segments only, avoiding per-edge string work during lattice decoding.
type POSResolver interface {
	ResolvePOS(lid, rid int) (pos, posRight string)
}

// DictLexicon adapts a validated jadict v1 dictionary to the decoder's
// read-only Lexicon view. Costs returned by the dictionary loader are already
// in the decoder's smaller-is-better profile domain (including any word-cost
// offset removal).
type DictLexicon struct {
	d *jadict.Dict
}

func NewDictLexicon(d *jadict.Dict) (*DictLexicon, error) {
	if d == nil {
		return nil, errors.New("ja: nil jadict")
	}
	return &DictLexicon{d: d}, nil
}

// Dict returns the underlying jadict dictionary (may be nil).
func (l *DictLexicon) Dict() *jadict.Dict {
	if l == nil {
		return nil
	}
	return l.d
}

func (l *DictLexicon) Lookup(reading string) []Entry {
	if l == nil || l.d == nil {
		return nil
	}
	src := l.d.Lookup(reading)
	if len(src) == 0 {
		return nil
	}
	out := make([]Entry, len(src))
	for i, e := range src {
		out[i] = Entry{
			Surface:            e.Surface,
			Cost:               e.Cost,
			Lid:                e.Lid,
			Rid:                e.Rid,
			POS:                e.POS,
			POSRight:           e.POSRight,
			SpellingCorrection: e.SpellingCorrection,
			Kind:               e.Kind,
		}
	}
	return out
}

// AppendLookup implements AppendLexicon without resolving POS strings up front;
// Converter resolves POS strings lazily via ResolvePOS for winning segments.
func (l *DictLexicon) AppendLookup(dst []Entry, reading string) []Entry {
	if l == nil || l.d == nil {
		return dst
	}
	var scratch [32]jadict.Entry
	src := l.d.AppendLookup(scratch[:0], reading, false)
	for _, e := range src {
		dst = append(dst, Entry{
			Surface:            e.Surface,
			Cost:               e.Cost,
			Lid:                e.Lid,
			Rid:                e.Rid,
			SpellingCorrection: e.SpellingCorrection,
			Kind:               e.Kind,
		})
	}
	return dst
}

// ResolvePOS implements POSResolver.
func (l *DictLexicon) ResolvePOS(lid, rid int) (string, string) {
	if l == nil || l.d == nil {
		return "", ""
	}
	return l.d.POSString(lid), l.d.POSString(rid)
}

// CompositeLexicon merges multiple read-only Lexicon layers (for example,
// user dictionary, custom overlay dictionary, and system dictionary) into one
// Lexicon view. Earlier layers take precedence on equal tuples; all entries
// participate in lattice decoding.
type CompositeLexicon struct {
	layers []Lexicon
}

// NewCompositeLexicon builds a layered lexicon skipping nil entries.
func NewCompositeLexicon(layers ...Lexicon) *CompositeLexicon {
	kept := make([]Lexicon, 0, len(layers))
	for _, l := range layers {
		if l != nil {
			kept = append(kept, l)
		}
	}
	return &CompositeLexicon{layers: kept}
}

func (c *CompositeLexicon) Lookup(reading string) []Entry {
	if c == nil || len(c.layers) == 0 {
		return nil
	}
	if len(c.layers) == 1 {
		return c.layers[0].Lookup(reading)
	}
	var out []Entry
	for _, l := range c.layers {
		out = append(out, l.Lookup(reading)...)
	}
	return out
}

func (c *CompositeLexicon) AppendLookup(dst []Entry, reading string) []Entry {
	if c == nil || len(c.layers) == 0 {
		return dst
	}
	for _, l := range c.layers {
		if al, ok := l.(AppendLexicon); ok {
			dst = al.AppendLookup(dst, reading)
		} else {
			dst = append(dst, l.Lookup(reading)...)
		}
	}
	return dst
}

func (c *CompositeLexicon) ResolvePOS(lid, rid int) (string, string) {
	if c == nil {
		return "", ""
	}
	for _, l := range c.layers {
		if pr, ok := l.(POSResolver); ok {
			p, pright := pr.ResolvePOS(lid, rid)
			if p != "" || pright != "" {
				return p, pright
			}
		}
	}
	return "", ""
}

var (
	_ Lexicon       = (*DictLexicon)(nil)
	_ AppendLexicon = (*DictLexicon)(nil)
	_ POSResolver   = (*DictLexicon)(nil)
	_ Lexicon       = (*CompositeLexicon)(nil)
	_ AppendLexicon = (*CompositeLexicon)(nil)
	_ POSResolver   = (*CompositeLexicon)(nil)
	_ Connection    = (*conn.Matrix)(nil)
)

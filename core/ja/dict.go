package ja

import (
	"errors"
	"sync"
	"unicode/utf8"

	"github.com/kasuganosora/ime/core/conn"
	"github.com/kasuganosora/ime/core/jadict"
)

type dictPrefixScratch struct {
	entries []jadict.Entry
	spans   []jadict.CommonPrefixSpan
}

var dictPrefixScratchPool = sync.Pool{
	New: func() any {
		return &dictPrefixScratch{
			entries: make([]jadict.Entry, 0, 512),
			spans:   make([]jadict.CommonPrefixSpan, 0, 32),
		}
	},
}

type compositePrefixScratch struct {
	entries []Entry
	spans   []PrefixSpan
}

var compositePrefixScratchPool = sync.Pool{
	New: func() any {
		return &compositePrefixScratch{
			entries: make([]Entry, 0, 512),
			spans:   make([]PrefixSpan, 0, 32),
		}
	},
}

// AppendLexicon is an optional fast-path interface implemented by lexicons
// that can append lookup hits directly into a caller-provided slice without
// allocating a fresh slice per span. Implementations may omit POS/POSRight
// strings during lattice expansion when they also implement POSResolver.
type AppendLexicon interface {
	Lexicon
	AppendLookup(dst []Entry, reading string) []Entry
}

// PrefixSpan marks dst[Start:End] as the tokens matching the prefix of
// RuneLen runes (1 <= RuneLen <= maxRunes).
type PrefixSpan struct {
	RuneLen int
	Start   int
	End     int
}

// PrefixLexicon is an optional fast-path interface for looking up all prefixes
// of text (up to maxRunes runes) in a single pass. Returned spans are sorted by
// RuneLen strictly ascending.
type PrefixLexicon interface {
	Lexicon
	AppendPrefixes(dst []Entry, spans []PrefixSpan, text string, maxRunes int) ([]Entry, []PrefixSpan)
}

// EmptyLexicon is an optional lock-free check reporting whether an overlay
// lexicon currently holds zero entries.
type EmptyLexicon interface {
	IsEmpty() bool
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
	sc := dictPrefixScratchPool.Get().(*dictPrefixScratch)
	src := l.d.AppendLookup(sc.entries[:0], reading, false)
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
	if cap(src) <= 4096 {
		clear(src)
		sc.entries = src[:0]
		dictPrefixScratchPool.Put(sc)
	}
	return dst
}

// AppendPrefixes implements PrefixLexicon using jadict's single-lock monotonic
// front-coded prefix cursor.
func (l *DictLexicon) AppendPrefixes(dst []Entry, spans []PrefixSpan, text string, maxRunes int) ([]Entry, []PrefixSpan) {
	if l == nil || l.d == nil || text == "" || maxRunes <= 0 {
		return dst, spans
	}
	sc := dictPrefixScratchPool.Get().(*dictPrefixScratch)
	jEntries, jSpans := l.d.AppendCommonPrefixes(sc.entries[:0], sc.spans[:0], text, maxRunes, false)
	if len(jSpans) > 0 {
		base := len(dst)
		for _, e := range jEntries {
			dst = append(dst, Entry{
				Surface:            e.Surface,
				Cost:               e.Cost,
				Lid:                e.Lid,
				Rid:                e.Rid,
				SpellingCorrection: e.SpellingCorrection,
				Kind:               e.Kind,
			})
		}
		for _, sp := range jSpans {
			spans = append(spans, PrefixSpan{
				RuneLen: sp.RuneLen,
				Start:   base + sp.Start,
				End:     base + sp.End,
			})
		}
	}
	if cap(jEntries) <= 4096 {
		clear(jEntries)
		sc.entries = jEntries[:0]
		sc.spans = jSpans[:0]
		dictPrefixScratchPool.Put(sc)
	}
	return dst, spans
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

func isLayerEmpty(l Lexicon) bool {
	if el, ok := l.(EmptyLexicon); ok {
		return el.IsEmpty()
	}
	return false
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
		if isLayerEmpty(l) {
			continue
		}
		out = append(out, l.Lookup(reading)...)
	}
	return out
}

func (c *CompositeLexicon) AppendLookup(dst []Entry, reading string) []Entry {
	if c == nil || len(c.layers) == 0 {
		return dst
	}
	for _, l := range c.layers {
		if isLayerEmpty(l) {
			continue
		}
		if al, ok := l.(AppendLexicon); ok {
			dst = al.AppendLookup(dst, reading)
		} else {
			dst = append(dst, l.Lookup(reading)...)
		}
	}
	return dst
}

// AppendPrefixes implements PrefixLexicon across layered lexicons while
// preserving exact per-span layer ordering.
func (c *CompositeLexicon) AppendPrefixes(dst []Entry, spans []PrefixSpan, text string, maxRunes int) ([]Entry, []PrefixSpan) {
	if c == nil || len(c.layers) == 0 || text == "" || maxRunes <= 0 {
		return dst, spans
	}
	// Fast path: if only one layer is non-empty and implements PrefixLexicon,
	// delegate directly with zero intermediate merging.
	activeCount := 0
	var singleActive Lexicon
	for _, l := range c.layers {
		if !isLayerEmpty(l) {
			activeCount++
			singleActive = l
		}
	}
	if activeCount == 0 {
		return dst, spans
	}
	if activeCount == 1 {
		if pl, ok := singleActive.(PrefixLexicon); ok {
			return pl.AppendPrefixes(dst, spans, text, maxRunes)
		}
	}

	if maxRunes > 256 {
		maxRunes = 256
	}
	var endBytes [257]int
	limitRunes := 0
	for off, r := range text {
		if limitRunes >= maxRunes {
			break
		}
		limitRunes++
		endBytes[limitRunes] = off + utf8.RuneLen(r)
	}
	if limitRunes == 0 {
		return dst, spans
	}

	// If the final active layer is a PrefixLexicon (typically DictLexicon),
	// batch-query it once and merge with earlier non-empty overlay layers per L.
	lastIdx := len(c.layers) - 1
	for lastIdx >= 0 && isLayerEmpty(c.layers[lastIdx]) {
		lastIdx--
	}
	if lastIdx >= 0 {
		if pl, ok := c.layers[lastIdx].(PrefixLexicon); ok {
			csc := compositePrefixScratchPool.Get().(*compositePrefixScratch)
			plEntries, plSpans := pl.AppendPrefixes(csc.entries[:0], csc.spans[:0], text, limitRunes)
			spCursor := 0
			for L := 1; L <= limitRunes; L++ {
				start := len(dst)
				pStr := text[:endBytes[L]]
				for k := 0; k < lastIdx; k++ {
					lk := c.layers[k]
					if isLayerEmpty(lk) {
						continue
					}
					if al, ok := lk.(AppendLexicon); ok {
						dst = al.AppendLookup(dst, pStr)
					} else {
						dst = append(dst, lk.Lookup(pStr)...)
					}
				}
				if spCursor < len(plSpans) && plSpans[spCursor].RuneLen == L {
					sp := plSpans[spCursor]
					dst = append(dst, plEntries[sp.Start:sp.End]...)
					spCursor++
				}
				if len(dst) > start {
					spans = append(spans, PrefixSpan{
						RuneLen: L,
						Start:   start,
						End:     len(dst),
					})
				}
			}
			if cap(plEntries) <= 4096 {
				clear(plEntries)
				csc.entries = plEntries[:0]
				csc.spans = plSpans[:0]
				compositePrefixScratchPool.Put(csc)
			}
			return dst, spans
		}
	}

	for L := 1; L <= limitRunes; L++ {
		start := len(dst)
		dst = c.AppendLookup(dst, text[:endBytes[L]])
		if len(dst) > start {
			spans = append(spans, PrefixSpan{
				RuneLen: L,
				Start:   start,
				End:     len(dst),
			})
		}
	}
	return dst, spans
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
	_ PrefixLexicon = (*DictLexicon)(nil)
	_ POSResolver   = (*DictLexicon)(nil)
	_ Lexicon       = (*CompositeLexicon)(nil)
	_ AppendLexicon = (*CompositeLexicon)(nil)
	_ PrefixLexicon = (*CompositeLexicon)(nil)
	_ POSResolver   = (*CompositeLexicon)(nil)
	_ Connection    = (*conn.Matrix)(nil)
)

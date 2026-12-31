package ja

// converter.go implements a small exact n-best decoder over the subset of the
// Japanese lexicon model needed by Sora's MVP: reading lookup, unigram cost,
// optional left/right connection classes and unlisted katakana fallback.

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Entry is one dictionary token under a reading key.
type Entry struct {
	Surface            string
	Cost               int64 // native "smaller is better" cost after quantization/profile mapping
	Lid                int
	Rid                int
	POS                string
	POSRight           string
	SpellingCorrection bool
	Kind               uint8
}

// Lexicon is the read-only lookup view used by Converter.
type Lexicon interface {
	Lookup(reading string) []Entry
}

// MemoryLexicon is an immutable-by-convention fixture lexicon.
type MemoryLexicon map[string][]Entry

func (m MemoryLexicon) Lookup(reading string) []Entry { return m[reading] }

// Connection answers the cost from the previous token's right class to the
// current token's left class. ok=false means the transition is forbidden.
type Connection interface {
	Cost(previousRid, currentLid int) (cost int64, ok bool)
}

// Matrix is a dense synthetic connection table. Values are profile costs.
type Matrix struct {
	rows, cols int
	cost       []int64
	allowed    []bool
}

// NewMatrix creates a rows x cols matrix with every transition initially
// allowed at zero cost. Set transitions explicitly for non-synthetic use.
func NewMatrix(rows, cols int) (*Matrix, error) {
	if rows <= 0 || cols <= 0 || rows > 1<<20 || cols > 1<<20 {
		return nil, fmt.Errorf("ja: invalid matrix dimensions %dx%d", rows, cols)
	}
	if int64(rows)*int64(cols) > 1<<26 {
		return nil, fmt.Errorf("ja: matrix too large %dx%d", rows, cols)
	}
	m := &Matrix{rows: rows, cols: cols, cost: make([]int64, rows*cols), allowed: make([]bool, rows*cols)}
	for i := range m.allowed {
		m.allowed[i] = true
	}
	return m, nil
}

// Set assigns one transition.
func (m *Matrix) Set(prevRid, currentLid int, cost int64, allowed bool) error {
	if m == nil || prevRid < 0 || prevRid >= m.rows || currentLid < 0 || currentLid >= m.cols {
		return fmt.Errorf("ja: matrix cell out of range (%d,%d)", prevRid, currentLid)
	}
	idx := prevRid*m.cols + currentLid
	m.cost[idx] = cost
	m.allowed[idx] = allowed
	return nil
}

// Cost implements Connection.
func (m *Matrix) Cost(previousRid, currentLid int) (int64, bool) {
	if m == nil || previousRid < 0 || previousRid >= m.rows || currentLid < 0 || currentLid >= m.cols {
		return 0, false
	}
	idx := previousRid*m.cols + currentLid
	if !m.allowed[idx] {
		return 0, false
	}
	return m.cost[idx], true
}

// ConverterParams controls only the generic lattice formula. Zero-value
// penalties are mechanical defaults for fixtures and are not tuned quality
// parameters for any published dictionary.
type ConverterParams struct {
	BaseEdgePenalty   int64
	RuneLengthPenalty int64
	UnlistedFixed     int64
	UnlistedPerRune   int64
	ConnScale         int64
	ConnUnlistedCost  int64
	MaxSegmentRunes   int
	MaxFallbackRunes  int
	MaxCandidates     int
	BOSRid            int
	UseEOS            bool
	EOSLid            int
}

func (p ConverterParams) withMechanicalDefaults() ConverterParams {
	if p.MaxSegmentRunes <= 0 {
		p.MaxSegmentRunes = 24
	}
	if p.MaxFallbackRunes <= 0 {
		p.MaxFallbackRunes = 32
	}
	if p.MaxCandidates <= 0 {
		p.MaxCandidates = 32
	}
	if p.ConnScale < 0 {
		// A negative scale is representable in the formula, but hurts bounds
		// analysis and is almost certainly a configuration error.
		p.ConnScale = 0
	}
	return p
}

// Segment is one token of a candidate. Cost includes the entering connection
// (and, for the final segment, EOS when enabled), so sum(Segments.Cost)==Cost.
type Segment struct {
	Surface            string
	Reading            string
	Cost               int64
	POS                string
	POSRight           string
	Unlisted           bool
	Lid                int
	Rid                int
	SpellingCorrection bool
	Kind               uint8
}

// Candidate is a complete conversion result.
type Candidate struct {
	Surface  string
	Reading  string
	Cost     int64
	Segments []Segment
}

// Converter is immutable after construction and safe for concurrent Convert.
type Converter struct {
	lex Lexicon
	con Connection
	p   ConverterParams
}

// NewConverter validates the lattice configuration.
func NewConverter(lex Lexicon, con Connection, p ConverterParams) (*Converter, error) {
	if lex == nil {
		return nil, errors.New("ja: nil lexicon")
	}
	p = p.withMechanicalDefaults()
	if p.MaxSegmentRunes > 256 || p.MaxFallbackRunes > 256 || p.MaxCandidates > 256 {
		return nil, errors.New("ja: converter limits exceed supported bounds")
	}
	if p.ConnScale > 0 && con == nil {
		return nil, errors.New("ja: connection matrix required when ConnScale > 0")
	}
	if p.UseEOS && (p.EOSLid < 0 || p.BOSRid < 0) {
		return nil, errors.New("ja: invalid BOS/EOS class")
	}
	return &Converter{lex: lex, con: con, p: p}, nil
}

func addCost(a, b int64) (int64, bool) {
	if b > 0 && a > math.MaxInt64-b {
		return 0, false
	}
	if b < 0 && a < math.MinInt64-b {
		return 0, false
	}
	return a + b, true
}

func mulCost(a, b int64) (int64, bool) {
	if b == 0 || a == 0 {
		return 0, true
	}
	if a > 0 {
		if b > 0 {
			if a > math.MaxInt64/b {
				return 0, false
			}
		} else if b < math.MinInt64/a {
			return 0, false
		}
	} else {
		if b > 0 {
			if a < math.MinInt64/b {
				return 0, false
			}
		} else if a < math.MaxInt64/b {
			return 0, false
		}
	}
	return a * b, true
}

func add3(a, b, c int64) (int64, bool) {
	x, ok := addCost(a, b)
	if !ok {
		return 0, false
	}
	return addCost(x, c)
}

func normalizeReading(s string) (string, bool) {
	if s == "" || !utf8.ValidString(s) {
		return "", false
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			continue
		}
		if r >= 0xFF01 && r <= 0xFF5E {
			r -= 0xFEE0
		}
		if r >= 0x30A1 && r <= 0x30F6 {
			r -= 0x60
		}
		b.WriteRune(r)
	}
	return b.String(), b.Len() > 0
}

// NormalizeReading applies the exact reading normalization used by Converter
// to a dictionary key as well as to interactive input. Public dictionary
// compilers use it so their keys match the lookup path.
func NormalizeReading(s string) (string, bool) {
	return normalizeReading(s)
}

type stateKey struct {
	known bool
	rid   int
}

type partialPath struct {
	cost    int64
	surface string
	sig     string
	segs    []Segment
}

func partialLess(a, b partialPath) bool {
	if a.cost != b.cost {
		return a.cost < b.cost
	}
	if a.surface != b.surface {
		return a.surface < b.surface
	}
	return a.sig < b.sig
}

func extendSig(sig string, seg Segment) string {
	var b strings.Builder
	b.Grow(len(sig) + len(seg.Surface) + len(seg.Reading) + 24)
	b.WriteString(sig)
	b.WriteByte(0x1e)
	b.WriteString(seg.Surface)
	b.WriteByte(0x1f)
	b.WriteString(seg.Reading)
	b.WriteByte(0x1f)
	if seg.Unlisted {
		b.WriteByte('u')
	} else {
		b.WriteByte('d')
	}
	b.WriteByte(0x1f)
	b.WriteString(strconv.Itoa(seg.Lid))
	b.WriteByte(0x1f)
	b.WriteString(strconv.Itoa(seg.Rid))
	b.WriteByte(0x1f)
	if seg.SpellingCorrection {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	return b.String()
}

// boundary computes the transition cost from a prefix state to the next token.
// Unknown classes never index the matrix; every UNK-involved boundary costs
// ConnUnlistedCost*ConnScale, including BOS/EOS where applicable.
func (c *Converter) boundary(prevKnown bool, prevRid int, curKnown bool, curLid int) (int64, bool) {
	if c.p.ConnScale == 0 {
		return 0, true
	}
	if !prevKnown || !curKnown {
		return mulCost(c.p.ConnUnlistedCost, c.p.ConnScale)
	}
	v, ok := c.con.Cost(prevRid, curLid)
	if !ok {
		return 0, false
	}
	return mulCost(v, c.p.ConnScale)
}

func (c *Converter) eosCost(lastKnown bool, lastRid int) (int64, bool) {
	if !c.p.UseEOS {
		return 0, true
	}
	if c.p.ConnScale == 0 {
		return 0, true
	}
	if !lastKnown {
		return mulCost(c.p.ConnUnlistedCost, c.p.ConnScale)
	}
	v, ok := c.con.Cost(lastRid, c.p.EOSLid)
	if !ok {
		return 0, false
	}
	return mulCost(v, c.p.ConnScale)
}

func insertPartial(list []partialPath, p partialPath, keep int) []partialPath {
	list = append(list, p)
	if len(list) > keep*4 {
		sort.SliceStable(list, func(i, j int) bool { return partialLess(list[i], list[j]) })
		list = list[:keep]
	}
	return list
}

func trimPartial(list []partialPath, keep int) []partialPath {
	if len(list) <= 1 {
		return list
	}
	sort.SliceStable(list, func(i, j int) bool { return partialLess(list[i], list[j]) })
	out := list[:0]
	lastSig := ""
	for _, p := range list {
		if p.sig == lastSig && len(out) > 0 {
			continue
		}
		out = append(out, p)
		lastSig = p.sig
		if len(out) >= keep {
			break
		}
	}
	return out
}

// Convert returns up to MaxCandidates exact best paths over the finite lattice
// enumerated by the implementation. Equal-cost ties use surface UTF-8 bytes
// and then a stable segment signature; equal surfaces are deduplicated.
func (c *Converter) Convert(input string) []Candidate {
	if c == nil || c.lex == nil {
		return nil
	}
	norm, ok := normalizeReading(input)
	if !ok {
		return nil
	}
	runes := []rune(norm)
	n := len(runes)
	if n == 0 {
		return nil
	}
	byteOff := make([]int, n+1)
	for i, r := range runes {
		byteOff[i+1] = byteOff[i] + utf8.RuneLen(r)
	}
	keep := c.p.MaxCandidates
	layers := make([]map[stateKey][]partialPath, n+1)
	for i := range layers {
		layers[i] = make(map[stateKey][]partialPath)
	}
	baseKey := stateKey{known: true, rid: c.p.BOSRid}
	layers[0][baseKey] = []partialPath{{cost: 0}}

	for i := 0; i < n; i++ {
		if len(layers[i]) == 0 {
			continue
		}
		keys := make([]stateKey, 0, len(layers[i]))
		for key := range layers[i] {
			keys = append(keys, key)
			layers[i][key] = trimPartial(layers[i][key], keep)
		}
		sort.Slice(keys, func(a, b int) bool {
			if keys[a].known != keys[b].known {
				return keys[a].known
			}
			return keys[a].rid < keys[b].rid
		})
		for _, key := range keys {
			paths := layers[i][key]
			for _, pp := range paths {
				for L := 1; L <= c.p.MaxSegmentRunes && i+L <= n; L++ {
					reading := string(runes[i : i+L])
					// Dictionary tokens.
					for _, e := range c.lex.Lookup(reading) {
						if e.Surface == "" {
							continue
						}
						base, ok := addCost(e.Cost, c.p.BaseEdgePenalty)
						if !ok {
							continue
						}
						rl, ok := mulCost(c.p.RuneLengthPenalty, int64(L))
						if !ok {
							continue
						}
						base, ok = addCost(base, rl)
						if !ok {
							continue
						}
						conn, ok := c.boundary(key.known, key.rid, true, e.Lid)
						if !ok {
							continue
						}
						segCost, ok := addCost(base, conn)
						if !ok {
							continue
						}
						newCost, ok := addCost(pp.cost, segCost)
						if !ok {
							continue
						}
						seg := Segment{Surface: e.Surface, Reading: reading, Cost: segCost, POS: e.POS, POSRight: e.POSRight, Lid: e.Lid, Rid: e.Rid, SpellingCorrection: e.SpellingCorrection, Kind: e.Kind}
						segs := append(append([]Segment(nil), pp.segs...), seg)
						candidate := partialPath{cost: newCost, surface: pp.surface + e.Surface, sig: extendSig(pp.sig, seg), segs: segs}
						dest := stateKey{known: true, rid: e.Rid}
						layers[i+L][dest] = insertPartial(layers[i+L][dest], candidate, keep)
					}
					// Unlisted katakana fallback.
					if L <= c.p.MaxFallbackRunes {
						fc, ok := addCost(c.p.UnlistedFixed, int64(0))
						if ok {
							pr, ok2 := mulCost(c.p.UnlistedPerRune, int64(L))
							if ok2 {
								fc, ok = addCost(fc, pr)
							} else {
								ok = false
							}
						}
						if ok {
							conn, ok3 := c.boundary(key.known, key.rid, false, -1)
							if ok3 {
								segCost, ok4 := addCost(fc, conn)
								if ok4 {
									if nc, ok5 := addCost(pp.cost, segCost); ok5 {
										seg := Segment{Surface: kanaToKatakana(reading), Reading: reading, Cost: segCost, Unlisted: true, Lid: -1, Rid: -1}
										segs := append(append([]Segment(nil), pp.segs...), seg)
										candidate := partialPath{cost: nc, surface: pp.surface + seg.Surface, sig: extendSig(pp.sig, seg), segs: segs}
										dest := stateKey{known: false, rid: -1}
										layers[i+L][dest] = insertPartial(layers[i+L][dest], candidate, keep)
									}
								}
							}
						}
					}
				}
			}
		}
	}

	type finalPath struct {
		cost int64
		surf string
		sig  string
		segs []Segment
	}
	var finals []finalPath
	for key, paths := range layers[n] {
		for _, pp := range paths {
			eos, ok := c.eosCost(key.known, key.rid)
			if !ok {
				continue
			}
			total, ok := addCost(pp.cost, eos)
			if !ok {
				continue
			}
			segs := append([]Segment(nil), pp.segs...)
			if len(segs) > 0 && eos != 0 {
				adjusted, ok := addCost(segs[len(segs)-1].Cost, eos)
				if !ok {
					continue
				}
				segs[len(segs)-1].Cost = adjusted
			}
			finals = append(finals, finalPath{cost: total, surf: pp.surface, sig: pp.sig, segs: segs})
		}
	}
	sort.SliceStable(finals, func(i, j int) bool {
		if finals[i].cost != finals[j].cost {
			return finals[i].cost < finals[j].cost
		}
		if finals[i].surf != finals[j].surf {
			return finals[i].surf < finals[j].surf
		}
		return finals[i].sig < finals[j].sig
	})
	out := make([]Candidate, 0, keep)
	seen := make(map[string]bool, keep)
	for _, f := range finals {
		if seen[f.surf] {
			continue
		}
		seen[f.surf] = true
		out = append(out, Candidate{Surface: f.surf, Reading: norm, Cost: f.cost, Segments: f.segs})
		if len(out) >= keep {
			break
		}
	}
	return out
}

// CheckInvariants validates the segment-cost accounting of a candidate.
func CheckInvariants(c Candidate) error {
	var sum int64
	var surface, reading strings.Builder
	for _, s := range c.Segments {
		var ok bool
		sum, ok = addCost(sum, s.Cost)
		if !ok {
			return errors.New("segment cost overflow")
		}
		surface.WriteString(s.Surface)
		reading.WriteString(s.Reading)
	}
	if sum != c.Cost {
		return fmt.Errorf("segment sum %d != total %d", sum, c.Cost)
	}
	if surface.String() != c.Surface {
		return fmt.Errorf("surface mismatch %q != %q", surface.String(), c.Surface)
	}
	if reading.String() != c.Reading {
		return fmt.Errorf("reading mismatch %q != %q", reading.String(), c.Reading)
	}
	return nil
}

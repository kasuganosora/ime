package ja

// converter.go implements an exact Forward 1-Best Viterbi + Backward A* n-best
// lattice decoder for Sora's Japanese engine: reading lookup, unigram cost,
// optional left/right POS connection classes, unlisted katakana fallback, and
// optional spelling-correction penalty / unlisted proxy POS class.

import (
	"container/heap"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/kasuganosora/ime/internal/kana"
	"github.com/kasuganosora/ime/internal/safeint"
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

// ConverterParams controls the generic lattice formula. Zero-value penalties
// are mechanical defaults for fixtures and are not tuned quality parameters
// for any published dictionary.
type ConverterParams struct {
	BaseEdgePenalty           int64
	RuneLengthPenalty         int64
	UnlistedFixed             int64
	UnlistedPerRune           int64
	ConnScale                 int64
	ConnUnlistedCost          int64
	SpellingCorrectionPenalty int64 // optional extra penalty added to SpellingCorrection tokens (0 = none)
	UseUnlistedProxyClass     bool  // when true, unlisted katakana uses UnlistedProxyClass in conn matrix
	UnlistedProxyClass        int   // POS lid/rid used for unlisted katakana when UseUnlistedProxyClass is true
	MaxSegmentRunes           int
	MaxFallbackRunes          int
	MaxCandidates             int
	BOSRid                    int
	UseEOS                    bool
	EOSLid                    int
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
	lex      Lexicon
	appendLx AppendLexicon
	posRes   POSResolver
	con      Connection
	p        ConverterParams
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
	if (p.ConnScale > 0 || p.UseEOS) && p.BOSRid < 0 {
		return nil, errors.New("ja: invalid BOS class")
	}
	if p.UseEOS && p.EOSLid < 0 {
		return nil, errors.New("ja: invalid EOS class")
	}
	if p.UseUnlistedProxyClass && p.UnlistedProxyClass < 0 {
		return nil, errors.New("ja: invalid unlisted proxy class")
	}
	c := &Converter{lex: lex, con: con, p: p}
	if al, ok := lex.(AppendLexicon); ok {
		c.appendLx = al
	}
	if pr, ok := lex.(POSResolver); ok {
		c.posRes = pr
	}
	return c, nil
}

func addCost(a, b int64) (int64, bool) { return safeint.Add64(a, b) }
func mulCost(a, b int64) (int64, bool) { return safeint.Mul64(a, b) }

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

// latticeEdge is a single dictionary or unlisted candidate token on span [start, end).
type latticeEdge struct {
	start              int
	end                int
	baseCost           int64
	surface            string
	reading            string
	pos                string
	posRight           string
	lid                int
	rid                int
	known              bool
	unlisted           bool
	spellingCorrection bool
	kind               uint8
}

// edgeGroup groups homophones sharing the same (start, end, known, lid, rid),
// sorted by (baseCost ASC, surface ASC, sig ASC). Forward Viterbi relaxes each
// group once (typically using edges[edgeStart]), and backward A* expands
// siblings lazily one at a time.
type edgeGroup struct {
	start     int
	end       int
	known     bool
	lid       int
	rid       int
	edgeStart int
	edgeEnd   int
}

// fwdNode is a reachable forward Viterbi state (pos, stateKey).
type fwdNode struct {
	pos         int
	key         stateKey
	fwdBest     int64
	inGroupHead int // linked-list head into scratch.inLinks (-1 = none)
}

type inGroupLink struct {
	groupIdx int
	next     int
}

// astarNode is an immutable linked-list node representing a suffix from
// (pos, fwdNodeIdx) to (n, EOS). Heap items reference these by index so pushing
// onto the priority queue performs zero string or slice allocations.
type astarNode struct {
	f          int64
	g          int64
	pos        int
	fwdNodeIdx int // index into scratch.nodes
	edgeIdx    int // -1 for EOS seed at pos == n
	segCost    int64
	next       int    // index into scratch.astar (-1 for EOS seed)
	surf       string // populated on pop; children read next.surf in O(1)
	// Lazy sibling expansion metadata (for edgeGroup with > 1 homophones):
	groupIdx int // -1 if no sibling to expand
	edgeRank int // rank inside group (0 .. groupLen-1)
	connCost int64
	parentG  int64 // g of the suffix node `next`
}

type astarHeap struct {
	items []int // indices into nodes
	nodes []astarNode
	edges []latticeEdge
}

func (h *astarHeap) Len() int { return len(h.items) }

func (h *astarHeap) Less(i, j int) bool {
	a := h.nodes[h.items[i]]
	b := h.nodes[h.items[j]]
	if a.f != b.f {
		return a.f < b.f
	}
	// Higher pos pops FIRST on equal f so that by induction from pos=n down to
	// pos=0, every suffix of cost f at a lower pos is already in the heap before
	// any suffix of cost f at that lower pos is popped.
	if a.pos != b.pos {
		return a.pos > b.pos
	}
	if cmp := compareSuffixSurface(h.nodes, h.items[i], h.items[j], h.edges); cmp != 0 {
		return cmp < 0
	}
	if cmp := compareSuffixSig(h.nodes, h.items[i], h.items[j], h.edges); cmp != 0 {
		return cmp < 0
	}
	return h.items[i] < h.items[j]
}

func (h *astarHeap) Swap(i, j int) { h.items[i], h.items[j] = h.items[j], h.items[i] }

func (h *astarHeap) Push(x any) { h.items = append(h.items, x.(int)) }

func (h *astarHeap) Pop() any {
	old := h.items
	last := len(old) - 1
	v := old[last]
	h.items = old[:last]
	return v
}

// compareTwoPart compares (a1 + a2) vs (b1 + b2) without allocating.
func compareTwoPart(a1, a2, b1, b2 string) int {
	// Walk at most 2 parts per side using SIMD strings.Compare.
	ap, bp := 0, 0
	ao, bo := 0, 0
	var sa, sb string
	for {
		for ao >= len(sa) {
			if ap == 0 {
				sa = a1
				ap = 1
				ao = 0
			} else if ap == 1 {
				sa = a2
				ap = 2
				ao = 0
			} else {
				sa = ""
				break
			}
		}
		for bo >= len(sb) {
			if bp == 0 {
				sb = b1
				bp = 1
				bo = 0
			} else if bp == 1 {
				sb = b2
				bp = 2
				bo = 0
			} else {
				sb = ""
				break
			}
		}
		if ao >= len(sa) && bo >= len(sb) {
			return 0
		}
		if ao >= len(sa) {
			return -1
		}
		if bo >= len(sb) {
			return 1
		}
		m := len(sa) - ao
		if remB := len(sb) - bo; remB < m {
			m = remB
		}
		if cmp := strings.Compare(sa[ao:ao+m], sb[bo:bo+m]); cmp != 0 {
			return cmp
		}
		ao += m
		bo += m
	}
}

func compareSuffixSurface(nodes []astarNode, aIdx, bIdx int, edges []latticeEdge) int {
	an := &nodes[aIdx]
	bn := &nodes[bIdx]
	var a1, a2, b1, b2 string
	if an.edgeIdx >= 0 {
		a1 = edges[an.edgeIdx].surface
		if an.next >= 0 {
			a2 = nodes[an.next].surf
		}
	}
	if bn.edgeIdx >= 0 {
		b1 = edges[bn.edgeIdx].surface
		if bn.next >= 0 {
			b2 = nodes[bn.next].surf
		}
	}
	return compareTwoPart(a1, a2, b1, b2)
}

func appendEdgeSig(dst []byte, e *latticeEdge) []byte {
	dst = append(dst, 0x1e)
	dst = append(dst, e.surface...)
	dst = append(dst, 0x1f)
	dst = append(dst, e.reading...)
	dst = append(dst, 0x1f)
	if e.unlisted {
		dst = append(dst, 'u')
	} else {
		dst = append(dst, 'd')
	}
	dst = append(dst, 0x1f)
	dst = strconv.AppendInt(dst, int64(e.lid), 10)
	dst = append(dst, 0x1f)
	dst = strconv.AppendInt(dst, int64(e.rid), 10)
	dst = append(dst, 0x1f)
	if e.spellingCorrection {
		dst = append(dst, '1')
	} else {
		dst = append(dst, '0')
	}
	return dst
}

func compareSuffixSig(nodes []astarNode, aIdx, bIdx int, edges []latticeEdge) int {
	var bufA, bufB [128]byte
	var segA, segB []byte
	ai, bi := aIdx, bIdx
	ao, bo := 0, 0
	for {
		for ao >= len(segA) {
			for ai >= 0 && nodes[ai].edgeIdx < 0 {
				ai = nodes[ai].next
			}
			if ai < 0 {
				segA = nil
				ao = 0
				break
			}
			segA = appendEdgeSig(bufA[:0], &edges[nodes[ai].edgeIdx])
			ai = nodes[ai].next
			ao = 0
		}
		for bo >= len(segB) {
			for bi >= 0 && nodes[bi].edgeIdx < 0 {
				bi = nodes[bi].next
			}
			if bi < 0 {
				segB = nil
				bo = 0
				break
			}
			segB = appendEdgeSig(bufB[:0], &edges[nodes[bi].edgeIdx])
			bi = nodes[bi].next
			bo = 0
		}
		if segA == nil && segB == nil {
			return 0
		}
		if segA == nil {
			return -1
		}
		if segB == nil {
			return 1
		}
		m := len(segA) - ao
		if remB := len(segB) - bo; remB < m {
			m = remB
		}
		for k := 0; k < m; k++ {
			if segA[ao+k] != segB[bo+k] {
				if segA[ao+k] < segB[bo+k] {
					return -1
				}
				return 1
			}
		}
		ao += m
		bo += m
	}
}

func edgeLess(a, b latticeEdge) bool {
	if a.known != b.known {
		return a.known
	}
	if a.lid != b.lid {
		return a.lid < b.lid
	}
	if a.rid != b.rid {
		return a.rid < b.rid
	}
	if a.baseCost != b.baseCost {
		return a.baseCost < b.baseCost
	}
	if a.surface != b.surface {
		return a.surface < b.surface
	}
	var ba, bb [128]byte
	sa := appendEdgeSig(ba[:0], &a)
	sb := appendEdgeSig(bb[:0], &b)
	return string(sa) < string(sb)
}

// converterScratch pools reusable slices across Convert calls to keep steady-
// state heap churn minimal.
type converterScratch struct {
	runes       []rune
	runeByteOff []int
	entryBuf    []Entry
	edges       []latticeEdge
	groups      []edgeGroup
	layerGroups [][]int // per start pos: indices into groups
	nodes       []fwdNode
	layerNodes  [][]int            // per pos: indices into nodes
	layerMap    []map[stateKey]int // per pos: stateKey -> nodeIdx
	inLinks     []inGroupLink
	astar       []astarNode
	heapItems   []int
	popCount    []int                 // per fwdNodeIdx: number of distinct suffix surfaces popped
	seenSurf    []map[string]struct{} // per fwdNodeIdx: distinct suffix surfaces already popped
}

var converterScratchPool = sync.Pool{
	New: func() any { return &converterScratch{} },
}

func (sc *converterScratch) reset(n int) {
	sc.entryBuf = sc.entryBuf[:0]
	sc.edges = sc.edges[:0]
	sc.groups = sc.groups[:0]
	sc.nodes = sc.nodes[:0]
	sc.inLinks = sc.inLinks[:0]
	sc.astar = sc.astar[:0]
	sc.heapItems = sc.heapItems[:0]

	need := n + 1
	if cap(sc.layerGroups) < need {
		sc.layerGroups = make([][]int, need)
	} else {
		sc.layerGroups = sc.layerGroups[:need]
		for i := range sc.layerGroups {
			sc.layerGroups[i] = sc.layerGroups[i][:0]
		}
	}
	if cap(sc.layerNodes) < need {
		sc.layerNodes = make([][]int, need)
	} else {
		sc.layerNodes = sc.layerNodes[:need]
		for i := range sc.layerNodes {
			sc.layerNodes[i] = sc.layerNodes[i][:0]
		}
	}
	if cap(sc.layerMap) < need {
		sc.layerMap = make([]map[stateKey]int, need)
	} else {
		sc.layerMap = sc.layerMap[:need]
		for i := range sc.layerMap {
			if sc.layerMap[i] != nil {
				clear(sc.layerMap[i])
			}
		}
	}
}

func (sc *converterScratch) release() {
	// Cap retained pooled capacities so an occasional huge input never pins RAM.
	if cap(sc.edges) > 16384 || cap(sc.astar) > 32768 || cap(sc.nodes) > 8192 {
		return
	}
	// Clear string references before returning to pool.
	clear(sc.entryBuf[:cap(sc.entryBuf)])
	clear(sc.edges[:cap(sc.edges)])
	clear(sc.astar[:cap(sc.astar)])
	for i := range sc.seenSurf {
		if sc.seenSurf[i] != nil {
			clear(sc.seenSurf[i])
		}
	}
	converterScratchPool.Put(sc)
}

func (sc *converterScratch) ensureLayerMap(pos int) map[stateKey]int {
	m := sc.layerMap[pos]
	if m == nil {
		m = make(map[stateKey]int, 16)
		sc.layerMap[pos] = m
	}
	return m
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

	sc := converterScratchPool.Get().(*converterScratch)
	// Count runes and record UTF-8 byte offsets so span readings are zero-copy
	// subslices of norm instead of string(runes[i:i+L]) allocations.
	sc.runes = sc.runes[:0]
	sc.runeByteOff = sc.runeByteOff[:0]
	for byteOff, r := range norm {
		sc.runes = append(sc.runes, r)
		sc.runeByteOff = append(sc.runeByteOff, byteOff)
	}
	n := len(sc.runes)
	if n == 0 {
		converterScratchPool.Put(sc)
		return nil
	}
	sc.runeByteOff = append(sc.runeByteOff, len(norm))
	sc.reset(n)
	defer sc.release()

	keep := c.p.MaxCandidates
	maxSpan := c.p.MaxSegmentRunes
	if c.p.MaxFallbackRunes > maxSpan {
		maxSpan = c.p.MaxFallbackRunes
	}

	// Phase 1: Forward 1-Best Viterbi DP.
	// Collect edges ONCE per (i, L) span, group by (known, lid, rid), and
	// relax forward minimum costs to each reachable (pos, stateKey).
	bosKey := stateKey{known: true, rid: c.p.BOSRid}
	sc.nodes = append(sc.nodes, fwdNode{pos: 0, key: bosKey, fwdBest: 0, inGroupHead: -1})
	sc.layerNodes[0] = append(sc.layerNodes[0], 0)
	sc.ensureLayerMap(0)[bosKey] = 0

	for i := 0; i < n; i++ {
		if len(sc.layerNodes[i]) == 0 {
			continue
		}
		for L := 1; L <= maxSpan && i+L <= n; L++ {
			reading := norm[sc.runeByteOff[i]:sc.runeByteOff[i+L]]
			spanStart := len(sc.edges)

			if L <= c.p.MaxSegmentRunes {
				sc.entryBuf = sc.entryBuf[:0]
				if c.appendLx != nil {
					sc.entryBuf = c.appendLx.AppendLookup(sc.entryBuf, reading)
				} else {
					sc.entryBuf = append(sc.entryBuf, c.lex.Lookup(reading)...)
				}
				if len(sc.entryBuf) > 0 {
					rl, rlOK := mulCost(c.p.RuneLengthPenalty, int64(L))
					if rlOK {
						for _, e := range sc.entryBuf {
							if e.Surface == "" {
								continue
							}
							base, ok := addCost(e.Cost, c.p.BaseEdgePenalty)
							if !ok {
								continue
							}
							base, ok = addCost(base, rl)
							if !ok {
								continue
							}
							if e.SpellingCorrection && c.p.SpellingCorrectionPenalty != 0 {
								base, ok = addCost(base, c.p.SpellingCorrectionPenalty)
								if !ok {
									continue
								}
							}
							sc.edges = append(sc.edges, latticeEdge{
								start:              i,
								end:                i + L,
								baseCost:           base,
								surface:            e.Surface,
								reading:            reading,
								pos:                e.POS,
								posRight:           e.POSRight,
								lid:                e.Lid,
								rid:                e.Rid,
								known:              true,
								spellingCorrection: e.SpellingCorrection,
								kind:               e.Kind,
							})
						}
					}
				}
			}

			if L <= c.p.MaxFallbackRunes {
				if pr, ok := mulCost(c.p.UnlistedPerRune, int64(L)); ok {
					if fc, ok := addCost(c.p.UnlistedFixed, pr); ok {
						unkKnown := false
						unkLid, unkRid := -1, -1
						if c.p.UseUnlistedProxyClass {
							unkKnown = true
							unkLid = c.p.UnlistedProxyClass
							unkRid = c.p.UnlistedProxyClass
						}
						sc.edges = append(sc.edges, latticeEdge{
							start:    i,
							end:      i + L,
							baseCost: fc,
							surface:  kana.HiraganaToKatakana(reading),
							reading:  reading,
							lid:      unkLid,
							rid:      unkRid,
							known:    unkKnown,
							unlisted: true,
						})
					}
				}
			}

			spanEnd := len(sc.edges)
			if spanStart == spanEnd {
				continue
			}

			// Sort edges on span [i, i+L) by (known, lid, rid, baseCost, surface, sig)
			// so homophones with identical (known, lid, rid) form contiguous groups.
			spanEdges := sc.edges[spanStart:spanEnd]
			if len(spanEdges) > 1 {
				sort.Slice(spanEdges, func(a, b int) bool {
					return edgeLess(spanEdges[a], spanEdges[b])
				})
			}

			gStart := len(sc.groups)
			for idx := spanStart; idx < spanEnd; {
				first := sc.edges[idx]
				nextIdx := idx + 1
				for nextIdx < spanEnd &&
					sc.edges[nextIdx].known == first.known &&
					sc.edges[nextIdx].lid == first.lid &&
					sc.edges[nextIdx].rid == first.rid {
					nextIdx++
				}
				gIdx := len(sc.groups)
				sc.groups = append(sc.groups, edgeGroup{
					start:     i,
					end:       i + L,
					known:     first.known,
					lid:       first.lid,
					rid:       first.rid,
					edgeStart: idx,
					edgeEnd:   nextIdx,
				})
				sc.layerGroups[i] = append(sc.layerGroups[i], gIdx)
				idx = nextIdx
			}
			gEnd := len(sc.groups)

			// Relax forward 1-best Viterbi costs for all groups on span [i, i+L).
			destPos := i + L
			destMap := sc.ensureLayerMap(destPos)
			prevNodeIdxs := sc.layerNodes[i]
			for gIdx := gStart; gIdx < gEnd; gIdx++ {
				g := sc.groups[gIdx]
				destKey := stateKey{known: g.known, rid: g.rid}
				bestCost := int64(0)
				haveBest := false

				for _, uIdx := range prevNodeIdxs {
					u := sc.nodes[uIdx]
					connCost, ok := c.boundary(u.key.known, u.key.rid, g.known, g.lid)
					if !ok {
						continue
					}
					// Group edges are sorted by baseCost ascending, so edgeStart is
					// optimal unless adding connCost/fwdBest overflows int64.
					for eIdx := g.edgeStart; eIdx < g.edgeEnd; eIdx++ {
						segCost, ok := addCost(sc.edges[eIdx].baseCost, connCost)
						if !ok {
							continue
						}
						candCost, ok := addCost(u.fwdBest, segCost)
						if !ok {
							continue
						}
						if !haveBest || candCost < bestCost {
							bestCost = candCost
							haveBest = true
						}
						break
					}
				}
				if !haveBest {
					continue
				}

				vIdx, exists := destMap[destKey]
				if !exists {
					vIdx = len(sc.nodes)
					sc.nodes = append(sc.nodes, fwdNode{
						pos:         destPos,
						key:         destKey,
						fwdBest:     bestCost,
						inGroupHead: -1,
					})
					destMap[destKey] = vIdx
					sc.layerNodes[destPos] = append(sc.layerNodes[destPos], vIdx)
				} else if bestCost < sc.nodes[vIdx].fwdBest {
					sc.nodes[vIdx].fwdBest = bestCost
				}
				// Attach incoming group to destination node's backward adjacency list.
				linkIdx := len(sc.inLinks)
				sc.inLinks = append(sc.inLinks, inGroupLink{
					groupIdx: gIdx,
					next:     sc.nodes[vIdx].inGroupHead,
				})
				sc.nodes[vIdx].inGroupHead = linkIdx
			}
		}
	}

	if len(sc.layerNodes[n]) == 0 {
		return nil
	}

	// Phase 2: Backward A* K-Best Search from (n, EOS) to (0, BOS).
	numNodes := len(sc.nodes)
	if cap(sc.popCount) < numNodes {
		sc.popCount = make([]int, numNodes)
	} else {
		sc.popCount = sc.popCount[:numNodes]
		clear(sc.popCount)
	}
	if cap(sc.seenSurf) < numNodes {
		sc.seenSurf = make([]map[string]struct{}, numNodes)
	} else {
		sc.seenSurf = sc.seenSurf[:numNodes]
		for i := range sc.seenSurf {
			if sc.seenSurf[i] != nil {
				clear(sc.seenSurf[i])
			}
		}
	}

	pq := astarHeap{
		items: sc.heapItems[:0],
		nodes: sc.astar,
		edges: sc.edges,
	}

	pushAstar := func(an astarNode) {
		idx := len(pq.nodes)
		pq.nodes = append(pq.nodes, an)
		heap.Push(&pq, idx)
	}

	// Seed A* with every reachable final node at pos == n that has a legal EOS.
	for _, vIdx := range sc.layerNodes[n] {
		v := sc.nodes[vIdx]
		eos, ok := c.eosCost(v.key.known, v.key.rid)
		if !ok {
			continue
		}
		f, ok := addCost(v.fwdBest, eos)
		if !ok {
			continue
		}
		pushAstar(astarNode{
			f:          f,
			g:          eos,
			pos:        n,
			fwdNodeIdx: vIdx,
			edgeIdx:    -1,
			next:       -1,
			groupIdx:   -1,
		})
	}

	out := make([]Candidate, 0, keep)

	materializeSurface := func(cur astarNode) string {
		if cur.edgeIdx < 0 {
			return ""
		}
		head := sc.edges[cur.edgeIdx].surface
		if cur.next < 0 || pq.nodes[cur.next].surf == "" {
			return head
		}
		return head + pq.nodes[cur.next].surf
	}

	for pq.Len() > 0 && len(out) < keep {
		curIdx := heap.Pop(&pq).(int)
		cur := pq.nodes[curIdx]
		uIdx := cur.fwdNodeIdx

		// Rule 2: If node u already expanded `keep` distinct suffix surfaces,
		// every subsequent suffix at u is strictly worse in (g, surf, sig) and
		// can never participate in the top `keep` distinct-surface results.
		if sc.popCount[uIdx] >= keep {
			continue
		}

		// Lazily push next homophone sibling in the same (u, group, next) family.
		if cur.groupIdx >= 0 {
			g := sc.groups[cur.groupIdx]
			nextRank := cur.edgeRank + 1
			for g.edgeStart+nextRank < g.edgeEnd {
				eIdx := g.edgeStart + nextRank
				segCost, ok := addCost(sc.edges[eIdx].baseCost, cur.connCost)
				if !ok {
					nextRank++
					continue
				}
				newG, ok := addCost(segCost, cur.parentG)
				if !ok {
					nextRank++
					continue
				}
				newF, ok := addCost(sc.nodes[uIdx].fwdBest, newG)
				if !ok {
					nextRank++
					continue
				}
				pushAstar(astarNode{
					f:          newF,
					g:          newG,
					pos:        cur.pos,
					fwdNodeIdx: uIdx,
					edgeIdx:    eIdx,
					segCost:    segCost,
					next:       cur.next,
					groupIdx:   cur.groupIdx,
					edgeRank:   nextRank,
					connCost:   cur.connCost,
					parentG:    cur.parentG,
				})
				break
			}
		}

		// Rule 1: Deduplicate identical suffix surfaces at the same (pos, stateKey).
		var surf string
		if cur.pos < n {
			surf = materializeSurface(cur)
			seen := sc.seenSurf[uIdx]
			if seen == nil {
				seen = make(map[string]struct{}, 8)
				sc.seenSurf[uIdx] = seen
			}
			if _, dup := seen[surf]; dup {
				continue
			}
			seen[surf] = struct{}{}
			pq.nodes[curIdx].surf = surf
		}
		sc.popCount[uIdx]++

		// Complete path reached (0, BOS)!
		if cur.pos == 0 {
			cand, ok := c.buildCandidate(norm, surf, cur.g, pq.nodes, curIdx, sc.edges)
			if ok {
				out = append(out, cand)
			}
			continue
		}

		// Expand backward along every incoming edgeGroup ending at uIdx.
		for link := sc.nodes[uIdx].inGroupHead; link >= 0; link = sc.inLinks[link].next {
			gIdx := sc.inLinks[link].groupIdx
			g := sc.groups[gIdx]
			for _, prevIdx := range sc.layerNodes[g.start] {
				if sc.popCount[prevIdx] >= keep {
					continue
				}
				prevNode := sc.nodes[prevIdx]
				connCost, ok := c.boundary(prevNode.key.known, prevNode.key.rid, g.known, g.lid)
				if !ok {
					continue
				}
				// Push only the first valid edge (rank 0) of this homophone group;
				// subsequent siblings are pushed lazily when rank 0 is popped.
				for rank := 0; g.edgeStart+rank < g.edgeEnd; rank++ {
					eIdx := g.edgeStart + rank
					segCost, ok := addCost(sc.edges[eIdx].baseCost, connCost)
					if !ok {
						continue
					}
					newG, ok := addCost(segCost, cur.g)
					if !ok {
						continue
					}
					newF, ok := addCost(prevNode.fwdBest, newG)
					if !ok {
						continue
					}
					pushAstar(astarNode{
						f:          newF,
						g:          newG,
						pos:        g.start,
						fwdNodeIdx: prevIdx,
						edgeIdx:    eIdx,
						segCost:    segCost,
						next:       curIdx,
						groupIdx:   gIdx,
						edgeRank:   rank,
						connCost:   connCost,
						parentG:    cur.g,
					})
					break
				}
			}
		}
	}

	sc.astar = pq.nodes
	sc.heapItems = pq.items
	return out
}

func (c *Converter) buildCandidate(norm, surface string, totalCost int64, nodes []astarNode, headIdx int, edges []latticeEdge) (Candidate, bool) {
	// Count segments along the suffix linked list from pos=0 to pos=n.
	segCount := 0
	var eosCost int64
	for cur := headIdx; cur >= 0; cur = nodes[cur].next {
		if nodes[cur].edgeIdx >= 0 {
			segCount++
		} else {
			eosCost = nodes[cur].g
		}
	}
	segs := make([]Segment, 0, segCount)
	for cur := headIdx; cur >= 0; cur = nodes[cur].next {
		eIdx := nodes[cur].edgeIdx
		if eIdx < 0 {
			continue
		}
		e := edges[eIdx]
		pos, posRight := e.pos, e.posRight
		if !e.unlisted && pos == "" && posRight == "" && c.posRes != nil {
			pos, posRight = c.posRes.ResolvePOS(e.lid, e.rid)
		}
		segs = append(segs, Segment{
			Surface:            e.surface,
			Reading:            e.reading,
			Cost:               nodes[cur].segCost,
			POS:                pos,
			POSRight:           posRight,
			Unlisted:           e.unlisted,
			Lid:                e.lid,
			Rid:                e.rid,
			SpellingCorrection: e.spellingCorrection,
			Kind:               e.kind,
		})
	}
	if len(segs) > 0 && eosCost != 0 {
		adjusted, ok := addCost(segs[len(segs)-1].Cost, eosCost)
		if !ok {
			return Candidate{}, false
		}
		segs[len(segs)-1].Cost = adjusted
	}
	return Candidate{
		Surface:  surface,
		Reading:  norm,
		Cost:     totalCost,
		Segments: segs,
	}, true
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

package ja

// converter.go implements an exact Forward 1-Best Viterbi + Backward A* n-best
// lattice decoder for Sora's Japanese engine: reading lookup, unigram cost,
// optional left/right POS connection classes, unlisted katakana fallback, and
// optional spelling-correction penalty / unlisted proxy POS class.

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
	"unsafe"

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
	prefixLx PrefixLexicon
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
	if pl, ok := lex.(PrefixLexicon); ok {
		c.prefixLx = pl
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
	clean := true
	for _, r := range s {
		if unicode.IsControl(r) || unicode.IsSpace(r) ||
			(r >= 0xFF01 && r <= 0xFF5E) ||
			(r >= 0x30A1 && r <= 0x30F6) {
			clean = false
			break
		}
	}
	if clean {
		return s, true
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

type posLabel struct {
	pos      string
	posRight string
}

// latticeEdge is a single dictionary or unlisted candidate token on span [start, end).
// Packed to exactly 64 bytes (one cache line); explicit POS labels from synthetic or
// custom lexicons are stored in converterScratch.edgePOS via posIdx (-1 when empty).
type latticeEdge struct {
	baseCost           int64
	surface            string
	reading            string
	start              int32
	end                int32
	lid                int32
	rid                int32
	posIdx             int32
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
	ai, bi := h.items[i], h.items[j]
	a := &h.nodes[ai]
	b := &h.nodes[bi]
	if a.f != b.f {
		return a.f < b.f
	}
	// Higher pos pops FIRST on equal f so that by induction from pos=n down to
	// pos=0, every suffix of cost f at a lower pos is already in the heap before
	// any suffix of cost f at that lower pos is popped.
	if a.pos != b.pos {
		return a.pos > b.pos
	}
	if cmp := compareSuffixSurface(h.nodes, ai, bi, h.edges); cmp != 0 {
		return cmp < 0
	}
	if cmp := compareSuffixSig(h.nodes, ai, bi, h.edges); cmp != 0 {
		return cmp < 0
	}
	return ai < bi
}

func (h *astarHeap) push(x int) {
	h.items = append(h.items, x)
	i := len(h.items) - 1
	for i > 0 {
		parent := (i - 1) >> 1
		if !h.Less(i, parent) {
			break
		}
		h.items[i], h.items[parent] = h.items[parent], h.items[i]
		i = parent
	}
}

func (h *astarHeap) pop() int {
	last := len(h.items) - 1
	top := h.items[0]
	h.items[0] = h.items[last]
	h.items = h.items[:last]
	n := last
	i := 0
	for {
		left := 2*i + 1
		if left >= n {
			break
		}
		best := left
		if right := left + 1; right < n && h.Less(right, left) {
			best = right
		}
		if !h.Less(best, i) {
			break
		}
		h.items[i], h.items[best] = h.items[best], h.items[i]
		i = best
	}
	return top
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

func edgeCmp(a, b latticeEdge) int {
	if a.known != b.known {
		if a.known {
			return -1
		}
		return 1
	}
	if a.lid != b.lid {
		if a.lid < b.lid {
			return -1
		}
		return 1
	}
	if a.rid != b.rid {
		if a.rid < b.rid {
			return -1
		}
		return 1
	}
	if a.baseCost != b.baseCost {
		if a.baseCost < b.baseCost {
			return -1
		}
		return 1
	}
	if a.surface != b.surface {
		return strings.Compare(a.surface, b.surface)
	}
	var ba, bb [128]byte
	sa := appendEdgeSig(ba[:0], &a)
	sb := appendEdgeSig(bb[:0], &b)
	return bytes.Compare(sa, sb)
}

func sortSpanEdges(spanEdges []latticeEdge) {
	if len(spanEdges) <= 16 {
		for i := 1; i < len(spanEdges); i++ {
			cur := spanEdges[i]
			j := i - 1
			for j >= 0 && edgeCmp(cur, spanEdges[j]) < 0 {
				spanEdges[j+1] = spanEdges[j]
				j--
			}
			spanEdges[j+1] = cur
		}
		return
	}
	slices.SortFunc(spanEdges, edgeCmp)
}

const surfSlabSize = 32768

// converterScratch pools reusable slices across Convert calls to keep steady-
// state heap churn minimal.
type converterScratch struct {
	runes        []rune
	runeByteOff  []int
	entryBuf     []Entry
	prefixSpans  []PrefixSpan
	edges        []latticeEdge
	edgePOS      []posLabel
	groups       []edgeGroup
	layerGroups  [][]int // per start pos: indices into groups
	nodes        []fwdNode
	layerNodes   [][]int            // per pos: indices into nodes
	layerMap     []map[stateKey]int // per pos: stateKey -> nodeIdx
	inLinks      []inGroupLink
	astar        []astarNode
	heapItems    []int
	popCount     []int                 // per fwdNodeIdx: number of distinct suffix surfaces popped
	seenSmall    [][4]string           // per fwdNodeIdx: inline fast-path for first 4 suffix surfaces
	seenSmallLen []uint8               // per fwdNodeIdx: count in seenSmall (0..4)
	seenSurf     []map[string]struct{} // per fwdNodeIdx: overflow set when > 4 distinct surfaces pop
	surfSlabs    [][]byte              // pooled byte slabs for internal A* suffix strings
	surfSlabIdx  int
}

var converterScratchPool = sync.Pool{
	New: func() any { return &converterScratch{} },
}

func (sc *converterScratch) reset(n int) {
	sc.entryBuf = sc.entryBuf[:0]
	sc.prefixSpans = sc.prefixSpans[:0]
	sc.edges = sc.edges[:0]
	sc.edgePOS = sc.edgePOS[:0]
	sc.groups = sc.groups[:0]
	sc.nodes = sc.nodes[:0]
	sc.inLinks = sc.inLinks[:0]
	sc.astar = sc.astar[:0]
	sc.heapItems = sc.heapItems[:0]
	sc.surfSlabIdx = 0
	if len(sc.surfSlabs) > 0 {
		sc.surfSlabs[0] = sc.surfSlabs[0][:0]
	}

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

func (sc *converterScratch) allocInternalSuffix(head, tail string) string {
	if tail == "" {
		return head
	}
	need := len(head) + len(tail)
	if need == 0 {
		return ""
	}
	for sc.surfSlabIdx < len(sc.surfSlabs) {
		slab := sc.surfSlabs[sc.surfSlabIdx]
		if cap(slab)-len(slab) >= need {
			off := len(slab)
			slab = append(slab, head...)
			slab = append(slab, tail...)
			sc.surfSlabs[sc.surfSlabIdx] = slab
			return unsafe.String(&slab[off], need)
		}
		sc.surfSlabIdx++
		if sc.surfSlabIdx < len(sc.surfSlabs) {
			sc.surfSlabs[sc.surfSlabIdx] = sc.surfSlabs[sc.surfSlabIdx][:0]
		}
	}
	allocCap := surfSlabSize
	if need > allocCap {
		allocCap = need
	}
	slab := make([]byte, 0, allocCap)
	slab = append(slab, head...)
	slab = append(slab, tail...)
	sc.surfSlabs = append(sc.surfSlabs, slab)
	sc.surfSlabIdx = len(sc.surfSlabs) - 1
	return unsafe.String(&slab[0], need)
}

func (sc *converterScratch) release() {
	// Cap retained pooled capacities so an occasional huge input never pins RAM.
	if cap(sc.edges) > 16384 || cap(sc.astar) > 32768 || cap(sc.nodes) > 8192 {
		return
	}
	// Clear string references before returning to pool.
	clear(sc.entryBuf[:cap(sc.entryBuf)])
	clear(sc.edges[:cap(sc.edges)])
	clear(sc.edgePOS[:cap(sc.edgePOS)])
	clear(sc.astar[:cap(sc.astar)])
	clear(sc.seenSmall[:len(sc.seenSmall)])
	for i := range sc.seenSurf {
		if sc.seenSurf[i] != nil {
			clear(sc.seenSurf[i])
		}
	}
	if len(sc.surfSlabs) > 4 {
		sc.surfSlabs = sc.surfSlabs[:4]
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

	var kataNorm string
	kataSameOffsets := false
	if c.p.MaxFallbackRunes > 0 {
		kataNorm = kana.HiraganaToKatakana(norm)
		kataSameOffsets = len(kataNorm) == len(norm)
	}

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
		useBatchPrefix := c.prefixLx != nil && c.p.MaxSegmentRunes > 0
		spCursor := 0
		if useBatchPrefix {
			maxSegHere := c.p.MaxSegmentRunes
			if rem := n - i; rem < maxSegHere {
				maxSegHere = rem
			}
			sc.entryBuf, sc.prefixSpans = c.prefixLx.AppendPrefixes(
				sc.entryBuf[:0], sc.prefixSpans[:0], norm[sc.runeByteOff[i]:], maxSegHere,
			)
		}

		for L := 1; L <= maxSpan && i+L <= n; L++ {
			if useBatchPrefix && L > c.p.MaxFallbackRunes && spCursor >= len(sc.prefixSpans) {
				break
			}
			bStart, bEnd := sc.runeByteOff[i], sc.runeByteOff[i+L]
			reading := norm[bStart:bEnd]
			spanStart := len(sc.edges)

			if L <= c.p.MaxSegmentRunes {
				var spanEntries []Entry
				if useBatchPrefix {
					if spCursor < len(sc.prefixSpans) && sc.prefixSpans[spCursor].RuneLen == L {
						sp := sc.prefixSpans[spCursor]
						spanEntries = sc.entryBuf[sp.Start:sp.End]
						spCursor++
					}
				} else {
					sc.entryBuf = sc.entryBuf[:0]
					if c.appendLx != nil {
						sc.entryBuf = c.appendLx.AppendLookup(sc.entryBuf, reading)
					} else {
						sc.entryBuf = append(sc.entryBuf, c.lex.Lookup(reading)...)
					}
					spanEntries = sc.entryBuf
				}
				if len(spanEntries) > 0 {
					rl, rlOK := mulCost(c.p.RuneLengthPenalty, int64(L))
					if rlOK {
						for idxE := range spanEntries {
							e := &spanEntries[idxE]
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
							pIdx := int32(-1)
							if e.POS != "" || e.POSRight != "" {
								pIdx = int32(len(sc.edgePOS))
								sc.edgePOS = append(sc.edgePOS, posLabel{pos: e.POS, posRight: e.POSRight})
							}
							sc.edges = append(sc.edges, latticeEdge{
								baseCost:           base,
								surface:            e.Surface,
								reading:            reading,
								start:              int32(i),
								end:                int32(i + L),
								lid:                int32(e.Lid),
								rid:                int32(e.Rid),
								posIdx:             pIdx,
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
						unkLid, unkRid := int32(-1), int32(-1)
						if c.p.UseUnlistedProxyClass {
							unkKnown = true
							unkLid = int32(c.p.UnlistedProxyClass)
							unkRid = int32(c.p.UnlistedProxyClass)
						}
						var kataSurf string
						if kataSameOffsets {
							kataSurf = kataNorm[bStart:bEnd]
						} else {
							kataSurf = kana.HiraganaToKatakana(reading)
						}
						sc.edges = append(sc.edges, latticeEdge{
							baseCost: fc,
							surface:  kataSurf,
							reading:  reading,
							start:    int32(i),
							end:      int32(i + L),
							lid:      unkLid,
							rid:      unkRid,
							posIdx:   -1,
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
				sortSpanEdges(spanEdges)
			}

			gStart := len(sc.groups)
			for idx := spanStart; idx < spanEnd; {
				firstKnown := sc.edges[idx].known
				firstLid := sc.edges[idx].lid
				firstRid := sc.edges[idx].rid
				nextIdx := idx + 1
				for nextIdx < spanEnd &&
					sc.edges[nextIdx].known == firstKnown &&
					sc.edges[nextIdx].lid == firstLid &&
					sc.edges[nextIdx].rid == firstRid {
					nextIdx++
				}
				gIdx := len(sc.groups)
				sc.groups = append(sc.groups, edgeGroup{
					start:     i,
					end:       i + L,
					known:     firstKnown,
					lid:       int(firstLid),
					rid:       int(firstRid),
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
				g := &sc.groups[gIdx]
				destKey := stateKey{known: g.known, rid: g.rid}
				bestCost := int64(0)
				haveBest := false

				for _, uIdx := range prevNodeIdxs {
					u := &sc.nodes[uIdx]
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
	if cap(sc.seenSmall) < numNodes {
		sc.seenSmall = make([][4]string, numNodes)
		sc.seenSmallLen = make([]uint8, numNodes)
	} else {
		sc.seenSmall = sc.seenSmall[:numNodes]
		sc.seenSmallLen = sc.seenSmallLen[:numNodes]
		clear(sc.seenSmallLen)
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
		pq.push(idx)
	}

	// Seed A* with every reachable final node at pos == n that has a legal EOS.
	for _, vIdx := range sc.layerNodes[n] {
		v := &sc.nodes[vIdx]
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
	segBacking := make([]Segment, 0, keep*4)

	materializeSurface := func(edgeIdx, nextIdx int) string {
		if edgeIdx < 0 {
			return ""
		}
		head := sc.edges[edgeIdx].surface
		if nextIdx < 0 || pq.nodes[nextIdx].surf == "" {
			return head
		}
		return sc.allocInternalSuffix(head, pq.nodes[nextIdx].surf)
	}

	for pq.Len() > 0 && len(out) < keep {
		curIdx := pq.pop()
		cn := &pq.nodes[curIdx]
		uIdx := cn.fwdNodeIdx

		// Rule 2: If node u already expanded `keep` distinct suffix surfaces,
		// every subsequent suffix at u is strictly worse in (g, surf, sig) and
		// can never participate in the top `keep` distinct-surface results.
		if sc.popCount[uIdx] >= keep {
			continue
		}

		curPos := cn.pos
		curG := cn.g
		curEdgeIdx := cn.edgeIdx
		curNext := cn.next
		curGroupIdx := cn.groupIdx
		curEdgeRank := cn.edgeRank
		curConnCost := cn.connCost
		curParentG := cn.parentG

		// Lazily push next homophone sibling in the same (u, group, next) family.
		if curGroupIdx >= 0 {
			g := &sc.groups[curGroupIdx]
			nextRank := curEdgeRank + 1
			for g.edgeStart+nextRank < g.edgeEnd {
				eIdx := g.edgeStart + nextRank
				segCost, ok := addCost(sc.edges[eIdx].baseCost, curConnCost)
				if !ok {
					nextRank++
					continue
				}
				newG, ok := addCost(segCost, curParentG)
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
					pos:        curPos,
					fwdNodeIdx: uIdx,
					edgeIdx:    eIdx,
					segCost:    segCost,
					next:       curNext,
					groupIdx:   curGroupIdx,
					edgeRank:   nextRank,
					connCost:   curConnCost,
					parentG:    curParentG,
				})
				break
			}
		}

		// Rule 1: Deduplicate identical suffix surfaces at the same (pos, stateKey).
		var surf string
		if curPos < n {
			surf = materializeSurface(curEdgeIdx, curNext)
			smallCnt := int(sc.seenSmallLen[uIdx])
			dup := false
			for k := 0; k < smallCnt; k++ {
				if sc.seenSmall[uIdx][k] == surf {
					dup = true
					break
				}
			}
			if dup {
				continue
			}
			if smallCnt < 4 {
				sc.seenSmall[uIdx][smallCnt] = surf
				sc.seenSmallLen[uIdx] = uint8(smallCnt + 1)
			} else {
				seen := sc.seenSurf[uIdx]
				if seen == nil {
					seen = make(map[string]struct{}, 8)
					sc.seenSurf[uIdx] = seen
				}
				if _, exists := seen[surf]; exists {
					continue
				}
				seen[surf] = struct{}{}
			}
			pq.nodes[curIdx].surf = surf
		}
		sc.popCount[uIdx]++

		// Complete path reached (0, BOS)!
		if curPos == 0 {
			var cand Candidate
			var ok bool
			cand, segBacking, ok = c.buildCandidate(norm, strings.Clone(surf), curG, pq.nodes, curIdx, sc.edges, sc.edgePOS, segBacking)
			if ok {
				out = append(out, cand)
			}
			continue
		}

		// Expand backward along every incoming edgeGroup ending at uIdx.
		for link := sc.nodes[uIdx].inGroupHead; link >= 0; link = sc.inLinks[link].next {
			gIdx := sc.inLinks[link].groupIdx
			g := &sc.groups[gIdx]
			for _, prevIdx := range sc.layerNodes[g.start] {
				if sc.popCount[prevIdx] >= keep {
					continue
				}
				prevNode := &sc.nodes[prevIdx]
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
					newG, ok := addCost(segCost, curG)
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
						parentG:    curG,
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

func (c *Converter) buildCandidate(norm, surface string, totalCost int64, nodes []astarNode, headIdx int, edges []latticeEdge, edgePOS []posLabel, segBacking []Segment) (Candidate, []Segment, bool) {
	var eosCost int64
	segStart := len(segBacking)
	for cur := headIdx; cur >= 0; cur = nodes[cur].next {
		eIdx := nodes[cur].edgeIdx
		if eIdx < 0 {
			eosCost = nodes[cur].g
			continue
		}
		e := &edges[eIdx]
		var pos, posRight string
		if e.posIdx >= 0 && int(e.posIdx) < len(edgePOS) {
			pos = edgePOS[e.posIdx].pos
			posRight = edgePOS[e.posIdx].posRight
		} else if !e.unlisted && c.posRes != nil {
			pos, posRight = c.posRes.ResolvePOS(int(e.lid), int(e.rid))
		}
		segBacking = append(segBacking, Segment{
			Surface:            e.surface,
			Reading:            e.reading,
			Cost:               nodes[cur].segCost,
			POS:                pos,
			POSRight:           posRight,
			Unlisted:           e.unlisted,
			Lid:                int(e.lid),
			Rid:                int(e.rid),
			SpellingCorrection: e.spellingCorrection,
			Kind:               e.kind,
		})
	}
	segEnd := len(segBacking)
	segs := segBacking[segStart:segEnd:segEnd]
	if len(segs) > 0 && eosCost != 0 {
		adjusted, ok := addCost(segs[len(segs)-1].Cost, eosCost)
		if !ok {
			return Candidate{}, segBacking[:segStart], false
		}
		segs[len(segs)-1].Cost = adjusted
	}
	return Candidate{
		Surface:  surface,
		Reading:  norm,
		Cost:     totalCost,
		Segments: segs,
	}, segBacking, true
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

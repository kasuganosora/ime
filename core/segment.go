package imecore

// segment.go — 音节全切分、正字法 ü/v 归一、固定音素纠错规则、
// lu/nu→lv/nv 习惯纠错、方言模糊音展开，以及尾部前缀切分。

import (
	"cmp"
	"slices"
	"strings"
	"sync"
	"unicode"
)

const (
	// fuzzyUnitCost 将每单位 Seg.Fuzzy 映射为 Viterbi 路径代价（0.20/unit）：
	//   - 0 units (0.00): 精确音节 或 正字法撮口呼等价（xve→xue, qvan→quan, lve↔lue, nve↔nue）
	//   - 1 unit  (0.20): 固定音素拼写纠错规则（gn→ng, mg→ng, uen→un, iou→iu, uei→ui）
	//   - 3 units (0.60): 键盘习惯单向映射（lu→lv, nu→nv）
	//   - 5 units (1.00): 传统方言模糊音单步替换（zh↔z, ch↔c, sh↔s, n↔l, l↔r, h↔f, in↔ing, en↔eng, an↔ang）
	fuzzyUnitCost = 0.20

	costUnitOrtho    uint8 = 0
	costUnitPhonetic uint8 = 1
	costUnitHabit    uint8 = 3
	costUnitFuzzy    uint8 = 5

	maxPreseededAltKeyLen = 8
)

var (
	sylSet     map[string]bool
	sylPrefix  map[string]bool // 任意标准音节的前缀（含完整音节）
	sylExtends map[string]bool // 自身是音节，且还是更长音节的真前缀（ha → hao）

	// 预计算完备闭包缓存（按 (enableFuzzy, enablePhoneticCor) 4 种模式索引：bit0=fuzzy, bit1=phonetic）
	altCacheMap        [4]map[string][]sylAlt
	prefixAltsCacheMap [4]map[string][]string
	fuzzyOfMap         map[string][]string
)

func init() {
	sylSet = make(map[string]bool, len(baseSyllables))
	sylPrefix = make(map[string]bool, len(baseSyllables)*3)
	sylExtends = make(map[string]bool, len(baseSyllables))
	for _, s := range baseSyllables {
		sylSet[s] = true
	}
	for _, s := range baseSyllables {
		for i := 1; i <= len(s); i++ {
			p := s[:i]
			sylPrefix[p] = true
			if i < len(s) && sylSet[p] {
				sylExtends[p] = true
			}
		}
	}

	// 收集需要预计算候选的所有短串完备逆闭包（覆盖全部标准前缀、正字法 v 变体、1~2 步方言模糊与固定音素拼写逆映射），
	// 使查询期 getSylAlts / prefixLookupAlts 对长度 <= 8 的任意子串均为 O(1) 只读查表、零动态分配。
	seedStrings := make(map[string]bool, 2560)
	addWithPrefixes := func(s string) {
		if s == "" || len(s) > maxPreseededAltKeyLen {
			return
		}
		for i := 1; i <= len(s); i++ {
			seedStrings[s[:i]] = true
		}
	}
	for p := range sylPrefix {
		addWithPrefixes(p)
		if len(p) >= 2 && (p[0] == 'j' || p[0] == 'q' || p[0] == 'x' || p[0] == 'y' || p[0] == 'l' || p[0] == 'n') && p[1] == 'u' {
			addWithPrefixes(string(p[0]) + "v" + p[2:])
		}
	}
	for _, s := range orthographicUmlautSyllables {
		addWithPrefixes(s)
	}
	for round := 0; round < 3; round++ {
		snapshot := make([]string, 0, len(seedStrings))
		for s := range seedStrings {
			snapshot = append(snapshot, s)
		}
		for _, s := range snapshot {
			var inits [2]string
			ni := initialFuzzy(s, &inits)
			for i := 0; i < ni; i++ {
				addWithPrefixes(inits[i])
			}
			var fins [2]string
			nf := finalFuzzy(s, &fins)
			for i := 0; i < nf; i++ {
				addWithPrefixes(fins[i])
			}
			for _, inv := range inversePhoneticForms(s) {
				addWithPrefixes(inv)
			}
			if ortho := orthographicUmlautOf(s); ortho != "" {
				addWithPrefixes(ortho)
			}
			if len(s) >= 2 && (s[0] == 'j' || s[0] == 'q' || s[0] == 'x' || s[0] == 'y' || s[0] == 'l' || s[0] == 'n') && s[1] == 'u' {
				addWithPrefixes(string(s[0]) + "v" + s[2:])
			}
		}
	}

	for mode := 0; mode < 4; mode++ {
		ef := (mode & 1) != 0
		ep := (mode & 2) != 0
		m := make(map[string][]sylAlt, len(seedStrings)/2)
		for p := range seedStrings {
			if alts := computeSylAlts(p, ef, ep); len(alts) > 0 {
				m[p] = alts
			}
		}
		altCacheMap[mode] = m
	}

	for mode := 0; mode < 4; mode++ {
		ef := (mode & 1) != 0
		ep := (mode & 2) != 0
		pm := make(map[string][]string, len(seedStrings)/2)
		for p := range seedStrings {
			if len(p) >= 2 {
				if alts := computePrefixLookupAlts(p, ef, ep); len(alts) > 0 {
					pm[p] = alts
				}
			}
		}
		prefixAltsCacheMap[mode] = pm
	}

	fuzzyOfMap = make(map[string][]string, len(sylPrefix))
	for p := range sylPrefix {
		a1 := computeLegacyFuzzyAlts(p, 1)
		if len(a1) > 0 {
			ss := make([]string, len(a1))
			for i, a := range a1 {
				ss[i] = a.syl
			}
			fuzzyOfMap[p] = ss
		}
	}

	initTrigramBitmaps()
}

func normalizeKeys(s string) string {
	return NormalizeSyllable(s)
}

const (
	maxSeg      = 64 // 精确切分上限
	maxFuzzySeg = 32 // 模糊/音素纠错切分上限（独立计数，不占精确名额）
	maxFuzzy    = 2  // 一条路径上最多两处方言模糊替换
	maxPhonetic = 4  // 一条路径上最多四处固定音素/习惯替换
)

// Seg 表示一种音节切分方案。
// Partial 表示最后一个 token 是未完成的音节前缀（niha → ni + ha*）。
// Fuzzy 与 Syls 等长，以 fuzzyUnitCost (0.20) 为单位记录每个音节的替换代价（0 表示精确或正字法等价）。
// RawLen 与 Syls 等长，记录每个音节消耗的原始按键字符数（不含分隔符）。
// RawEnd 与 Syls 等长，记录每个音节在规范化原始输入串中的结束字节偏移（含分隔符，供部分选词精确切片）。
type Seg struct {
	Syls    []string
	Fuzzy   []uint8
	RawLen  []uint8
	RawEnd  []int
	Partial bool
}

type keyChunk struct {
	text  string
	start int
}

// splitKeyChunks 按撇号（xi'an）和空白（ni hao）切开显式音节边界，并保留每段在原串中的起始偏移。
func splitKeyChunks(s string) []keyChunk {
	var out []keyChunk
	start := -1
	for i, r := range s {
		sep := r == '\'' || unicode.IsSpace(r)
		if sep {
			if start >= 0 {
				out = append(out, keyChunk{text: s[start:i], start: start})
				start = -1
			}
		} else if start < 0 {
			start = i
		}
	}
	if start >= 0 {
		out = append(out, keyChunk{text: s[start:], start: start})
	}
	return out
}

// SegmentSyllables 返回按键串的合法切分方案；enableFuzzy 同时开启模糊音与音素纠错（兼容公开签名）。
func SegmentSyllables(keys string, enableFuzzy bool) []Seg {
	return segmentSyllablesOpts(keys, enableFuzzy, enableFuzzy)
}

// segmentSyllablesForConfig 按引擎配置独立门控方言模糊音（EnableFuzzy）与固定拼写纠错（EnableTypoCorrection）。
func segmentSyllablesForConfig(keys string, cfg Config) []Seg {
	return segmentSyllablesOpts(keys, cfg.EnableFuzzy, cfg.EnableTypoCorrection)
}

// withFullSegmentations 以零堆分配（单段无分隔符路径复用池化缓冲）枚举最多 maxKeep 条非 Partial 完整切分并传给 fn。
// fn 返回后底层切片即回收，切勿在 fn 外部保留 segs 引用。
func withFullSegmentations(keys string, cfg Config, maxKeep int, fn func(segs []Seg)) {
	syls := normalizeKeys(keys)
	if syls == "" || fn == nil {
		return
	}
	if !strings.ContainsAny(syls, "' \t\n\r") {
		sc := acquireSegScratch()
		defer releaseSegScratch(sc)
		sc.runChunk(syls, 0, false, cfg.EnableFuzzy, cfg.EnableTypoCorrection)
		segs := sc.viewAsTempSegs(maxKeep)
		if len(segs) > 0 {
			fn(segs)
		}
		return
	}
	segs := segmentSyllablesOptsFull(syls, false, cfg.EnableFuzzy, cfg.EnableTypoCorrection)
	if maxKeep > 0 && len(segs) > maxKeep {
		segs = segs[:maxKeep]
	}
	if len(segs) > 0 {
		fn(segs)
	}
}

func segmentSyllablesOpts(keys string, enableFuzzy, enablePhoneticCor bool) []Seg {
	syls := normalizeKeys(keys)
	if syls == "" {
		return nil
	}
	return segmentSyllablesOptsFull(syls, true, enableFuzzy, enablePhoneticCor)
}

func segmentSyllablesOptsFull(syls string, allowTailPartial, enableFuzzy, enablePhoneticCor bool) []Seg {
	if !strings.ContainsAny(syls, "' \t\n\r") {
		return segmentChunk(syls, 0, allowTailPartial, enableFuzzy, enablePhoneticCor)
	}
	chunks := splitKeyChunks(syls)
	if len(chunks) == 0 {
		return nil
	}
	if len(chunks) == 1 {
		return segmentChunk(chunks[0].text, chunks[0].start, allowTailPartial, enableFuzzy, enablePhoneticCor)
	}

	// 多段显式分隔：仅最后一段允许尾部前缀。
	partSegs := make([][]Seg, len(chunks))
	for i, ch := range chunks {
		allowPart := allowTailPartial && i == len(chunks)-1
		partSegs[i] = segmentChunk(ch.text, ch.start, allowPart, enableFuzzy, enablePhoneticCor)
		if len(partSegs[i]) == 0 {
			return nil
		}
	}

	maxTotalUnits := maxCostUnitsForMode(enableFuzzy, enablePhoneticCor)
	var exactRes []Seg
	var fuzzyRes []Seg
	seen := make(map[string]int) // segKey -> min totalUnits + 1

	var combine func(idx int, curS []string, curF, curR []uint8, curE []int, totalUnits int, partial bool)
	combine = func(idx int, curS []string, curF, curR []uint8, curE []int, totalUnits int, partial bool) {
		if totalUnits == 0 && len(exactRes) >= maxSeg {
			return
		}
		if totalUnits > 0 && len(fuzzyRes) >= maxFuzzySeg*2 {
			return
		}
		if idx == len(partSegs) {
			k := segKey(curS, partial)
			if prev, ok := seen[k]; ok && prev-1 <= totalUnits {
				return
			}
			seen[k] = totalUnits + 1
			seg := Seg{
				Syls:    append([]string(nil), curS...),
				Fuzzy:   append([]uint8(nil), curF...),
				RawLen:  append([]uint8(nil), curR...),
				RawEnd:  append([]int(nil), curE...),
				Partial: partial,
			}
			if totalUnits == 0 {
				exactRes = append(exactRes, seg)
			} else {
				fuzzyRes = append(fuzzyRes, seg)
			}
			return
		}
		for _, p := range partSegs[idx] {
			pf := segFuzzySum(p.Fuzzy)
			if totalUnits+pf > maxTotalUnits {
				continue
			}
			combine(idx+1,
				append(curS, p.Syls...),
				append(curF, p.Fuzzy...),
				append(curR, p.RawLen...),
				append(curE, p.RawEnd...),
				totalUnits+pf, p.Partial)
		}
	}
	combine(0, nil, nil, nil, nil, 0, false)
	return finalizeSegResults(exactRes, fuzzyRes)
}

func maxCostUnitsForMode(enableFuzzy, enablePhoneticCor bool) int {
	switch {
	case enableFuzzy && enablePhoneticCor:
		return int(costUnitFuzzy)*maxFuzzy + int(costUnitPhonetic)*2 // 12 units (2.40)
	case enableFuzzy:
		return int(costUnitFuzzy) * maxFuzzy // 10 units (2.00)
	case enablePhoneticCor:
		return int(costUnitHabit)*2 + int(costUnitPhonetic)*2 // 8 units (1.60, covers up to 4 phonetic or 2 habit+2 phonetic)
	default:
		return 0
	}
}

func finalizeSegResults(exactRes, fuzzyRes []Seg) []Seg {
	if len(fuzzyRes) > 1 {
		slices.SortStableFunc(fuzzyRes, func(a, b Seg) int {
			return cmp.Compare(segFuzzySum(a.Fuzzy), segFuzzySum(b.Fuzzy))
		})
	}
	if len(fuzzyRes) > maxFuzzySeg {
		fuzzyRes = fuzzyRes[:maxFuzzySeg]
	}
	if len(fuzzyRes) == 0 {
		return exactRes
	}
	if len(exactRes) == 0 {
		return fuzzyRes
	}
	out := make([]Seg, 0, len(exactRes)+len(fuzzyRes))
	out = append(out, exactRes...)
	out = append(out, fuzzyRes...)
	return out
}

func segFuzzySum(f []uint8) int {
	n := 0
	for _, v := range f {
		n += int(v)
	}
	return n
}

func segKey(syls []string, partial bool) string {
	if !partial {
		return strings.Join(syls, " ")
	}
	return strings.Join(syls, " ") + "*"
}

func fnv64aSegKey(syls []string, partial bool) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for i, s := range syls {
		if i > 0 {
			h ^= uint64(' ')
			h *= prime64
		}
		for j := 0; j < len(s); j++ {
			h ^= uint64(s[j])
			h *= prime64
		}
	}
	if partial {
		h ^= uint64('*')
		h *= prime64
	}
	return h
}

type sylAlt struct {
	syl       string
	costUnits uint8
	fuzzyStep uint8 // 消耗的方言模糊步数（0..2）
	phonStep  uint8 // 消耗的固定音素/习惯步数（0..2）
}

func getSylAlts(s string, enableFuzzy, enablePhoneticCor bool) []sylAlt {
	if s == "" {
		return nil
	}
	mode := 0
	if enableFuzzy {
		mode |= 1
	}
	if enablePhoneticCor {
		mode |= 2
	}
	if len(s) <= maxPreseededAltKeyLen {
		return altCacheMap[mode][s]
	}
	if cached, ok := altCacheMap[mode][s]; ok {
		return cached
	}
	return computeSylAlts(s, enableFuzzy, enablePhoneticCor)
}

type rawSegRec struct {
	off     int32
	n       int32
	units   int
	partial bool
}

type segScratch struct {
	curS      []string
	curF      []uint8
	curR      []uint8
	curE      []int
	exactRecs []rawSegRec
	fuzzyRecs []rawSegRec
	arenaS    []string
	arenaF    []uint8
	arenaR    []uint8
	arenaE    []int
	deadExact []bool
	seen      map[uint64]int   // hash -> bestUnits + 1
	seenRec   map[uint64]int32 // hash -> >=0 fuzzyRecs idx, <0 -(exactRecs idx + 1)
	deadAlt   map[uint32]bool
	outSegs   []Seg
}

var segScratchPool = sync.Pool{
	New: func() any {
		return &segScratch{
			curS:      make([]string, 0, 32),
			curF:      make([]uint8, 0, 32),
			curR:      make([]uint8, 0, 32),
			curE:      make([]int, 0, 32),
			exactRecs: make([]rawSegRec, 0, maxSeg),
			fuzzyRecs: make([]rawSegRec, 0, maxFuzzySeg*2),
			arenaS:    make([]string, 0, 512),
			arenaF:    make([]uint8, 0, 512),
			arenaR:    make([]uint8, 0, 512),
			arenaE:    make([]int, 0, 512),
			deadExact: make([]bool, 0, 64),
			seen:      make(map[uint64]int, 128),
			seenRec:   make(map[uint64]int32, 128),
			deadAlt:   make(map[uint32]bool, 128),
			outSegs:   make([]Seg, 0, maxSeg+maxFuzzySeg),
		}
	},
}

func acquireSegScratch() *segScratch {
	return segScratchPool.Get().(*segScratch)
}

func releaseSegScratch(sc *segScratch) {
	clear(sc.curS)
	sc.curS = sc.curS[:0]
	sc.curF = sc.curF[:0]
	sc.curR = sc.curR[:0]
	sc.curE = sc.curE[:0]
	sc.exactRecs = sc.exactRecs[:0]
	sc.fuzzyRecs = sc.fuzzyRecs[:0]
	if cap(sc.arenaS) > 4096 {
		sc.arenaS = make([]string, 0, 512)
		sc.arenaF = make([]uint8, 0, 512)
		sc.arenaR = make([]uint8, 0, 512)
		sc.arenaE = make([]int, 0, 512)
	} else {
		clear(sc.arenaS)
		sc.arenaS = sc.arenaS[:0]
		sc.arenaF = sc.arenaF[:0]
		sc.arenaR = sc.arenaR[:0]
		sc.arenaE = sc.arenaE[:0]
	}
	sc.deadExact = sc.deadExact[:0]
	if len(sc.seen) > 1024 {
		sc.seen = make(map[uint64]int, 128)
		sc.seenRec = make(map[uint64]int32, 128)
	} else {
		clear(sc.seen)
		clear(sc.seenRec)
	}
	if len(sc.deadAlt) > 2048 {
		sc.deadAlt = make(map[uint32]bool, 128)
	} else {
		clear(sc.deadAlt)
	}
	clear(sc.outSegs)
	sc.outSegs = sc.outSegs[:0]
	segScratchPool.Put(sc)
}

func (sc *segScratch) recMatches(code int32, curS []string, partial bool) bool {
	var r rawSegRec
	if code < 0 {
		r = sc.exactRecs[int(-code-1)]
	} else {
		r = sc.fuzzyRecs[int(code)]
	}
	if r.partial != partial || int(r.n) != len(curS) {
		return false
	}
	s := sc.arenaS[r.off : r.off+r.n]
	for i := range curS {
		if s[i] != curS[i] {
			return false
		}
	}
	return true
}

func (sc *segScratch) appendArena(curS []string, curF, curR []uint8, curE []int) (off, n int32) {
	off = int32(len(sc.arenaS))
	n = int32(len(curS))
	sc.arenaS = append(sc.arenaS, curS...)
	sc.arenaF = append(sc.arenaF, curF...)
	sc.arenaR = append(sc.arenaR, curR...)
	sc.arenaE = append(sc.arenaE, curE...)
	return off, n
}

func (sc *segScratch) record(curS []string, curF, curR []uint8, curE []int, partial bool, totalUnits int) {
	if len(curS) == 0 {
		return
	}
	if totalUnits == 0 && len(sc.exactRecs) >= maxSeg {
		return
	}
	if totalUnits > 0 && len(sc.fuzzyRecs) >= maxFuzzySeg*2 {
		return
	}
	kh := fnv64aSegKey(curS, partial)
	for {
		prev, ok := sc.seen[kh]
		if !ok {
			break
		}
		code := sc.seenRec[kh]
		if !sc.recMatches(code, curS, partial) {
			kh++
			continue
		}
		if prev-1 <= totalUnits {
			return
		}
		sc.seen[kh] = totalUnits + 1
		if prev-1 > 0 && totalUnits > 0 && code >= 0 {
			off, n := sc.appendArena(curS, curF, curR, curE)
			sc.fuzzyRecs[code] = rawSegRec{off: off, n: n, units: totalUnits, partial: partial}
			return
		}
		break
	}
	off, n := sc.appendArena(curS, curF, curR, curE)
	sc.seen[kh] = totalUnits + 1
	rec := rawSegRec{off: off, n: n, units: totalUnits, partial: partial}
	if totalUnits == 0 {
		idx := int32(len(sc.exactRecs))
		sc.exactRecs = append(sc.exactRecs, rec)
		sc.seenRec[kh] = -(idx + 1)
	} else {
		idx := int32(len(sc.fuzzyRecs))
		sc.fuzzyRecs = append(sc.fuzzyRecs, rec)
		sc.seenRec[kh] = idx
	}
}

func (sc *segScratch) sortAndTrimFuzzy() {
	if len(sc.fuzzyRecs) > 1 {
		slices.SortStableFunc(sc.fuzzyRecs, func(a, b rawSegRec) int {
			return cmp.Compare(a.units, b.units)
		})
	}
	if len(sc.fuzzyRecs) > maxFuzzySeg {
		sc.fuzzyRecs = sc.fuzzyRecs[:maxFuzzySeg]
	}
}

// materializeOwned 将切分结果一次性打包进 4 个连续切片块返回（独立所有权，并发安全，消除逐 Seg 4 次小切片分配）。
func (sc *segScratch) materializeOwned() []Seg {
	sc.sortAndTrimFuzzy()
	totalSegs := len(sc.exactRecs) + len(sc.fuzzyRecs)
	if totalSegs == 0 {
		return nil
	}
	totalToks := 0
	for i := range sc.exactRecs {
		totalToks += int(sc.exactRecs[i].n)
	}
	for i := range sc.fuzzyRecs {
		totalToks += int(sc.fuzzyRecs[i].n)
	}
	out := make([]Seg, 0, totalSegs)
	slabS := make([]string, totalToks)
	slabU8 := make([]uint8, totalToks*2)
	slabE := make([]int, totalToks)
	tokPos := 0
	u8Pos := 0

	emit := func(r rawSegRec) {
		n := int(r.n)
		s := slabS[tokPos : tokPos+n : tokPos+n]
		copy(s, sc.arenaS[r.off:r.off+r.n])
		f := slabU8[u8Pos : u8Pos+n : u8Pos+n]
		copy(f, sc.arenaF[r.off:r.off+r.n])
		rl := slabU8[u8Pos+n : u8Pos+2*n : u8Pos+2*n]
		copy(rl, sc.arenaR[r.off:r.off+r.n])
		e := slabE[tokPos : tokPos+n : tokPos+n]
		copy(e, sc.arenaE[r.off:r.off+r.n])
		tokPos += n
		u8Pos += 2 * n
		out = append(out, Seg{Syls: s, Fuzzy: f, RawLen: rl, RawEnd: e, Partial: r.partial})
	}
	for _, r := range sc.exactRecs {
		emit(r)
	}
	for _, r := range sc.fuzzyRecs {
		emit(r)
	}
	return out
}

// viewAsTempSegs 以零分配方式将切分结果映射为借用池内存的临时 []Seg 视图（仅在 releaseSegScratch 前有效）。
func (sc *segScratch) viewAsTempSegs(maxKeep int) []Seg {
	sc.sortAndTrimFuzzy()
	totalSegs := len(sc.exactRecs) + len(sc.fuzzyRecs)
	if totalSegs == 0 {
		return nil
	}
	if maxKeep > 0 && totalSegs > maxKeep {
		totalSegs = maxKeep
	}
	out := sc.outSegs[:0]
	emit := func(r rawSegRec) {
		s := sc.arenaS[r.off : r.off+r.n : r.off+r.n]
		f := sc.arenaF[r.off : r.off+r.n : r.off+r.n]
		rl := sc.arenaR[r.off : r.off+r.n : r.off+r.n]
		e := sc.arenaE[r.off : r.off+r.n : r.off+r.n]
		out = append(out, Seg{Syls: s, Fuzzy: f, RawLen: rl, RawEnd: e, Partial: r.partial})
	}
	for _, r := range sc.exactRecs {
		if len(out) >= totalSegs {
			break
		}
		emit(r)
	}
	for _, r := range sc.fuzzyRecs {
		if len(out) >= totalSegs {
			break
		}
		emit(r)
	}
	sc.outSegs = out
	return out
}

func (sc *segScratch) runChunk(syls string, baseOff int, allowPartial, enableFuzzy, enablePhoneticCor bool) {
	if cap(sc.deadExact) < len(syls)+1 {
		sc.deadExact = make([]bool, len(syls)+1)
	} else {
		sc.deadExact = sc.deadExact[:len(syls)+1]
		clear(sc.deadExact)
	}
	deadExact := sc.deadExact

	// Pass 0: 精确切分 + 零代价正字法撮口呼归一（xve→xue, qvan→quan, lve↔lue, nve↔nue）
	var dfsExact func(pos int)
	dfsExact = func(pos int) {
		if len(sc.exactRecs) >= maxSeg || deadExact[pos] {
			return
		}
		before := len(sc.exactRecs)
		rest := syls[pos:]
		if rest == "" {
			sc.record(sc.curS, sc.curF, sc.curR, sc.curE, false, 0)
			return
		}
		maxL := 6
		if maxL > len(rest) {
			maxL = len(rest)
		}
		for L := maxL; L >= 1; L-- {
			s := rest[:L]
			endOff := baseOff + pos + L
			if sylSet[s] {
				sc.curS = append(sc.curS, s)
				sc.curF = append(sc.curF, 0)
				sc.curR = append(sc.curR, uint8(L))
				sc.curE = append(sc.curE, endOff)
				dfsExact(pos + L)
				sc.curS = sc.curS[:len(sc.curS)-1]
				sc.curF = sc.curF[:len(sc.curF)-1]
				sc.curR = sc.curR[:len(sc.curR)-1]
				sc.curE = sc.curE[:len(sc.curE)-1]
				if len(sc.exactRecs) >= maxSeg {
					return
				}
			}
			if ortho := orthographicUmlautOf(s); ortho != "" && sylSet[ortho] {
				sc.curS = append(sc.curS, ortho)
				sc.curF = append(sc.curF, 0)
				sc.curR = append(sc.curR, uint8(L))
				sc.curE = append(sc.curE, endOff)
				dfsExact(pos + L)
				sc.curS = sc.curS[:len(sc.curS)-1]
				sc.curF = sc.curF[:len(sc.curF)-1]
				sc.curR = sc.curR[:len(sc.curR)-1]
				sc.curE = sc.curE[:len(sc.curE)-1]
				if len(sc.exactRecs) >= maxSeg {
					return
				}
			}
		}
		if allowPartial {
			if pSyl, ok := restPartialToken(rest, false, false); ok {
				sc.curS = append(sc.curS, pSyl)
				sc.curF = append(sc.curF, 0)
				sc.curR = append(sc.curR, uint8(len(rest)))
				sc.curE = append(sc.curE, baseOff+len(syls))
				sc.record(sc.curS, sc.curF, sc.curR, sc.curE, true, 0)
				sc.curS = sc.curS[:len(sc.curS)-1]
				sc.curF = sc.curF[:len(sc.curF)-1]
				sc.curR = sc.curR[:len(sc.curR)-1]
				sc.curE = sc.curE[:len(sc.curE)-1]
			}
		}
		if len(sc.exactRecs) == before && len(sc.exactRecs) < maxSeg {
			deadExact[pos] = true
		}
	}
	dfsExact(0)

	if !enableFuzzy && !enablePhoneticCor {
		return
	}

	maxUnits := maxCostUnitsForMode(enableFuzzy, enablePhoneticCor)
	maxF := 0
	if enableFuzzy {
		maxF = maxFuzzy
	}
	maxP := 0
	if enablePhoneticCor || enableFuzzy {
		maxP = maxPhonetic
	}

	// Pass 1: 受控音素纠错 + 习惯 lu/nu + 方言模糊切分，带死状态记忆化与步数上界保证极端长串 O(N)
	deadAlt := sc.deadAlt
	altSteps := 0
	maxAltSteps := 4096
	if len(syls) > 40 {
		maxAltSteps = 1024
	}
	var dfsAlt func(pos, usedUnits, usedF, usedP int)
	dfsAlt = func(pos, usedUnits, usedF, usedP int) {
		if len(sc.fuzzyRecs) >= maxFuzzySeg*2 || altSteps >= maxAltSteps {
			return
		}
		stateKey := (uint32(pos) << 12) | (uint32(usedUnits) << 6) | (uint32(usedF) << 3) | uint32(usedP)
		if deadAlt[stateKey] {
			return
		}
		altSteps++
		before := len(sc.fuzzyRecs)
		rest := syls[pos:]
		if rest == "" {
			if usedUnits > 0 {
				sc.record(sc.curS, sc.curF, sc.curR, sc.curE, false, usedUnits)
			}
			return
		}
		maxL := 6
		if maxL > len(rest) {
			maxL = len(rest)
		}
		for L := maxL; L >= 1; L-- {
			s := rest[:L]
			endOff := baseOff + pos + L
			if sylSet[s] {
				sc.curS = append(sc.curS, s)
				sc.curF = append(sc.curF, 0)
				sc.curR = append(sc.curR, uint8(L))
				sc.curE = append(sc.curE, endOff)
				dfsAlt(pos+L, usedUnits, usedF, usedP)
				sc.curS = sc.curS[:len(sc.curS)-1]
				sc.curF = sc.curF[:len(sc.curF)-1]
				sc.curR = sc.curR[:len(sc.curR)-1]
				sc.curE = sc.curE[:len(sc.curE)-1]
				if len(sc.fuzzyRecs) >= maxFuzzySeg*2 || altSteps >= maxAltSteps {
					return
				}
			}
			if ortho := orthographicUmlautOf(s); ortho != "" && sylSet[ortho] {
				sc.curS = append(sc.curS, ortho)
				sc.curF = append(sc.curF, 0)
				sc.curR = append(sc.curR, uint8(L))
				sc.curE = append(sc.curE, endOff)
				dfsAlt(pos+L, usedUnits, usedF, usedP)
				sc.curS = sc.curS[:len(sc.curS)-1]
				sc.curF = sc.curF[:len(sc.curF)-1]
				sc.curR = sc.curR[:len(sc.curR)-1]
				sc.curE = sc.curE[:len(sc.curE)-1]
				if len(sc.fuzzyRecs) >= maxFuzzySeg*2 || altSteps >= maxAltSteps {
					return
				}
			}
			for _, alt := range getSylAlts(s, enableFuzzy, enablePhoneticCor) {
				if alt.costUnits == 0 || !sylSet[alt.syl] {
					continue
				}
				nu := usedUnits + int(alt.costUnits)
				nf := usedF + int(alt.fuzzyStep)
				np := usedP + int(alt.phonStep)
				if nu > maxUnits || nf > maxF || np > maxP {
					continue
				}
				sc.curS = append(sc.curS, alt.syl)
				sc.curF = append(sc.curF, alt.costUnits)
				sc.curR = append(sc.curR, uint8(L))
				sc.curE = append(sc.curE, endOff)
				dfsAlt(pos+L, nu, nf, np)
				sc.curS = sc.curS[:len(sc.curS)-1]
				sc.curF = sc.curF[:len(sc.curF)-1]
				sc.curR = sc.curR[:len(sc.curR)-1]
				sc.curE = sc.curE[:len(sc.curE)-1]
				if len(sc.fuzzyRecs) >= maxFuzzySeg*2 || altSteps >= maxAltSteps {
					return
				}
			}
		}
		if allowPartial && usedUnits > 0 {
			if pSyl, ok := restPartialToken(rest, enableFuzzy, enablePhoneticCor); ok {
				sc.curS = append(sc.curS, pSyl)
				sc.curF = append(sc.curF, 0)
				sc.curR = append(sc.curR, uint8(len(rest)))
				sc.curE = append(sc.curE, baseOff+len(syls))
				sc.record(sc.curS, sc.curF, sc.curR, sc.curE, true, usedUnits)
				sc.curS = sc.curS[:len(sc.curS)-1]
				sc.curF = sc.curF[:len(sc.curF)-1]
				sc.curR = sc.curR[:len(sc.curR)-1]
				sc.curE = sc.curE[:len(sc.curE)-1]
			}
		}
		if len(sc.fuzzyRecs) == before && len(sc.fuzzyRecs) < maxFuzzySeg*2 && altSteps < maxAltSteps && usedUnits > 0 {
			deadAlt[stateKey] = true
		}
	}
	dfsAlt(0, 0, 0, 0)
}

func segmentChunk(syls string, baseOff int, allowPartial, enableFuzzy, enablePhoneticCor bool) []Seg {
	if syls == "" {
		return nil
	}
	sc := acquireSegScratch()
	defer releaseSegScratch(sc)
	sc.runChunk(syls, baseOff, allowPartial, enableFuzzy, enablePhoneticCor)
	return sc.materializeOwned()
}

func restPartialToken(rest string, enableFuzzy, enablePhoneticCor bool) (string, bool) {
	if rest == "" || len(rest) > 6 {
		return "", false
	}
	if sylPrefix[rest] && (!sylSet[rest] || sylExtends[rest]) {
		return rest, true
	}
	// 正字法撮口呼前缀（如 jva→jua、xva→xua、jv→ju*）始终支持
	if op := orthographicPrefixOf(rest); op != "" && sylPrefix[op] && (!sylSet[op] || sylExtends[op]) {
		return op, true
	}
	if (!enableFuzzy && !enablePhoneticCor) || len(rest) < 2 {
		return "", false
	}
	for _, fz := range prefixLookupAlts(rest, enableFuzzy, enablePhoneticCor) {
		if len(fz) >= len(rest) && sylPrefix[fz] && (!sylSet[fz] || sylExtends[fz]) {
			return rest, true
		}
	}
	return "", false
}

func computeSylAlts(s string, enableFuzzy, enablePhoneticCor bool) []sylAlt {
	if s == "" {
		return nil
	}
	var out []sylAlt
	push := func(v string, units, fStep, pStep uint8) {
		if v == "" || v == s {
			return
		}
		for i := range out {
			if out[i].syl == v {
				if units < out[i].costUnits {
					out[i].costUnits = units
					out[i].fuzzyStep = fStep
					out[i].phonStep = pStep
				}
				return
			}
		}
		out = append(out, sylAlt{syl: v, costUnits: units, fuzzyStep: fStep, phonStep: pStep})
	}

	// 1. 固定音素纠错规则（由 EnableTypoCorrection 独立门控）
	if enablePhoneticCor {
		if corr := correctionOf(s); corr != "" {
			push(corr, costUnitPhonetic, 0, 1)
			if ortho := orthographicUmlautOf(corr); ortho != "" {
				push(ortho, costUnitPhonetic, 0, 1)
			}
			if enableFuzzy {
				var cInits [2]string
				nc := initialFuzzy(corr, &cInits)
				for i := 0; i < nc; i++ {
					push(cInits[i], costUnitPhonetic+costUnitFuzzy, 1, 1)
				}
			}
		}
	}

	// 2. 键盘习惯单向 lu→lv、nu→nv（EnableTypoCorrection 或 EnableFuzzy 任一开启即生效）
	if enablePhoneticCor || enableFuzzy {
		switch s {
		case "lu":
			push("lv", costUnitHabit, 0, 1)
		case "nu":
			push("nv", costUnitHabit, 0, 1)
		}
	}

	// 3. 方言模糊音（由 EnableFuzzy 独立门控）
	if enableFuzzy {
		base := s
		if ortho := orthographicUmlautOf(s); ortho != "" && !sylSet[s] {
			base = ortho
		}
		var inits [2]string
		nInit := initialFuzzy(base, &inits)
		for i := 0; i < nInit; i++ {
			push(inits[i], costUnitFuzzy, 1, 0)
			if inits[i] == "lu" {
				push("lv", costUnitFuzzy+costUnitHabit, 1, 1)
			} else if inits[i] == "nu" {
				push("nv", costUnitFuzzy+costUnitHabit, 1, 1)
			}
		}
		if s == "nv" {
			push("lv", costUnitFuzzy, 1, 0)
		} else if s == "lv" {
			push("nv", costUnitFuzzy, 1, 0)
		}

		var fins [2]string
		nFin := finalFuzzy(base, &fins)
		for i := 0; i < nFin; i++ {
			push(fins[i], costUnitFuzzy, 1, 0)
		}

		for i := 0; i < nInit; i++ {
			var cf [2]string
			nf := finalFuzzy(inits[i], &cf)
			for j := 0; j < nf; j++ {
				push(cf[j], costUnitFuzzy*2, 2, 0)
			}
		}
	}

	return out
}

func initialFuzzy(s string, dst *[2]string) int {
	switch {
	case strings.HasPrefix(s, "zh"):
		dst[0] = "z" + s[2:]
		return 1
	case strings.HasPrefix(s, "z"):
		dst[0] = "zh" + s[1:]
		return 1
	case strings.HasPrefix(s, "ch"):
		dst[0] = "c" + s[2:]
		return 1
	case strings.HasPrefix(s, "c"):
		dst[0] = "ch" + s[1:]
		return 1
	case strings.HasPrefix(s, "sh"):
		dst[0] = "s" + s[2:]
		return 1
	case strings.HasPrefix(s, "s"):
		dst[0] = "sh" + s[1:]
		return 1
	case strings.HasPrefix(s, "l"):
		dst[0] = "n" + s[1:]
		dst[1] = "r" + s[1:]
		return 2
	case strings.HasPrefix(s, "n"):
		dst[0] = "l" + s[1:]
		return 1
	case strings.HasPrefix(s, "r"):
		dst[0] = "l" + s[1:]
		return 1
	case strings.HasPrefix(s, "h"):
		dst[0] = "f" + s[1:]
		return 1
	case strings.HasPrefix(s, "f"):
		dst[0] = "h" + s[1:]
		return 1
	}
	return 0
}

func finalFuzzy(s string, dst *[2]string) int {
	switch {
	case strings.HasSuffix(s, "ing"):
		dst[0] = s[:len(s)-1]
		return 1
	case strings.HasSuffix(s, "in"):
		dst[0] = s + "g"
		return 1
	case strings.HasSuffix(s, "eng"):
		dst[0] = s[:len(s)-1]
		return 1
	case strings.HasSuffix(s, "en"):
		dst[0] = s + "g"
		return 1
	case strings.HasSuffix(s, "ang"):
		dst[0] = s[:len(s)-1]
		return 1
	case strings.HasSuffix(s, "an"):
		dst[0] = s + "g"
		return 1
	}
	return 0
}

func correctionOf(s string) string {
	switch s {
	case "uen":
		return "wen"
	case "iou":
		return "you"
	case "uei":
		return "wei"
	}
	switch {
	case strings.HasSuffix(s, "gn") && len(s) >= 3:
		return s[:len(s)-2] + "ng"
	case strings.HasSuffix(s, "mg") && len(s) >= 3:
		return s[:len(s)-2] + "ng"
	case strings.HasSuffix(s, "uen") && len(s) >= 4:
		return s[:len(s)-3] + "un"
	case strings.HasSuffix(s, "iou") && len(s) >= 4:
		return s[:len(s)-3] + "iu"
	case strings.HasSuffix(s, "uei") && len(s) >= 4:
		return s[:len(s)-3] + "ui"
	}
	return ""
}

type fuzzyAlt struct {
	syl  string
	cost uint8
}

func computeLegacyFuzzyAlts(s string, maxCost int) []fuzzyAlt {
	if maxCost <= 0 || s == "" {
		return nil
	}
	var out []fuzzyAlt
	push := func(v string, c uint8) {
		if v == "" || v == s {
			return
		}
		for i := range out {
			if out[i].syl == v {
				if c < out[i].cost {
					out[i].cost = c
				}
				return
			}
		}
		out = append(out, fuzzyAlt{syl: v, cost: c})
	}
	var inits [2]string
	nInit := initialFuzzy(s, &inits)
	for i := 0; i < nInit; i++ {
		push(inits[i], 1)
	}
	var fins [2]string
	nFin := finalFuzzy(s, &fins)
	for i := 0; i < nFin; i++ {
		push(fins[i], 1)
	}
	if corr := correctionOf(s); corr != "" {
		push(corr, 1)
	}
	return out
}

func computePrefixLookupAlts(typed string, enableFuzzy, enablePhoneticCor bool) []string {
	if len(typed) < 2 {
		return nil
	}
	var out []string
	add := func(v string) {
		if v == "" || v == typed {
			return
		}
		for _, x := range out {
			if x == v {
				return
			}
		}
		out = append(out, v)
	}
	if op := orthographicPrefixOf(typed); op != "" {
		add(op)
	}
	if ortho := orthographicUmlautOf(typed); ortho != "" {
		add(ortho)
	}
	for _, alt := range getSylAlts(typed, enableFuzzy, enablePhoneticCor) {
		add(alt.syl)
	}
	return out
}

// prefixLookupAlts 返回末音节前缀查询时的替代前缀列表（零分配查预计算表）。
func prefixLookupAlts(typed string, enableFuzzy, enablePhoneticCor bool) []string {
	if len(typed) < 2 {
		return nil
	}
	mode := 0
	if enableFuzzy {
		mode |= 1
	}
	if enablePhoneticCor {
		mode |= 2
	}
	if len(typed) <= maxPreseededAltKeyLen {
		return prefixAltsCacheMap[mode][typed]
	}
	return computePrefixLookupAlts(typed, enableFuzzy, enablePhoneticCor)
}

// FuzzyOf 返回单步模糊/纠错候选（保留公开接口兼容）。
func FuzzyOf(s string) []string {
	if cached, ok := fuzzyOfMap[s]; ok {
		return cached
	}
	alts := computeLegacyFuzzyAlts(s, 1)
	if len(alts) == 0 {
		return nil
	}
	out := make([]string, len(alts))
	for i, a := range alts {
		out[i] = a.syl
	}
	return out
}

package imecore

// dict.go — 多级词典索引（零拷贝 mmap IMCD v2 + IMCD v1 兼容紧凑主表 + 惰性动态覆盖层）。

import (
	"math"
	"sort"
	"strings"
)

// 词条来源常量（与 include/imecore.h 中的 IME_SRC_* 对齐）。
const (
	SourceRaw    = -1
	SourceSys    = 0
	SourcePhrase = 1
	SourceUser   = 2
)

const (
	sysMaxCost = 2048
)

// SysCostToScore 将词典原始代价映射为越大越优的排序分。
func SysCostToScore(rawCost int) float64 {
	if rawCost <= 0 {
		rawCost = 2046
	}
	if rawCost >= sysMaxCost {
		return 1.0
	}
	return float64(sysMaxCost - rawCost)
}

type Entry struct {
	Word     string
	Syls     []string
	Score    float64 // 词频分，越大越优（用于桶内排序与裁剪）
	RawCost  float64 // >0 时为词典原始 unigram 代价，越小越优
	BigramID int     // >0 时为搭配表词 ID
	Src      int     // SourceSys / SourcePhrase / SourceUser / SourceRaw
}

// compactEntry 以 20 字节无指针结构保存 IMCD v1 原生词条。
type compactEntry struct {
	wordOff  uint32 // 在 wordBlob 中的字节偏移
	sylOff   uint32 // 在 sylIDs 中的偏移
	hotOff   int32  // >=0 时指向 hotSylArena 中的预切片起点
	bigramID uint32
	rawCost  uint16
	wordLen  uint8
	sylLen   uint8
}

// v2Entry 以 12 字节（3×uint32，4 字节对齐，零指针）保存预排序的 IMCD v2 词条：
//
//	w0: low 27 bits = wordOff (up to 128 MiB), top 5 bits = sylLen - 1 (1..32)
//	w1: low 24 bits = sylOff (for sylLen==1, stores sylID directly; for sylLen>=2, index in sylIDs), top 8 bits = wordLen (1..255)
//	w2: low 20 bits = bigramID (0..1,048,575), top 12 bits = rawCost (0..4095)
type v2Entry struct {
	w0 uint32
	w1 uint32
	w2 uint32
}

func packV2Entry(wordOff, sylOff, bigramID uint32, rawCost uint16, wordLen, sylLen uint8) v2Entry {
	return v2Entry{
		w0: (wordOff & 0x07FFFFFF) | (uint32(sylLen-1) << 27),
		w1: (sylOff & 0x00FFFFFF) | (uint32(wordLen) << 24),
		w2: (bigramID & 0x000FFFFF) | ((uint32(rawCost) & 0xFFF) << 20),
	}
}

func (e *v2Entry) wordOff() uint32  { return e.w0 & 0x07FFFFFF }
func (e *v2Entry) sylLen() int      { return int(e.w0>>27) + 1 }
func (e *v2Entry) sylOff() uint32   { return e.w1 & 0x00FFFFFF }
func (e *v2Entry) wordLen() uint32  { return e.w1 >> 24 }
func (e *v2Entry) bigramID() uint32 { return e.w2 & 0x000FFFFF }
func (e *v2Entry) rawCost() uint16  { return uint16(e.w2 >> 20) }

// decodeV2SylIDChecked 从紧凑字节编码的 IMCD v2 SecSylIDs 中安全解码单个音节 ID 并校验下标越界。
func decodeV2SylIDChecked(b []byte, pos int, maxSyl int) (uint16, int, bool) {
	if uint(pos) >= uint(len(b)) {
		return 0, pos, false
	}
	c := b[pos]
	var sid uint16
	var next int
	if c < 254 {
		sid = uint16(c)
		next = pos + 1
	} else if c == 254 {
		if pos+1 >= len(b) {
			return 0, pos, false
		}
		sid = 254 + uint16(b[pos+1])
		next = pos + 2
	} else {
		if pos+2 >= len(b) {
			return 0, pos, false
		}
		sid = uint16(b[pos+1]) | (uint16(b[pos+2]) << 8)
		next = pos + 3
	}
	if int(sid) >= maxSyl {
		return 0, next, false
	}
	return sid, next, true
}

// v2HashCSR 表示 IMCD v2 中零指针平坦 32-bit FNV-1a 哈希 CSR 索引（64-bit 精确分桶后再无损合并，查询侧逐项精确校验）。
// 内存布局先排 4 字节对齐的 dir / spans / values ([]uint32)，末尾排 2 字节对齐的 hashLo ([]uint16)，零填充字节。
type v2HashCSR struct {
	dir    []uint32 // len 65537, top 16 bits (h >> 48)
	spans  []uint32 // len K: bit31=1 => inline single entryIdx (bits 30..0); bit31=0 => start (bits 21..0) | (cnt << 22)
	values []uint32 // multi-item entryIdx values (when cnt==0, values[start] holds escape length)
	hashLo []uint16 // len K, bits 47..32 uint16(h >> 32), strictly increasing per bucket
}

func (c *v2HashCSR) lookup(h64 uint64, single *[1]uint32) []uint32 {
	if len(c.dir) < 65537 || len(c.hashLo) == 0 || len(c.spans) < len(c.hashLo) {
		return nil
	}
	h32 := uint32(h64 >> 32)
	bucket := h32 >> 16
	lo := int(c.dir[bucket])
	hi := int(c.dir[bucket+1])
	if lo < 0 || lo > hi || hi > len(c.hashLo) {
		return nil
	}
	target := uint16(h32)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		v := c.hashLo[mid]
		if v < target {
			lo = mid + 1
		} else if v > target {
			hi = mid
		} else {
			sp := c.spans[mid]
			if sp&0x80000000 != 0 {
				single[0] = sp & 0x7FFFFFFF
				return single[:]
			}
			start := uint64(sp & 0x003FFFFF)
			cnt := uint64((sp >> 22) & 0x1FF)
			valLen := uint64(len(c.values))
			if cnt == 0 {
				if start >= valLen {
					return nil
				}
				n := uint64(c.values[start])
				end := start + 1 + n
				if end > valLen {
					return nil
				}
				return c.values[start+1 : end]
			}
			end := start + cnt
			if end > valLen {
				return nil
			}
			return c.values[start:end]
		}
	}
	return nil
}

const (
	maxContExtra       = 2     // 延伸预测最多比已输入音节多 2 个音节
	maxContKeep        = 8     // 每个延伸前缀桶最多保留词频最高的 8 条词
	maxPrefixKeep      = 16    // 每个末音节前缀桶最多保留词频最高的 16 条词
	maxPhrasePrefKeep  = 32    // 每个联想前缀额外保留 rawCost 最低的短语
	maxPhraseShortKeep = 48    // 每个联想前缀优先保留的 1～2 字后继短语
	maxIndexRawCost    = 1600  // 更稀有的补词仍可精确命中，但不进入前缀/联想/简拼热索引
	maxSpanNodes       = 24    // Viterbi 非整串区间每跨度最多展开 24 个高频词
	maxFullNodes       = 64    // 覆盖全串的单跨度（仅有 BOS 一个前驱）放宽到 64 条
	costScale          = 400.0 // bigram 未命中回退代价 400 对应 1.0
)

var sylIntern = func() map[string]string {
	m := make(map[string]string, len(baseSyllables)+len(orthographicUmlautSyllables))
	for _, s := range baseSyllables {
		m[s] = s
	}
	for _, s := range orthographicUmlautSyllables {
		m[s] = s
	}
	return m
}()

func internSyl(s string) string {
	if v, ok := sylIntern[s]; ok {
		return v
	}
	return s
}

func fnv64aStr(s string) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= prime64
	}
	return h
}

func fnv64aSyls(syls []string) uint64 {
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
	return h
}

func fnv64aPrefix(lead []string, tail string) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for i, s := range lead {
		if i > 0 {
			h ^= uint64(' ')
			h *= prime64
		}
		for j := 0; j < len(s); j++ {
			h ^= uint64(s[j])
			h *= prime64
		}
	}
	h ^= 0
	h *= prime64
	for j := 0; j < len(tail); j++ {
		h ^= uint64(tail[j])
		h *= prime64
	}
	return h
}

type compactKeySpan struct {
	hash uint64
	span uint64 // (startIdx << 16) | count
}

type wordHashIdx struct {
	hash uint64
	idx  uint32 // 0-based index into compact
}

// Dict 保存系统词库与开源补充词库的只读索引（Finalize 后并发只读安全）。
type Dict struct {
	// 惰性动态覆盖层（仅在调用 Add / AddSysWord / LoadCustomDictYAML 时分配，常规启动 0 B）
	byKey      map[string][]Entry
	byWordBest map[string]Entry

	// 零拷贝 mmap IMCD v2 静态预索引层（零 Go map、零静态 GC 指针）
	mmapData       []byte
	mmapOwned      bool
	hasV2          bool
	sylSingle      [][1]string
	sylToID        map[string]uint16
	v2SylBytes     []byte
	v2Entries      []v2Entry
	v2BigramVocab  []uint32 // bigramID -> best entryIdx (0xFFFFFFFF if unmapped)
	v2KeyDir       []uint32 // [65537]uint32 bucket directory into v2Entries
	v2WordDir      []uint32 // [65537]uint32 bucket directory into v2WordBestIdx
	v2WordBestIdx  []uint32 // [uniqueWords]uint32 entryIdx sorted by (fnv16, word)
	v2LastPrefix   v2HashCSR
	v2SylPrefix    v2HashCSR
	v2Initials     v2HashCSR
	v2InitialsPref v2HashCSR
	v2TailInitials v2HashCSR
	v2PhrasePrefix v2HashCSR

	// 共享词面/音节表 + IMCD v1 兼容紧凑层
	wordBlob            string
	sylTable            []string
	sylFirstByte        []byte
	sylIDs              []uint16
	hotSylArena         []string
	compact             []compactEntry
	keySpans            []compactKeySpan
	keyDir              *[65537]uint32
	wordSpans           []wordHashIdx
	wordDir             *[65537]uint32
	hotCompactIdx       []uint32            // IMCD v1: rawCost <= maxIndexRawCost 的 compact 下标列表
	compactLastPrefix   map[uint64][]uint32 // IMCD v1: fnv64aPrefix -> top-16 compact indices
	compactSylPrefix    map[uint64][]uint32 // IMCD v1: fnv64aSyls -> top-8 compact indices
	compactInitials     map[uint64][]uint32 // IMCD v1: fnv64a(initials) -> compact indices
	compactInitialsPref map[uint64][]uint32 // IMCD v1: fnv64a(initials[:n]) -> top-16 compact indices
	tailInitials        map[uint64][]uint32 // IMCD v1: fnv64a(initials) -> top-16 cold compact indices

	// 动态层前缀、延伸、短语联想与简拼索引（仅覆盖动态添加词条；IMCD v1 下 phrasePrefix 也承载静态热短语）
	byLastPrefix   map[string][]Entry
	bySylPrefix    map[string][]Entry
	phrasePrefix   map[string][]string
	byInitials     map[string][]Entry
	byInitialsPref map[string][]Entry

	bigram         *Bigram
	hasSys         bool
	dirtySort      bool
	dirtyDelta     bool
	finalized      bool
	maxSyl         int
	nEntry         int
	hasOverlayBase bool
	baseHasSys     bool
	baseMaxSyl     int
	baseNEntry     int
}

// NewDict 创建空词典（零 map 预分配；动态覆盖层仅在首次写入词条时按需分配）。
func NewDict() *Dict {
	return &Dict{}
}

func (d *Dict) ensureDeltaMaps() {
	if !d.hasOverlayBase {
		d.baseHasSys = d.hasSys
		d.baseMaxSyl = d.maxSyl
		d.baseNEntry = d.nEntry
		d.hasOverlayBase = true
	}
	if d.byKey != nil {
		return
	}
	d.byKey = make(map[string][]Entry)
	d.byLastPrefix = make(map[string][]Entry)
	d.bySylPrefix = make(map[string][]Entry)
	d.byWordBest = make(map[string]Entry)
}

// ResetOverlay 清空动态覆盖词条（如 custom.dict.yaml 热重载前），完整保留底层静态只读 mmap IMCD v2 / v1 词典映像。
func (d *Dict) ResetOverlay() {
	if d == nil {
		return
	}
	d.byKey = nil
	d.byWordBest = nil
	d.byLastPrefix = nil
	d.bySylPrefix = nil
	d.byInitials = nil
	d.byInitialsPref = nil
	d.phrasePrefix = nil
	d.dirtySort = false
	d.dirtyDelta = false
	d.finalized = false
	if d.hasOverlayBase {
		d.hasSys = d.baseHasSys
		d.maxSyl = d.baseMaxSyl
		d.nEntry = d.baseNEntry
		d.hasOverlayBase = false
	}
	d.Finalize()
}

// Close 释放词典（及关联 Bigram）持有的只读 mmap 映射，幂等安全。
// 在调用 munmapReadOnly 前先清空所有零拷贝切片视图，确保关闭后任何误查只返回空结果而绝不访问已解映射内存。
func (d *Dict) Close() error {
	if d == nil {
		return nil
	}
	var bgErr error
	if d.bigram != nil {
		if c, ok := any(d.bigram).(interface{ Close() error }); ok {
			bgErr = c.Close()
		}
	}
	return firstDictErr(d.closeStaticOnly(), bgErr)
}

func (d *Dict) closeStaticOnly() error {
	if d == nil {
		return nil
	}
	mapped, owned := d.mmapData, d.mmapOwned
	d.mmapData = nil
	d.mmapOwned = false
	d.hasV2 = false
	d.wordBlob = ""
	d.sylTable = nil
	d.sylSingle = nil
	d.sylFirstByte = nil
	d.sylToID = nil
	d.v2SylBytes = nil
	d.sylIDs = nil
	d.hotSylArena = nil
	d.compact = nil
	d.keySpans = nil
	d.keyDir = nil
	d.wordSpans = nil
	d.wordDir = nil
	d.hotCompactIdx = nil
	d.compactLastPrefix = nil
	d.compactSylPrefix = nil
	d.compactInitials = nil
	d.compactInitialsPref = nil
	d.tailInitials = nil
	d.v2Entries = nil
	d.v2BigramVocab = nil
	d.v2KeyDir = nil
	d.v2WordDir = nil
	d.v2WordBestIdx = nil
	d.v2LastPrefix = v2HashCSR{}
	d.v2SylPrefix = v2HashCSR{}
	d.v2Initials = v2HashCSR{}
	d.v2InitialsPref = v2HashCSR{}
	d.v2TailInitials = v2HashCSR{}
	d.v2PhrasePrefix = v2HashCSR{}
	d.byKey = nil
	d.byWordBest = nil
	d.byLastPrefix = nil
	d.bySylPrefix = nil
	d.phrasePrefix = nil
	d.byInitials = nil
	d.byInitialsPref = nil
	d.hasSys = false
	d.dirtySort = false
	d.dirtyDelta = false
	d.finalized = false
	d.maxSyl = 0
	d.nEntry = 0
	d.hasOverlayBase = false
	d.baseHasSys = false
	d.baseMaxSyl = 0
	d.baseNEntry = 0
	return munmapReadOnly(mapped, owned)
}

func firstDictErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

func (d *Dict) Len() int {
	if d == nil {
		return 0
	}
	return d.nEntry
}

func (d *Dict) MaxSyl() int {
	if d == nil {
		return 0
	}
	return d.maxSyl
}

func (d *Dict) hasBaseDict() bool {
	return d != nil && (d.hasV2 || len(d.compact) > 0)
}

func (d *Dict) hasWords() bool {
	return d != nil && (d.hasV2 || len(d.compact) > 0 || len(d.byWordBest) > 0)
}

func (d *Dict) hasWord(word string) bool {
	_, _, ok := d.LookupWordMeta(word)
	return ok
}

// HasStaticBigramIDs 报告当前词典是否包含零拷贝预索引的 Bigram 词表（IMCD v2 SecBigramVocab）。
func (d *Dict) HasStaticBigramIDs() bool {
	return d != nil && d.hasV2 && len(d.v2BigramVocab) > 0
}

func (d *Dict) SetBigram(b *Bigram) {
	if d == nil {
		return
	}
	d.bigram = b
}

func (d *Dict) Bigram() *Bigram {
	if d == nil {
		return nil
	}
	return d.bigram
}

func bigramHasStaticVocab(bg *Bigram) bool {
	if bg == nil {
		return false
	}
	if hv, ok := any(bg).(interface{ HasStaticVocab() bool }); ok {
		return hv.HasStaticVocab()
	}
	return false
}

func (d *Dict) backfillBigram(bg *Bigram) {
	if d == nil || bg == nil {
		return
	}
	if !bigramHasStaticVocab(bg) {
		if d.hasV2 {
			for bid := 1; bid < len(d.v2BigramVocab); bid++ {
				cIdx := d.v2BigramVocab[bid]
				if cIdx != 0xFFFFFFFF {
					if w, ok := d.v2WordChecked(cIdx); ok {
						if _, exists := bg.WordID(w); !exists {
							bg.SetWordID(w, bid)
						}
					}
				}
			}
		} else {
			for i := range d.compact {
				bid := int(d.compact[i].bigramID)
				if bid > 0 {
					w := d.compactWord(i)
					if _, ok := bg.WordID(w); !ok {
						bg.SetWordID(w, bid)
					}
				}
			}
		}
	}
	for _, list := range d.byKey {
		for _, ent := range list {
			if ent.BigramID > 0 {
				if _, ok := bg.WordID(ent.Word); !ok {
					bg.SetWordID(ent.Word, ent.BigramID)
				}
			}
		}
	}
}

func (d *Dict) compactWord(idx int) string {
	c := &d.compact[idx]
	return d.wordBlob[c.wordOff : c.wordOff+uint32(c.wordLen)]
}

func (d *Dict) v2WordChecked(idx uint32) (string, bool) {
	if uint64(idx) >= uint64(len(d.v2Entries)) {
		return "", false
	}
	e := &d.v2Entries[idx]
	wlen := uint64(e.wordLen())
	off := uint64(e.wordOff())
	if wlen == 0 || off+wlen > uint64(len(d.wordBlob)) {
		return "", false
	}
	return d.wordBlob[off : off+wlen], true
}

func (d *Dict) v2Word(idx uint32) string {
	w, _ := d.v2WordChecked(idx)
	return w
}

func (d *Dict) materializeV2(idx uint32) Entry {
	ent, _ := d.materializeV2Checked(idx, nil)
	return ent
}

func (d *Dict) materializeV2Into(idx uint32, sylArena *[]string) Entry {
	ent, _ := d.materializeV2Checked(idx, sylArena)
	return ent
}

func (d *Dict) materializeV2Checked(idx uint32, sylArena *[]string) (Entry, bool) {
	w, ok := d.v2WordChecked(idx)
	if !ok {
		return Entry{}, false
	}
	e := &d.v2Entries[idx]
	n := e.sylLen()
	maxSylID := len(d.sylTable)
	var syls []string
	if n == 1 {
		sid := e.sylOff()
		if uint64(sid) >= uint64(len(d.sylSingle)) {
			return Entry{}, false
		}
		syls = d.sylSingle[sid][:1:1]
	} else if sylArena != nil {
		off := len(*sylArena)
		pos := int(e.sylOff())
		sb := d.v2SylBytes
		for j := 0; j < n; j++ {
			sid, next, decOK := decodeV2SylIDChecked(sb, pos, maxSylID)
			if !decOK {
				*sylArena = (*sylArena)[:off]
				return Entry{}, false
			}
			pos = next
			*sylArena = append(*sylArena, d.sylTable[sid])
		}
		syls = (*sylArena)[off : off+n : off+n]
	} else {
		syls = make([]string, n)
		pos := int(e.sylOff())
		sb := d.v2SylBytes
		for j := 0; j < n; j++ {
			sid, next, decOK := decodeV2SylIDChecked(sb, pos, maxSylID)
			if !decOK {
				return Entry{}, false
			}
			pos = next
			syls[j] = d.sylTable[sid]
		}
	}
	rc := int(e.rawCost())
	return Entry{
		Word:     w,
		Syls:     syls,
		Score:    SysCostToScore(rc),
		RawCost:  float64(rc),
		BigramID: int(e.bigramID()),
		Src:      SourceSys,
	}, true
}

func (d *Dict) materializeCompact(idx int) Entry {
	c := &d.compact[idx]
	var syls []string
	n := int(c.sylLen)
	if c.hotOff >= 0 {
		off := int(c.hotOff)
		syls = d.hotSylArena[off : off+n : off+n]
	} else if n == 1 && len(d.sylSingle) > 0 {
		syls = d.sylSingle[d.sylIDs[c.sylOff]][:1:1]
	} else {
		syls = make([]string, n)
		base := int(c.sylOff)
		for j := 0; j < n; j++ {
			syls[j] = d.sylTable[d.sylIDs[base+j]]
		}
	}
	rc := int(c.rawCost)
	return Entry{
		Word:     d.wordBlob[c.wordOff : c.wordOff+uint32(c.wordLen)],
		Syls:     syls,
		Score:    SysCostToScore(rc),
		RawCost:  float64(rc),
		BigramID: int(c.bigramID),
		Src:      SourceSys,
	}
}

func (d *Dict) compactMatchesSyls(c *compactEntry, syls []string) bool {
	if int(c.sylLen) != len(syls) {
		return false
	}
	if c.hotOff >= 0 {
		off := int(c.hotOff)
		for j, s := range syls {
			if d.hotSylArena[off+j] != s {
				return false
			}
		}
		return true
	}
	base := int(c.sylOff)
	for j, s := range syls {
		if d.sylTable[d.sylIDs[base+j]] != s {
			return false
		}
	}
	return true
}

func (d *Dict) v2MatchesSyls(e *v2Entry, syls []string) bool {
	n := e.sylLen()
	if n != len(syls) {
		return false
	}
	maxSylID := len(d.sylTable)
	if n == 1 {
		sid := e.sylOff()
		return uint64(sid) < uint64(maxSylID) && d.sylTable[sid] == syls[0]
	}
	pos := int(e.sylOff())
	sb := d.v2SylBytes
	for _, s := range syls {
		sid, next, ok := decodeV2SylIDChecked(sb, pos, maxSylID)
		if !ok || d.sylTable[sid] != s {
			return false
		}
		pos = next
	}
	return true
}

func entryBetter(a, b Entry) bool {
	if a.RawCost > 0 && b.RawCost > 0 && a.RawCost != b.RawCost {
		return a.RawCost < b.RawCost
	}
	if b.RawCost == 0 && a.RawCost > 0 {
		return true
	}
	if a.Score != b.Score {
		return a.Score > b.Score
	}
	return false
}

func (d *Dict) Add(word string, syls []string, score float64, src int) {
	d.addEntry(word, syls, score, 0, 0, src, false)
}

func (d *Dict) AddSysWord(word string, syls []string, rawCost int, bigramID int) {
	if d == nil {
		return
	}
	if rawCost <= 0 {
		rawCost = 2046
	}
	d.ensureDeltaMaps()
	d.hasSys = true
	d.addEntry(word, syls, SysCostToScore(rawCost), float64(rawCost), bigramID, SourceSys, true)
}

func (d *Dict) Finalize() {
	if d == nil {
		return
	}
	if d.dirtySort {
		for _, list := range d.byKey {
			if len(list) > 1 {
				sortEntriesDesc(list)
			}
		}
		d.dirtySort = false
	}
	if d.hasV2 {
		// IMCD v2 静态索引已在 mmap 中预建完成：无动态增量词条时 0 ns / 0 B 直接返回！
		if len(d.byWordBest) == 0 {
			d.dirtyDelta = false
			d.finalized = true
			return
		}
		if d.dirtyDelta || !d.finalized {
			d.rebuildPhrasePrefix()
			d.rebuildInitials()
			d.dirtyDelta = false
			d.finalized = true
		}
		return
	}
	if len(d.compact) == 0 && len(d.byWordBest) == 0 {
		d.dirtyDelta = false
		d.finalized = true
		return
	}
	d.rebuildPhrasePrefix()
	d.rebuildInitials()
	d.dirtyDelta = false
	d.finalized = true
}

func (d *Dict) rebuildPhrasePrefix() {
	if d == nil {
		return
	}
	// IMCD v2 下仅对极小的动态覆盖层 d.byWordBest 建立增量 phrasePrefix；IMCD v1 下同时扫描 hotCompactIdx。
	hotLen := len(d.hotCompactIdx)
	if d.hasV2 {
		hotLen = 0
	}
	if hotLen == 0 && len(d.byWordBest) == 0 {
		d.phrasePrefix = nil
		return
	}
	capHint := hotLen/4 + len(d.byWordBest)
	if capHint < 16 {
		capHint = 16
	}
	bestCost := make(map[string]float64, hotLen+len(d.byWordBest))
	idx := make(map[string][]string, capHint)

	addPhraseWord := func(word string, rawCost float64) {
		if rawCost > float64(maxIndexRawCost) {
			return
		}
		if prev, exists := bestCost[word]; exists {
			if rawCost < prev {
				bestCost[word] = rawCost
			}
			return
		}
		rs := []rune(word)
		if len(rs) < 2 || len(rs) > 8 {
			return
		}
		bestCost[word] = rawCost
		maxPref := 4
		if len(rs)-1 < maxPref {
			maxPref = len(rs) - 1
		}
		for n := 1; n <= maxPref; n++ {
			p := string(rs[:n])
			idx[p] = append(idx[p], word)
		}
	}

	for word, ent := range d.byWordBest {
		addPhraseWord(word, ent.RawCost)
	}
	if !d.hasV2 {
		for _, cIdx := range d.hotCompactIdx {
			c := &d.compact[cIdx]
			w := d.wordBlob[c.wordOff : c.wordOff+uint32(c.wordLen)]
			addPhraseWord(w, float64(c.rawCost))
		}
	}

	for p, words := range idx {
		sort.Slice(words, func(i, j int) bool {
			ci, cj := bestCost[words[i]], bestCost[words[j]]
			if ci != cj {
				return ci < cj
			}
			return words[i] < words[j]
		})
		prefLen := len([]rune(p))
		kept := make([]string, 0, min(len(words), maxPhrasePrefKeep+maxPhraseShortKeep))
		seen := make(map[string]bool, min(len(words), maxPhrasePrefKeep+maxPhraseShortKeep))
		shortN := 0
		for _, word := range words {
			sufLen := len([]rune(word)) - prefLen
			if sufLen < 1 || sufLen > 2 || shortN >= maxPhraseShortKeep {
				continue
			}
			kept = append(kept, word)
			seen[word] = true
			shortN++
		}
		cheapN := 0
		for _, word := range words {
			if cheapN >= maxPhrasePrefKeep {
				break
			}
			if seen[word] {
				continue
			}
			kept = append(kept, word)
			seen[word] = true
			cheapN++
		}
		idx[p] = kept
	}
	d.phrasePrefix = idx
}

func sortEntriesDesc(list []Entry) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].Score != list[j].Score {
			return list[i].Score > list[j].Score
		}
		return list[i].Word < list[j].Word
	})
}

func (d *Dict) addEntry(word string, syls []string, score, rawCost float64, bigramID, src int, bulk bool) {
	if d == nil || word == "" || len(syls) == 0 {
		return
	}
	norm := make([]string, len(syls))
	for i, s := range syls {
		ns := NormalizeSyllable(s)
		if ns == "" {
			return
		}
		if ortho := orthographicUmlautOf(ns); ortho != "" && !sylSet[ns] {
			ns = ortho
		}
		norm[i] = internSyl(ns)
	}
	e := Entry{
		Word:     word,
		Syls:     norm,
		Score:    score,
		RawCost:  rawCost,
		BigramID: bigramID,
		Src:      src,
	}
	if e.BigramID == 0 && d.bigram != nil {
		if bid, ok := d.bigram.WordID(word); ok && bid > 0 {
			e.BigramID = bid
		}
	}
	if e.BigramID == 0 {
		if bid, ok := d.LookupWordBigramID(word); ok && bid > 0 {
			e.BigramID = bid
		}
	}
	key := strings.Join(norm, " ")

	if len(d.byKey) > 0 {
		existing := d.byKey[key]
		for i := range existing {
			if existing[i].Word == word {
				better := entryBetter(e, existing[i])
				if better {
					if e.BigramID == 0 {
						e.BigramID = existing[i].BigramID
					}
					existing[i] = e
					if bulk {
						d.dirtySort = true
					} else {
						sortEntriesDesc(existing)
					}
					if prev, ok := d.byWordBest[word]; !ok || entryBetter(e, prev) {
						d.byWordBest[word] = e
					}
					d.addIndexes(e)
					d.dirtyDelta = true
				} else if existing[i].BigramID == 0 && e.BigramID > 0 {
					existing[i].BigramID = e.BigramID
					if prev, ok := d.byWordBest[word]; ok && prev.Word == word && prev.BigramID == 0 {
						prev.BigramID = e.BigramID
						d.byWordBest[word] = prev
					}
					d.addIndexes(existing[i])
					d.dirtyDelta = true
				}
				return
			}
		}
	}

	// 检查是否是对静态 IMCD v2 / v1 层已有 (word, syls) 词条的覆盖或 BigramID 回填。
	// 注意：IMCD v2 为 PROT_READ 只读 mmap 内存，绝不可原地改写 v2Entries，所有覆盖/回填均进入动态增量层！
	inCompact := false
	if d.hasV2 {
		if s, end, ok := d.findV2KeySpan(norm); ok {
			for i := s; i < end; i++ {
				if d.v2Word(uint32(i)) == word {
					inCompact = true
					cBid := int(d.v2Entries[i].bigramID())
					ce := d.materializeV2(uint32(i))
					if e.BigramID == 0 && cBid > 0 {
						e.BigramID = cBid
					}
					if !entryBetter(e, ce) {
						if cBid == 0 && e.BigramID > 0 {
							ce.BigramID = e.BigramID
							e = ce
							break // 写入动态增量层覆盖无 BigramID 的静态项，不触碰 PROT_READ 页面
						}
						return
					}
					break
				}
			}
		}
	} else if len(d.compact) > 0 {
		if span, ok := d.findCompactKeySpan(fnv64aSyls(norm)); ok {
			start := int(span >> 16)
			cnt := int(span & 0xFFFF)
			for i := start; i < start+cnt; i++ {
				c := &d.compact[i]
				if d.compactWord(i) == word && d.compactMatchesSyls(c, norm) {
					inCompact = true
					if e.BigramID == 0 && c.bigramID > 0 {
						e.BigramID = int(c.bigramID)
					} else if c.bigramID == 0 && e.BigramID > 0 {
						c.bigramID = uint32(e.BigramID)
					}
					ce := d.materializeCompact(i)
					if !entryBetter(e, ce) {
						if e.BigramID > 0 {
							ce.BigramID = e.BigramID
							d.ensureDeltaMaps()
							d.addIndexes(ce)
							d.dirtyDelta = true
						}
						return
					}
					break
				}
			}
		}
	}

	d.ensureDeltaMaps()
	existing := d.byKey[key]
	existing = append(existing, e)
	if bulk {
		d.dirtySort = true
	} else if len(existing) > 1 {
		for i := len(existing) - 1; i > 0 && existing[i].Score > existing[i-1].Score; i-- {
			existing[i], existing[i-1] = existing[i-1], existing[i]
		}
	}
	d.byKey[key] = existing
	if prev, ok := d.LookupWord(word); !ok || entryBetter(e, prev) || (prev.Word == word && prev.BigramID == 0 && e.BigramID > 0) {
		d.byWordBest[word] = e
	}
	d.addIndexes(e)
	d.dirtyDelta = true
	if len(norm) > d.maxSyl {
		d.maxSyl = len(norm)
	}
	if !inCompact {
		d.nEntry++
	}
}

func (d *Dict) addIndexes(e Entry) {
	if e.RawCost > float64(maxIndexRawCost) {
		return
	}
	d.ensureDeltaMaps()
	var stack [128]byte
	n := len(e.Syls)
	lead := e.Syls[:n-1]
	last := e.Syls[n-1]
	for p := 1; p <= len(last); p++ {
		kb := joinPrefixKey(stack[:], lead, last[:p])
		cur := d.byLastPrefix[string(kb)]
		if len(cur) == maxPrefixKeep && e.Score <= cur[maxPrefixKeep-1].Score {
			continue
		}
		pk := string(kb)
		d.byLastPrefix[pk] = insertTopEntries(cur, e, maxPrefixKeep)
	}
	startK := n - maxContExtra
	if startK < 1 {
		startK = 1
	}
	for k := startK; k < n; k++ {
		kb := joinSylsKey(stack[:], e.Syls[:k])
		cur := d.bySylPrefix[string(kb)]
		if len(cur) == maxContKeep && e.Score <= cur[maxContKeep-1].Score {
			continue
		}
		pk := string(kb)
		d.bySylPrefix[pk] = insertTopEntries(cur, e, maxContKeep)
	}
}

func insertTopEntries(list []Entry, e Entry, capLimit int) []Entry {
	for i := range list {
		if list[i].Word == e.Word && sameSyls(list[i].Syls, e.Syls) {
			if e.Score <= list[i].Score {
				if list[i].BigramID == 0 && e.BigramID > 0 {
					list[i].BigramID = e.BigramID
				}
				return list
			}
			list[i] = e
			for i > 0 && list[i].Score > list[i-1].Score {
				list[i], list[i-1] = list[i-1], list[i]
				i--
			}
			return list
		}
	}
	if len(list) == capLimit && e.Score <= list[len(list)-1].Score {
		return list
	}
	list = append(list, e)
	for i := len(list) - 1; i > 0 && list[i].Score > list[i-1].Score; i-- {
		list[i], list[i-1] = list[i-1], list[i]
	}
	if len(list) > capLimit {
		list = list[:capLimit]
	}
	return list
}

func sameSyls(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func joinSylsKey(buf []byte, syls []string) []byte {
	need := 0
	for i, s := range syls {
		if i > 0 {
			need++
		}
		need += len(s)
	}
	if need > len(buf) {
		buf = make([]byte, need)
	}
	n := 0
	for i, s := range syls {
		if i > 0 {
			buf[n] = ' '
			n++
		}
		n += copy(buf[n:], s)
	}
	return buf[:n]
}

func joinPrefixKey(buf []byte, lead []string, tail string) []byte {
	need := 1 + len(tail)
	for i, s := range lead {
		if i > 0 {
			need++
		}
		need += len(s)
	}
	if need > len(buf) {
		buf = make([]byte, need)
	}
	n := 0
	for i, s := range lead {
		if i > 0 {
			buf[n] = ' '
			n++
		}
		n += copy(buf[n:], s)
	}
	buf[n] = '\x00'
	n++
	n += copy(buf[n:], tail)
	return buf[:n]
}

// PhraseSuffixes 返回以 prefix 开头的词典短语后缀，供上屏联想优先使用。
func (d *Dict) PhraseSuffixes(prefix string, limit int) []Entry {
	if d == nil || prefix == "" || !d.hasWords() {
		return nil
	}
	if limit <= 0 {
		limit = 20
	}
	var out []Entry

	if d.hasV2 {
		var single [1]uint32
		v2IDs := d.v2PhrasePrefix.lookup(fnv64aStr(prefix), &single)
		var dynWords []string
		if len(d.phrasePrefix) > 0 {
			dynWords = d.phrasePrefix[prefix]
		}
		if d.dirtyDelta && len(d.byWordBest) > 0 {
			for word := range d.byWordBest {
				if word != prefix && strings.HasPrefix(word, prefix) {
					dynWords = append(dynWords, word)
				}
			}
		}
		if len(v2IDs) == 0 && len(dynWords) == 0 {
			return nil
		}
		var seen map[string]bool
		if len(dynWords) > 0 {
			seen = make(map[string]bool, len(dynWords)+len(v2IDs))
			for _, word := range dynWords {
				if word == prefix || !strings.HasPrefix(word, prefix) || seen[word] {
					continue
				}
				ent, ok := d.LookupWord(word)
				if !ok {
					continue
				}
				seen[word] = true
				suf := word[len(prefix):]
				if suf == "" {
					continue
				}
				item := Entry{Word: suf, Score: ent.Score, RawCost: ent.RawCost, Src: ent.Src}
				if sufEnt, ok := d.LookupWord(suf); ok {
					item.Syls = sufEnt.Syls
				}
				out = append(out, item)
			}
		} else {
			out = make([]Entry, 0, len(v2IDs))
		}
		hasDynOverlay := len(d.byWordBest) > 0
		for _, cIdx := range v2IDs {
			word, wOK := d.v2WordChecked(cIdx)
			if !wOK || word == prefix || !strings.HasPrefix(word, prefix) {
				continue
			}
			if seen != nil && seen[word] {
				continue
			}
			if seen != nil {
				seen[word] = true
			}
			suf := word[len(prefix):]
			if suf == "" {
				continue
			}
			var item Entry
			if hasDynOverlay {
				ent, ok := d.LookupWord(word)
				if !ok {
					continue
				}
				item = Entry{Word: suf, Score: ent.Score, RawCost: ent.RawCost, Src: ent.Src}
			} else {
				rc := int(d.v2Entries[cIdx].rawCost())
				item = Entry{Word: suf, Score: SysCostToScore(rc), RawCost: float64(rc), Src: SourceSys}
			}
			if sufEnt, ok := d.LookupWord(suf); ok {
				item.Syls = sufEnt.Syls
			}
			out = append(out, item)
		}
	} else {
		var words []string
		if len(d.phrasePrefix) > 0 {
			words = d.phrasePrefix[prefix]
		}
		if len(words) == 0 && (!d.finalized || d.dirtyDelta) {
			seenW := make(map[string]bool)
			for word := range d.byWordBest {
				if word != prefix && strings.HasPrefix(word, prefix) {
					seenW[word] = true
					words = append(words, word)
				}
			}
			if !d.finalized {
				for i := range d.compact {
					w := d.compactWord(i)
					if w != prefix && strings.HasPrefix(w, prefix) && !seenW[w] {
						seenW[w] = true
						words = append(words, w)
					}
				}
			}
		}
		for _, word := range words {
			ent, ok := d.LookupWord(word)
			if !ok || word == prefix || !strings.HasPrefix(word, prefix) {
				continue
			}
			suf := strings.TrimPrefix(word, prefix)
			if suf == "" {
				continue
			}
			item := Entry{Word: suf, Score: ent.Score, RawCost: ent.RawCost, Src: ent.Src}
			if sufEnt, ok := d.LookupWord(suf); ok {
				item.Syls = sufEnt.Syls
			}
			out = append(out, item)
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].RawCost > 0 && out[j].RawCost > 0 && out[i].RawCost != out[j].RawCost {
			return out[i].RawCost < out[j].RawCost
		}
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Word < out[j].Word
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (d *Dict) cmpV2EntrySylIDs(idx int, qIDs []uint16) int {
	e := &d.v2Entries[idx]
	eLen := e.sylLen()
	if eLen != len(qIDs) {
		if eLen < len(qIDs) {
			return -1
		}
		return 1
	}
	if eLen == 1 {
		sid := uint16(e.sylOff())
		if sid < qIDs[0] {
			return -1
		}
		if sid > qIDs[0] {
			return 1
		}
		return 0
	}
	pos := int(e.sylOff())
	sb := d.v2SylBytes
	maxSylID := len(d.sylTable)
	for _, qid := range qIDs {
		sid, next, ok := decodeV2SylIDChecked(sb, pos, maxSylID)
		if !ok {
			return -1
		}
		pos = next
		if sid < qid {
			return -1
		}
		if sid > qid {
			return 1
		}
	}
	return 0
}

func (d *Dict) resolveV2QuerySyls(syls []string, dst *[32]uint16) (uint16, []uint16, bool) {
	if len(syls) == 0 || len(syls) > len(dst) || len(d.sylToID) == 0 {
		return 0, nil, false
	}
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for i, s := range syls {
		sid, ok := d.sylToID[s]
		if !ok {
			return 0, nil, false
		}
		dst[i] = sid
		if i > 0 {
			h ^= uint64(' ')
			h *= prime64
		}
		for j := 0; j < len(s); j++ {
			h ^= uint64(s[j])
			h *= prime64
		}
	}
	return uint16(h >> 48), dst[:len(syls)], true
}

func (d *Dict) resolveV2LeadTailSyls(lead []string, tail string, dst *[32]uint16) (uint16, []uint16, bool) {
	n := len(lead) + 1
	if n > len(dst) || len(d.sylToID) == 0 {
		return 0, nil, false
	}
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for i, s := range lead {
		sid, ok := d.sylToID[s]
		if !ok {
			return 0, nil, false
		}
		dst[i] = sid
		if i > 0 {
			h ^= uint64(' ')
			h *= prime64
		}
		for j := 0; j < len(s); j++ {
			h ^= uint64(s[j])
			h *= prime64
		}
	}
	tailID, ok := d.sylToID[tail]
	if !ok {
		return 0, nil, false
	}
	dst[len(lead)] = tailID
	if len(lead) > 0 {
		h ^= uint64(' ')
		h *= prime64
	}
	for j := 0; j < len(tail); j++ {
		h ^= uint64(tail[j])
		h *= prime64
	}
	return uint16(h >> 48), dst[:n], true
}

func (d *Dict) findV2KeySpanByIDs(bucket uint16, qIDs []uint16) (int, int, bool) {
	if len(d.v2KeyDir) < 65537 || len(d.v2Entries) == 0 {
		return 0, 0, false
	}
	lo := int(d.v2KeyDir[bucket])
	hi := int(d.v2KeyDir[bucket+1])
	if lo < 0 || lo > hi || hi > len(d.v2Entries) {
		return 0, 0, false
	}
	limit := hi
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if d.cmpV2EntrySylIDs(mid, qIDs) < 0 {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	start := lo
	for lo < limit && d.cmpV2EntrySylIDs(lo, qIDs) == 0 {
		lo++
	}
	if start >= lo {
		return 0, 0, false
	}
	return start, lo, true
}

func (d *Dict) findV2KeySpan(syls []string) (int, int, bool) {
	var qBuf [32]uint16
	bucket, qIDs, ok := d.resolveV2QuerySyls(syls, &qBuf)
	if !ok {
		return 0, 0, false
	}
	return d.findV2KeySpanByIDs(bucket, qIDs)
}

func (d *Dict) findCompactKeySpan(h uint64) (uint64, bool) {
	if d.keyDir == nil || len(d.keySpans) == 0 {
		return 0, false
	}
	bucket := h >> 48
	lo := int(d.keyDir[bucket])
	hi := int(d.keyDir[bucket+1])
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		mh := d.keySpans[mid].hash
		if mh < h {
			lo = mid + 1
		} else if mh > h {
			hi = mid
		} else {
			return d.keySpans[mid].span, true
		}
	}
	return 0, false
}

func (d *Dict) lookupV2WordIdx(word string) (uint32, bool) {
	if len(d.v2WordDir) < 65537 || len(d.v2WordBestIdx) == 0 || word == "" {
		return 0, false
	}
	bucket := fnv64aStr(word) >> 48
	lo := int(d.v2WordDir[bucket])
	hi := int(d.v2WordDir[bucket+1])
	if lo < 0 || lo > hi || hi > len(d.v2WordBestIdx) {
		return 0, false
	}
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		cIdx := d.v2WordBestIdx[mid]
		mw, ok := d.v2WordChecked(cIdx)
		if !ok {
			return 0, false
		}
		if mw < word {
			lo = mid + 1
		} else if mw > word {
			hi = mid
		} else {
			return cIdx, true
		}
	}
	return 0, false
}

func (d *Dict) lookupV1WordIdx(word string) (int, bool) {
	if d.wordDir == nil || len(d.wordSpans) == 0 || word == "" {
		return 0, false
	}
	h := fnv64aStr(word)
	bucket := h >> 48
	lo := int(d.wordDir[bucket])
	hi := int(d.wordDir[bucket+1])
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if d.wordSpans[mid].hash < h {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	for i := lo; i < len(d.wordSpans) && d.wordSpans[i].hash == h; i++ {
		cIdx := int(d.wordSpans[i].idx)
		if d.compactWord(cIdx) == word {
			return cIdx, true
		}
	}
	return 0, false
}

func (d *Dict) lookupCompactWord(word string) (Entry, bool) {
	if d.hasV2 {
		if cIdx, ok := d.lookupV2WordIdx(word); ok {
			return d.materializeV2Checked(cIdx, nil)
		}
		return Entry{}, false
	}
	if cIdx, ok := d.lookupV1WordIdx(word); ok {
		return d.materializeCompact(cIdx), true
	}
	return Entry{}, false
}

// LookupWordBigramID 零分配查询词面的 Bigram 词 ID。
func (d *Dict) LookupWordBigramID(word string) (int, bool) {
	if d == nil || word == "" {
		return 0, false
	}
	if len(d.byWordBest) > 0 {
		if e, ok := d.byWordBest[word]; ok && e.BigramID > 0 {
			return e.BigramID, true
		}
	}
	if d.hasV2 {
		if cIdx, ok := d.lookupV2WordIdx(word); ok {
			if bid := d.v2Entries[cIdx].bigramID(); bid > 0 {
				return int(bid), true
			}
		}
		return 0, false
	}
	if cIdx, ok := d.lookupV1WordIdx(word); ok {
		if bid := d.compact[cIdx].bigramID; bid > 0 {
			return int(bid), true
		}
	}
	return 0, false
}

// LookupWordByBigramID 通过预建的 SecBigramVocab 零分配 O(1) 反查词面。
func (d *Dict) LookupWordByBigramID(id int) (string, bool) {
	if d == nil || id <= 0 {
		return "", false
	}
	if d.hasV2 && id < len(d.v2BigramVocab) {
		cIdx := d.v2BigramVocab[id]
		if cIdx != 0xFFFFFFFF {
			if w, ok := d.v2WordChecked(cIdx); ok {
				return w, true
			}
		}
	}
	if len(d.byWordBest) > 0 {
		for w, ent := range d.byWordBest {
			if ent.BigramID == id {
				return w, true
			}
		}
	}
	if !d.hasV2 && len(d.compact) > 0 {
		for i := range d.compact {
			if int(d.compact[i].bigramID) == id {
				return d.compactWord(i), true
			}
		}
	}
	return "", false
}

// LookupWordMeta 零分配查询词面最优词条的原始代价与来源（避免在联想打分阶段分配 []string 音节切片）。
func (d *Dict) LookupWordMeta(word string) (rawCost uint16, src int, ok bool) {
	if d == nil || word == "" {
		return 0, 0, false
	}
	var (
		eDyn  Entry
		okDyn bool
	)
	if len(d.byWordBest) > 0 {
		eDyn, okDyn = d.byWordBest[word]
	}
	var (
		compRC uint16
		okComp bool
	)
	if d.hasV2 {
		if cIdx, found := d.lookupV2WordIdx(word); found {
			compRC = d.v2Entries[cIdx].rawCost()
			okComp = true
		}
	} else if cIdx, found := d.lookupV1WordIdx(word); found {
		compRC = d.compact[cIdx].rawCost
		okComp = true
	}
	if okDyn && okComp {
		if eDyn.RawCost > 0 {
			if float64(compRC) < eDyn.RawCost {
				return compRC, SourceSys, true
			}
			return clampRawCostU16(eDyn.RawCost), eDyn.Src, true
		}
		// entryBetter: static entry has RawCost > 0 while eDyn.RawCost == 0 -> static wins
		return compRC, SourceSys, true
	}
	if okComp {
		return compRC, SourceSys, true
	}
	if okDyn {
		return clampRawCostU16(eDyn.RawCost), eDyn.Src, true
	}
	return 0, 0, false
}

func clampRawCostU16(rc float64) uint16 {
	if rc <= 0 {
		return 0
	}
	if rc >= 65535 {
		return 65535
	}
	return uint16(math.Round(rc))
}

// LookupWord 返回该词面当前最高分词条，供联想反查拼音。
func (d *Dict) LookupWord(word string) (Entry, bool) {
	if d == nil || word == "" {
		return Entry{}, false
	}
	var (
		eDyn  Entry
		okDyn bool
	)
	if len(d.byWordBest) > 0 {
		eDyn, okDyn = d.byWordBest[word]
	}
	eComp, okComp := d.lookupCompactWord(word)
	if okDyn && okComp {
		if entryBetter(eComp, eDyn) {
			return eComp, true
		}
		return eDyn, true
	}
	if okDyn {
		return eDyn, true
	}
	if okComp {
		return eComp, true
	}
	return Entry{}, false
}

func (d *Dict) sharedV2SylSliceInto(e *v2Entry, n int, sylArena *[]string) ([]string, bool) {
	maxSylID := len(d.sylTable)
	if n == 1 {
		sid := e.sylOff()
		if uint64(sid) >= uint64(len(d.sylSingle)) {
			return nil, false
		}
		return d.sylSingle[sid][:1:1], true
	}
	if sylArena != nil {
		off := len(*sylArena)
		pos := int(e.sylOff())
		sb := d.v2SylBytes
		for j := 0; j < n; j++ {
			sid, next, ok := decodeV2SylIDChecked(sb, pos, maxSylID)
			if !ok {
				*sylArena = (*sylArena)[:off]
				return nil, false
			}
			pos = next
			*sylArena = append(*sylArena, d.sylTable[sid])
		}
		return (*sylArena)[off : off+n : off+n], true
	}
	s := make([]string, n)
	pos := int(e.sylOff())
	sb := d.v2SylBytes
	for j := 0; j < n; j++ {
		sid, next, ok := decodeV2SylIDChecked(sb, pos, maxSylID)
		if !ok {
			return nil, false
		}
		pos = next
		s[j] = d.sylTable[sid]
	}
	return s[:n:n], true
}

func (d *Dict) appendExactLimit(dst []Entry, syls []string, limit int) []Entry {
	return d.appendExactLimitInto(dst, syls, limit, nil)
}

func (d *Dict) appendExactLimitInto(dst []Entry, syls []string, limit int, sylArena *[]string) []Entry {
	if d == nil || len(syls) == 0 {
		return dst
	}
	base := len(dst)
	var stack [128]byte
	var dyn []Entry
	if len(d.byKey) > 0 {
		dyn = d.byKey[string(joinSylsKey(stack[:], syls))]
	}

	if d.hasV2 {
		start, end, ok := d.findV2KeySpan(syls)
		if !ok {
			if limit > 0 && len(dyn) > limit {
				dyn = dyn[:limit]
			}
			if dst == nil {
				return dyn
			}
			return append(dst, dyn...)
		}
		cnt := end - start
		capHint := cnt
		if limit > 0 && capHint > limit {
			capHint = limit
		}
		var sharedSyls []string
		if len(dyn) == 0 {
			if dst == nil {
				dst = make([]Entry, 0, capHint)
			}
			for i := start; i < end; i++ {
				w, wOK := d.v2WordChecked(uint32(i))
				if !wOK {
					continue
				}
				ent := &d.v2Entries[i]
				if sharedSyls == nil {
					var sOK bool
					sharedSyls, sOK = d.sharedV2SylSliceInto(ent, len(syls), sylArena)
					if !sOK {
						continue
					}
				}
				rc := int(ent.rawCost())
				dst = append(dst, Entry{
					Word:     w,
					Syls:     sharedSyls,
					Score:    SysCostToScore(rc),
					RawCost:  float64(rc),
					BigramID: int(ent.bigramID()),
					Src:      SourceSys,
				})
				if limit > 0 && len(dst)-base >= limit {
					break
				}
			}
			return dst
		}
		if dst == nil {
			dst = make([]Entry, 0, len(dyn)+capHint)
		}
		seen := make(map[string]bool, len(dyn)+capHint)
		for _, e := range dyn {
			dst = append(dst, e)
			seen[e.Word] = true
		}
		for i := start; i < end; i++ {
			w, wOK := d.v2WordChecked(uint32(i))
			if !wOK || seen[w] {
				continue
			}
			ent := &d.v2Entries[i]
			if sharedSyls == nil {
				var sOK bool
				sharedSyls, sOK = d.sharedV2SylSliceInto(ent, len(syls), sylArena)
				if !sOK {
					continue
				}
			}
			seen[w] = true
			rc := int(ent.rawCost())
			dst = append(dst, Entry{
				Word:     w,
				Syls:     sharedSyls,
				Score:    SysCostToScore(rc),
				RawCost:  float64(rc),
				BigramID: int(ent.bigramID()),
				Src:      SourceSys,
			})
			if limit > 0 && len(dst)-base >= limit+len(dyn) {
				break
			}
		}
		sortEntriesDesc(dst[base:])
		if limit > 0 && len(dst)-base > limit {
			dst = dst[:base+limit]
		}
		return dst
	}

	if len(d.compact) == 0 {
		if limit > 0 && len(dyn) > limit {
			dyn = dyn[:limit]
		}
		if dst == nil {
			return dyn
		}
		return append(dst, dyn...)
	}
	span, ok := d.findCompactKeySpan(fnv64aSyls(syls))
	if !ok {
		if limit > 0 && len(dyn) > limit {
			dyn = dyn[:limit]
		}
		if dst == nil {
			return dyn
		}
		return append(dst, dyn...)
	}
	start := int(span >> 16)
	cnt := int(span & 0xFFFF)
	capHint := cnt
	if limit > 0 && capHint > limit {
		capHint = limit
	}
	if len(dyn) == 0 {
		if dst == nil {
			dst = make([]Entry, 0, capHint)
		}
		for i := start; i < start+cnt; i++ {
			if d.compactMatchesSyls(&d.compact[i], syls) {
				dst = append(dst, d.materializeCompact(i))
				if limit > 0 && len(dst)-base >= limit {
					break
				}
			}
		}
		return dst
	}

	if dst == nil {
		dst = make([]Entry, 0, len(dyn)+capHint)
	}
	seen := make(map[string]bool, len(dyn)+capHint)
	for _, e := range dyn {
		dst = append(dst, e)
		seen[e.Word] = true
	}
	for i := start; i < start+cnt; i++ {
		if !d.compactMatchesSyls(&d.compact[i], syls) {
			continue
		}
		w := d.compactWord(i)
		if seen[w] {
			continue
		}
		seen[w] = true
		dst = append(dst, d.materializeCompact(i))
		if limit > 0 && len(dst)-base >= limit+len(dyn) {
			break
		}
	}
	sortEntriesDesc(dst[base:])
	if limit > 0 && len(dst)-base > limit {
		dst = dst[:base+limit]
	}
	return dst
}

func (d *Dict) lookupExactLimit(syls []string, limit int) []Entry {
	out := d.appendExactLimitInto(nil, syls, limit, nil)
	if len(out) == 0 {
		return nil
	}
	return out
}

// LookupExact 返回音节完全匹配的词条（按词频降序）。
func (d *Dict) LookupExact(syls []string) []Entry {
	return d.lookupExactLimit(syls, 0)
}

func (d *Dict) lookup(syls []string, partial, enableFuzzy bool) []Entry {
	return d.lookupOptsLimit(syls, partial, enableFuzzy, enableFuzzy, 0)
}

func (d *Dict) v2EntryMatchesLastPrefix(e *v2Entry, lead []string, tail string) bool {
	nLead := len(lead)
	if e.sylLen() != nLead+1 {
		return false
	}
	maxSylID := len(d.sylTable)
	if nLead == 0 {
		sid := e.sylOff()
		return uint64(sid) < uint64(maxSylID) && strings.HasPrefix(d.sylTable[sid], tail)
	}
	pos := int(e.sylOff())
	sb := d.v2SylBytes
	for j := 0; j < nLead; j++ {
		sid, next, ok := decodeV2SylIDChecked(sb, pos, maxSylID)
		if !ok || d.sylTable[sid] != lead[j] {
			return false
		}
		pos = next
	}
	lastID, _, ok := decodeV2SylIDChecked(sb, pos, maxSylID)
	return ok && strings.HasPrefix(d.sylTable[lastID], tail)
}

func (d *Dict) appendLastPrefixBucketInto(dst []Entry, lead []string, tail string, sylArena *[]string) []Entry {
	base := len(dst)
	var stack [128]byte
	var dyn []Entry
	if len(d.byLastPrefix) > 0 {
		dyn = d.byLastPrefix[string(joinPrefixKey(stack[:], lead, tail))]
	}

	if d.hasV2 {
		// IMCD v2: SecByLastPrefix 仅存储真前缀 (1 <= p < len(last))；
		// 当 tail 本身也是完整音节 (sylSet[tail]) 时，与 SecByKey 精确热词跨度二路归并还原完整 Top-16。
		var single [1]uint32
		propIDs := d.v2LastPrefix.lookup(fnv64aPrefix(lead, tail), &single)

		var exactIDs [maxPrefixKeep]uint32
		nExact := 0
		if sylSet[tail] {
			var qBuf [32]uint16
			if bucket, qIDs, ok := d.resolveV2LeadTailSyls(lead, tail, &qBuf); ok {
				if s, end, found := d.findV2KeySpanByIDs(bucket, qIDs); found {
					for i := s; i < end && nExact < maxPrefixKeep; i++ {
						if d.v2Entries[i].rawCost() > maxIndexRawCost {
							break // SecEntries 内已按 rawCost 升序排列
						}
						exactIDs[nExact] = uint32(i)
						nExact++
					}
				}
			}
		}
		if len(propIDs) == 0 && nExact == 0 {
			if dst == nil {
				return dyn
			}
			return append(dst, dyn...)
		}

		// 过滤出真前缀命中项（均已按 rawCost 升序）
		var propValid [maxPrefixKeep]uint32
		nProp := 0
		for _, cIdx := range propIDs {
			if uint64(cIdx) >= uint64(len(d.v2Entries)) {
				continue
			}
			if _, wOK := d.v2WordChecked(cIdx); !wOK {
				continue
			}
			if d.v2EntryMatchesLastPrefix(&d.v2Entries[cIdx], lead, tail) {
				propValid[nProp] = cIdx
				nProp++
				if nProp >= maxPrefixKeep {
					break
				}
			}
		}
		if nProp == 0 && nExact == 0 {
			if dst == nil {
				return dyn
			}
			return append(dst, dyn...)
		}

		// 栈上二路归并 propValid[:nProp] 与 exactIDs[:nExact]，最多保留 maxPrefixKeep 条
		var merged [maxPrefixKeep]uint32
		nMerged := 0
		pi, ei := 0, 0
		for nMerged < maxPrefixKeep && (pi < nProp || ei < nExact) {
			takeProp := false
			if ei >= nExact {
				takeProp = true
			} else if pi < nProp {
				ep, ee := &d.v2Entries[propValid[pi]], &d.v2Entries[exactIDs[ei]]
				rp, re := ep.rawCost(), ee.rawCost()
				if rp != re {
					takeProp = rp < re
				} else {
					bp, be := ep.bigramID(), ee.bigramID()
					if bp != be && bp > 0 && be > 0 {
						takeProp = bp < be
					} else {
						takeProp = d.v2Word(propValid[pi]) < d.v2Word(exactIDs[ei])
					}
				}
			}
			if takeProp {
				merged[nMerged] = propValid[pi]
				pi++
			} else {
				merged[nMerged] = exactIDs[ei]
				ei++
			}
			nMerged++
		}

		if dst == nil {
			dst = make([]Entry, 0, len(dyn)+nMerged)
		}
		dst = append(dst, dyn...)
		for k := 0; k < nMerged; k++ {
			cIdx := merged[k]
			if len(dyn) > 0 {
				w, wOK := d.v2WordChecked(cIdx)
				if !wOK {
					continue
				}
				dup := false
				for i := range dyn {
					if dyn[i].Word == w {
						dup = true
						break
					}
				}
				if dup {
					continue
				}
			}
			if ent, ok := d.materializeV2Checked(cIdx, sylArena); ok {
				dst = append(dst, ent)
			}
		}
		if len(dyn) > 0 && len(dst)-base > 1 {
			sortEntriesDesc(dst[base:])
			if len(dst)-base > maxPrefixKeep {
				dst = dst[:base+maxPrefixKeep]
			}
		}
		return dst
	}

	if len(d.compactLastPrefix) == 0 {
		if dst == nil {
			return dyn
		}
		return append(dst, dyn...)
	}
	ids := d.compactLastPrefix[fnv64aPrefix(lead, tail)]
	if len(ids) == 0 {
		if dst == nil {
			return dyn
		}
		return append(dst, dyn...)
	}
	nLead := len(lead)
	if dst == nil {
		dst = make([]Entry, 0, len(dyn)+len(ids))
	}
	dst = append(dst, dyn...)
	for _, cIdx := range ids {
		c := &d.compact[cIdx]
		if int(c.sylLen) != nLead+1 || c.hotOff < 0 {
			continue
		}
		off := int(c.hotOff)
		ok := strings.HasPrefix(d.hotSylArena[off+nLead], tail)
		if ok {
			for j := 0; j < nLead; j++ {
				if d.hotSylArena[off+j] != lead[j] {
					ok = false
					break
				}
			}
		}
		if !ok {
			continue
		}
		if len(dyn) > 0 {
			w := d.compactWord(int(cIdx))
			dup := false
			for i := range dyn {
				if dyn[i].Word == w {
					dup = true
					break
				}
			}
			if dup {
				continue
			}
		}
		dst = append(dst, d.materializeCompact(int(cIdx)))
	}
	if len(dyn) > 0 && len(dst)-base > 1 {
		sortEntriesDesc(dst[base:])
		if len(dst)-base > maxPrefixKeep {
			dst = dst[:base+maxPrefixKeep]
		}
	}
	return dst
}

func (d *Dict) lookupLastPrefixBucket(lead []string, tail string) []Entry {
	out := d.appendLastPrefixBucketInto(nil, lead, tail, nil)
	if len(out) == 0 {
		return nil
	}
	return out
}

func (d *Dict) appendOptsLimitInto(dst []Entry, syls []string, partial, enableFuzzy, enablePhoneticCor bool, limit int, sylArena *[]string) []Entry {
	if d == nil || len(syls) == 0 {
		return dst
	}
	if !partial {
		return d.appendExactLimitInto(dst, syls, limit, sylArena)
	}
	lead := syls[:len(syls)-1]
	typed := syls[len(syls)-1]
	dst = d.appendLastPrefixBucketInto(dst, lead, typed, sylArena)
	if len(typed) < 2 {
		return dst
	}
	alts := prefixLookupAlts(typed, enableFuzzy, enablePhoneticCor)
	for _, alt := range alts {
		if len(alt) >= len(typed) {
			dst = d.appendLastPrefixBucketInto(dst, lead, alt, sylArena)
		}
	}
	return dst
}

func (d *Dict) lookupOptsLimit(syls []string, partial, enableFuzzy, enablePhoneticCor bool, limit int) []Entry {
	if d == nil || len(syls) == 0 {
		return nil
	}
	if !partial {
		return d.lookupExactLimit(syls, limit)
	}
	lead := syls[:len(syls)-1]
	typed := syls[len(syls)-1]
	exact := d.lookupLastPrefixBucket(lead, typed)
	if len(typed) < 2 {
		return exact
	}
	alts := prefixLookupAlts(typed, enableFuzzy, enablePhoneticCor)
	if len(alts) == 0 {
		return exact
	}
	var out []Entry
	for _, alt := range alts {
		if len(alt) < len(typed) {
			continue
		}
		if hits := d.lookupLastPrefixBucket(lead, alt); len(hits) > 0 {
			if out == nil && len(exact) > 0 {
				out = make([]Entry, 0, len(exact)+len(hits))
				out = append(out, exact...)
			}
			out = append(out, hits...)
		}
	}
	if out == nil {
		return exact
	}
	return out
}

func (d *Dict) appendContInto(dst []Entry, syls []string, sylArena *[]string) []Entry {
	if d == nil || len(syls) == 0 {
		return dst
	}
	base := len(dst)
	var stack [128]byte
	var dyn []Entry
	if len(d.bySylPrefix) > 0 {
		dyn = d.bySylPrefix[string(joinSylsKey(stack[:], syls))]
	}

	if d.hasV2 {
		var single [1]uint32
		ids := d.v2SylPrefix.lookup(fnv64aSyls(syls), &single)
		if len(ids) == 0 {
			if dst == nil {
				return dyn
			}
			return append(dst, dyn...)
		}
		k := len(syls)
		maxSylID := len(d.sylTable)
		if dst == nil {
			dst = make([]Entry, 0, len(dyn)+len(ids))
		}
		dst = append(dst, dyn...)
		for _, cIdx := range ids {
			if uint64(cIdx) >= uint64(len(d.v2Entries)) {
				continue
			}
			e := &d.v2Entries[cIdx]
			if e.sylLen() <= k {
				continue
			}
			pos := int(e.sylOff())
			sb := d.v2SylBytes
			ok := true
			for j := 0; j < k; j++ {
				sid, next, decOK := decodeV2SylIDChecked(sb, pos, maxSylID)
				if !decOK || d.sylTable[sid] != syls[j] {
					ok = false
					break
				}
				pos = next
			}
			if !ok {
				continue
			}
			if len(dyn) > 0 {
				w, wOK := d.v2WordChecked(cIdx)
				if !wOK {
					continue
				}
				dup := false
				for i := range dyn {
					if dyn[i].Word == w {
						dup = true
						break
					}
				}
				if dup {
					continue
				}
			}
			if ent, matOK := d.materializeV2Checked(cIdx, sylArena); matOK {
				dst = append(dst, ent)
			}
			if len(dyn) == 0 && len(dst)-base >= maxContKeep {
				break
			}
		}
		if len(dyn) > 0 && len(dst)-base > 1 {
			sortEntriesDesc(dst[base:])
			if len(dst)-base > maxContKeep {
				dst = dst[:base+maxContKeep]
			}
		}
		return dst
	}

	if len(d.compactSylPrefix) == 0 {
		if dst == nil {
			return dyn
		}
		return append(dst, dyn...)
	}
	ids := d.compactSylPrefix[fnv64aSyls(syls)]
	if len(ids) == 0 {
		if dst == nil {
			return dyn
		}
		return append(dst, dyn...)
	}
	k := len(syls)
	if dst == nil {
		dst = make([]Entry, 0, len(dyn)+len(ids))
	}
	dst = append(dst, dyn...)
	for _, cIdx := range ids {
		c := &d.compact[cIdx]
		if int(c.sylLen) <= k || c.hotOff < 0 {
			continue
		}
		off := int(c.hotOff)
		ok := true
		for j := 0; j < k; j++ {
			if d.hotSylArena[off+j] != syls[j] {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		if len(dyn) > 0 {
			w := d.compactWord(int(cIdx))
			dup := false
			for i := range dyn {
				if dyn[i].Word == w {
					dup = true
					break
				}
			}
			if dup {
				continue
			}
		}
		dst = append(dst, d.materializeCompact(int(cIdx)))
	}
	if len(dyn) > 0 && len(dst)-base > 1 {
		sortEntriesDesc(dst[base:])
		if len(dst)-base > maxContKeep {
			dst = dst[:base+maxContKeep]
		}
	}
	return dst
}

func (d *Dict) lookupCont(syls []string) []Entry {
	out := d.appendContInto(nil, syls, nil)
	if len(out) == 0 {
		return nil
	}
	return out
}

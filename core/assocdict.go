package imecore

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"math"
	"slices"
	"strings"
	"unsafe"
)

const (
	imcaMagic               = "IMCA"
	imcaVersion1            = 1
	imcaVersion2            = 2
	imcaV1HeaderSize        = 24
	imcaV2HeaderSize        = 32
	imcaEntrySize           = 6
	imcaFirstByteDirSize    = 257 * 4
	imcaFlagUTF8Sorted      = 1 << 0
	imcaFlagAttestedSingles = 1 << 1
	imcaFlagNoRepeats       = 1 << 2

	imarMagic      = "IMAR"
	imarVersion    = 1
	imarHeaderSize = 20
	assocFeatDim   = 16
	assocH1        = 32
	assocH2        = 16
)

type assocSucc struct {
	Word  string
	Score uint16
}

// AssocTable 是从开源句子下一词频次挖出的零指针 mmap 联想表（支持 IMCA v1/v2）。
type AssocTable struct {
	ver             uint32
	wordCount       int
	biCount         int
	triKeyCount     int
	triEdgeCnt      int
	attestedSingles bool
	avoidRepeats    bool

	mmapData []byte
	mapped   bool

	// IMCA v2 零拷贝只读视图（全部切片直接指向 mmapData，零 Go 指针扫描）
	v2TriKeys      []byte // triKeyCount * uint64 ((id1<<32)|id2)
	v2FirstByteDir []byte // 257 * uint32 (1-based wordID 范围)
	v2WordOffsets  []byte // (wordCount + 2) * uint32
	v2WordBlob     []byte // wordBlobLen B
	biOffsets      []byte // (wordCount + 2) * uint32 (v1 & v2 共用)
	biEntries      []byte // biCount * 6B (v1 & v2 共用)
	v2TriOffsets   []byte // (triKeyCount + 1) * uint32
	v2TriEntries   []byte // triEdgeCnt * 6B

	// IMCA v1 无指针兼容偏移表（仅加载旧版 v1 文件时分配 2 个纯 uint32 数组，0 个 GC 指针）
	v1WordPos   []uint32 // 1..wordCount -> mmapData 中 [len u8][utf8...] 偏移
	v1SortedIDs []uint32 // 仅当 v1 词表未按 UTF-8 升序时建立排序索引
	v1TriPos    []uint32 // 按 (id1<<32)|id2 升序排列的 v1 trigram 记录偏移
}

type AssocRanker struct {
	w0 [assocH1][assocFeatDim]float32
	b0 [assocH1]float32
	w1 [assocH2][assocH1]float32
	b1 [assocH2]float32
	w2 [assocH2]float32
	b2 float32
}

func LoadAssocTable(path string) (*AssocTable, error) {
	data, mapped, err := mmapReadOnly(path)
	if err != nil {
		return nil, fmt.Errorf("assoc: read %s: %w", path, err)
	}
	t, err := parseAssocTableBytes(data, mapped)
	if err != nil {
		_ = munmapReadOnly(data, mapped)
		return nil, err
	}
	return t, nil
}

func ParseAssocTable(data []byte) (*AssocTable, error) {
	return parseAssocTableBytes(data, false)
}

// Close 释放底层 mmap 映射（幂等；ParseAssocTable 内存实例上仅清空切片引用）。
func (t *AssocTable) Close() error {
	if t == nil {
		return nil
	}
	data := t.mmapData
	mapped := t.mapped
	*t = AssocTable{}
	return munmapReadOnly(data, mapped)
}

func parseAssocTableBytes(data []byte, mapped bool) (*AssocTable, error) {
	if len(data) < imcaV1HeaderSize || string(data[:4]) != imcaMagic {
		return nil, fmt.Errorf("assoc: bad magic")
	}
	ver := binary.LittleEndian.Uint32(data[4:8])
	switch ver {
	case imcaVersion2:
		return parseAssocTableV2(data, mapped)
	case imcaVersion1:
		return parseAssocTableV1(data, mapped)
	default:
		return nil, fmt.Errorf("assoc: unsupported header ver=%d", ver)
	}
}

func parseAssocTableV2(data []byte, mapped bool) (*AssocTable, error) {
	if len(data) < imcaV2HeaderSize {
		return nil, fmt.Errorf("assoc: truncated IMCA v2 header")
	}
	wordCount := int(int32(binary.LittleEndian.Uint32(data[8:12])))
	biCount := int(int32(binary.LittleEndian.Uint32(data[12:16])))
	triKeyCount := int(int32(binary.LittleEndian.Uint32(data[16:20])))
	triEdgeCnt := int(int32(binary.LittleEndian.Uint32(data[20:24])))
	wordBlobLen := int(int32(binary.LittleEndian.Uint32(data[24:28])))
	flags := binary.LittleEndian.Uint32(data[28:32])
	rem := len(data) - imcaV2HeaderSize
	if wordCount <= 0 || wordCount > 20_000_000 ||
		biCount < 0 || biCount > rem/imcaEntrySize ||
		triKeyCount < 0 || triKeyCount > rem/12 ||
		triEdgeCnt < 0 || triEdgeCnt > rem/imcaEntrySize ||
		wordBlobLen <= 0 || wordBlobLen > rem ||
		wordCount > rem/8 {
		return nil, fmt.Errorf("assoc: invalid IMCA v2 header counts")
	}
	if flags&imcaFlagUTF8Sorted == 0 {
		return nil, fmt.Errorf("assoc: IMCA v2 requires UTF-8 sorted word table")
	}

	triKeysBytes := triKeyCount * 8
	wordOffBytes := (wordCount + 2) * 4
	biOffBytes := (wordCount + 2) * 4
	triOffBytes := (triKeyCount + 1) * 4
	biEntBytes := biCount * imcaEntrySize
	triEntBytes := triEdgeCnt * imcaEntrySize

	wantLen64 := uint64(imcaV2HeaderSize) + uint64(triKeysBytes) + uint64(imcaFirstByteDirSize) +
		uint64(wordOffBytes) + uint64(biOffBytes) + uint64(triOffBytes) +
		uint64(biEntBytes) + uint64(triEntBytes) + uint64(wordBlobLen)
	if uint64(len(data)) != wantLen64 {
		return nil, fmt.Errorf("assoc: IMCA v2 size mismatch got=%d want=%d", len(data), wantLen64)
	}

	pos := imcaV2HeaderSize
	triKeys := data[pos : pos+triKeysBytes]
	pos += triKeysBytes
	firstByteDir := data[pos : pos+imcaFirstByteDirSize]
	pos += imcaFirstByteDirSize
	wordOffsets := data[pos : pos+wordOffBytes]
	pos += wordOffBytes
	biOffsets := data[pos : pos+biOffBytes]
	pos += biOffBytes
	triOffsets := data[pos : pos+triOffBytes]
	pos += triOffBytes
	biEntries := data[pos : pos+biEntBytes]
	pos += biEntBytes
	triEntries := data[pos : pos+triEntBytes]
	pos += triEntBytes
	wordBlob := data[pos : pos+wordBlobLen]

	if binary.LittleEndian.Uint32(firstByteDir[:4]) != 1 ||
		int(binary.LittleEndian.Uint32(firstByteDir[256*4:])) != wordCount+1 {
		return nil, fmt.Errorf("assoc: invalid IMCA v2 firstByteDir bounds")
	}
	if binary.LittleEndian.Uint32(wordOffsets[4:8]) != 0 ||
		int(binary.LittleEndian.Uint32(wordOffsets[(wordCount+1)*4:])) != wordBlobLen {
		return nil, fmt.Errorf("assoc: invalid IMCA v2 wordOffsets bounds")
	}
	if binary.LittleEndian.Uint32(biOffsets[:4]) != 0 ||
		int(binary.LittleEndian.Uint32(biOffsets[(wordCount+1)*4:])) != biCount {
		return nil, fmt.Errorf("assoc: invalid IMCA v2 biOffsets bounds")
	}
	if binary.LittleEndian.Uint32(triOffsets[:4]) != 0 ||
		int(binary.LittleEndian.Uint32(triOffsets[triKeyCount*4:])) != triEdgeCnt {
		return nil, fmt.Errorf("assoc: invalid IMCA v2 triOffsets bounds")
	}

	return &AssocTable{
		ver:             imcaVersion2,
		wordCount:       wordCount,
		biCount:         biCount,
		triKeyCount:     triKeyCount,
		triEdgeCnt:      triEdgeCnt,
		attestedSingles: flags&imcaFlagAttestedSingles != 0,
		avoidRepeats:    flags&imcaFlagNoRepeats != 0,
		mmapData:        data,
		mapped:          mapped,
		v2TriKeys:       triKeys,
		v2FirstByteDir:  firstByteDir,
		v2WordOffsets:   wordOffsets,
		v2WordBlob:      wordBlob,
		biOffsets:       biOffsets,
		biEntries:       biEntries,
		v2TriOffsets:    triOffsets,
		v2TriEntries:    triEntries,
	}, nil
}

func parseAssocTableV1(data []byte, mapped bool) (*AssocTable, error) {
	wordCount := int(int32(binary.LittleEndian.Uint32(data[8:12])))
	biCount := int(int32(binary.LittleEndian.Uint32(data[12:16])))
	triCount := int(int32(binary.LittleEndian.Uint32(data[16:20])))
	remAfterHdr := len(data) - imcaV1HeaderSize
	// Every v1 word occupies >=2B in the word table plus 4B in biOffsets (>=6B total);
	// every bigram occupies 6B; every trigram record header occupies >=10B.
	if wordCount <= 0 || wordCount > 20_000_000 || wordCount > remAfterHdr/6 ||
		biCount < 0 || biCount > remAfterHdr/imcaEntrySize ||
		triCount < 0 || triCount > remAfterHdr/10 {
		return nil, fmt.Errorf("assoc: invalid IMCA v1 header counts words=%d bi=%d tri=%d len=%d",
			wordCount, biCount, triCount, len(data))
	}

	pos := imcaV1HeaderSize
	wordPos := make([]uint32, wordCount+1)
	isSorted := true
	var prevWord string
	for i := 1; i <= wordCount; i++ {
		if pos >= len(data) {
			return nil, fmt.Errorf("assoc: truncated word table")
		}
		n := int(data[pos])
		if n <= 0 || pos+1+n > len(data) {
			return nil, fmt.Errorf("assoc: bad word %d", i)
		}
		wordPos[i] = uint32(pos)
		curWord := unsafe.String(&data[pos+1], n)
		if i > 1 && !(prevWord < curWord) {
			isSorted = false
		}
		prevWord = curWord
		pos += 1 + n
	}

	offBytes := (wordCount + 2) * 4
	biEntBytes := biCount * imcaEntrySize
	if pos+offBytes+biEntBytes > len(data) {
		return nil, fmt.Errorf("assoc: truncated bigram CSR")
	}
	biOffsets := data[pos : pos+offBytes]
	pos += offBytes
	biEntries := data[pos : pos+biEntBytes]
	pos += biEntBytes

	if triCount > (len(data)-pos)/10 {
		return nil, fmt.Errorf("assoc: truncated trigram table (want %d records in %d bytes)", triCount, len(data)-pos)
	}
	triPos := make([]uint32, 0, triCount)
	triSorted := true
	var prevTriKey uint64
	for i := 0; i < triCount; i++ {
		if pos+10 > len(data) {
			return nil, fmt.Errorf("assoc: truncated trigram")
		}
		recOff := uint32(pos)
		id1 := binary.LittleEndian.Uint32(data[pos:])
		id2 := binary.LittleEndian.Uint32(data[pos+4:])
		n := int(binary.LittleEndian.Uint16(data[pos+8:]))
		pos += 10
		if n < 0 || n > (len(data)-pos)/imcaEntrySize {
			return nil, fmt.Errorf("assoc: truncated trigram successors")
		}
		pos += n * imcaEntrySize
		k := (uint64(id1) << 32) | uint64(id2)
		if i > 0 && k < prevTriKey {
			triSorted = false
		}
		prevTriKey = k
		triPos = append(triPos, recOff)
	}

	t := &AssocTable{
		ver:         imcaVersion1,
		wordCount:   wordCount,
		biCount:     biCount,
		triKeyCount: len(triPos),
		mmapData:    data,
		mapped:      mapped,
		biOffsets:   biOffsets,
		biEntries:   biEntries,
		v1WordPos:   wordPos,
		v1TriPos:    triPos,
	}

	if !isSorted {
		sortedIDs := make([]uint32, wordCount)
		for i := 0; i < wordCount; i++ {
			sortedIDs[i] = uint32(i + 1)
		}
		slices.SortFunc(sortedIDs, func(a, b uint32) int {
			wa, _ := t.wordByIDView(int(a))
			wb, _ := t.wordByIDView(int(b))
			return cmp.Compare(wa, wb)
		})
		t.v1SortedIDs = sortedIDs
	}
	if !triSorted {
		slices.SortFunc(t.v1TriPos, func(a, b uint32) int {
			ka := (uint64(binary.LittleEndian.Uint32(data[a:])) << 32) | uint64(binary.LittleEndian.Uint32(data[a+4:]))
			kb := (uint64(binary.LittleEndian.Uint32(data[b:])) << 32) | uint64(binary.LittleEndian.Uint32(data[b+4:]))
			return cmp.Compare(ka, kb)
		})
	}
	return t, nil
}

// wordByIDView 返回指向底层只读缓冲区的零分配词面视图（仅在 AssocTable 内部查询期间使用）。
func (t *AssocTable) wordByIDView(id int) (string, bool) {
	if t == nil || id <= 0 || id > t.wordCount {
		return "", false
	}
	if t.ver == imcaVersion2 {
		if len(t.v2WordOffsets) < (id+2)*4 {
			return "", false
		}
		s := int(binary.LittleEndian.Uint32(t.v2WordOffsets[id*4:]))
		e := int(binary.LittleEndian.Uint32(t.v2WordOffsets[(id+1)*4:]))
		if s < 0 || s >= e || e > len(t.v2WordBlob) {
			return "", false
		}
		return unsafe.String(&t.v2WordBlob[s], e-s), true
	}
	if id >= len(t.v1WordPos) {
		return "", false
	}
	p := int(t.v1WordPos[id])
	if p < 0 || p >= len(t.mmapData) {
		return "", false
	}
	n := int(t.mmapData[p])
	if n <= 0 || p+1+n > len(t.mmapData) {
		return "", false
	}
	return unsafe.String(&t.mmapData[p+1], n), true
}

func (t *AssocTable) lookupWordID(word string) (int, bool) {
	if t == nil || word == "" || t.wordCount <= 0 {
		return 0, false
	}
	if t.ver == imcaVersion2 {
		if len(t.v2FirstByteDir) < imcaFirstByteDirSize {
			return 0, false
		}
		b0 := int(word[0])
		lo := int(binary.LittleEndian.Uint32(t.v2FirstByteDir[b0*4:]))
		hi := int(binary.LittleEndian.Uint32(t.v2FirstByteDir[(b0+1)*4:]))
		if lo < 1 || lo >= hi || hi > t.wordCount+1 {
			return 0, false
		}
		for lo < hi {
			mid := int(uint(lo+hi) >> 1)
			w, ok := t.wordByIDView(mid)
			if !ok {
				return 0, false
			}
			if w < word {
				lo = mid + 1
			} else if w > word {
				hi = mid
			} else {
				return mid, true
			}
		}
		return 0, false
	}

	if len(t.v1SortedIDs) > 0 {
		lo, hi := 0, len(t.v1SortedIDs)
		for lo < hi {
			mid := int(uint(lo+hi) >> 1)
			id := int(t.v1SortedIDs[mid])
			w, ok := t.wordByIDView(id)
			if !ok {
				return 0, false
			}
			if w < word {
				lo = mid + 1
			} else if w > word {
				hi = mid
			} else {
				return id, true
			}
		}
		return 0, false
	}

	lo, hi := 1, t.wordCount+1
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		w, ok := t.wordByIDView(mid)
		if !ok {
			return 0, false
		}
		if w < word {
			lo = mid + 1
		} else if w > word {
			hi = mid
		} else {
			return mid, true
		}
	}
	return 0, false
}

func (t *AssocTable) biRangeByID(id int) (entries []byte, start, end int, ok bool) {
	if t == nil || id <= 0 || id > t.wordCount || len(t.biOffsets) < (id+2)*4 {
		return nil, 0, 0, false
	}
	s := int(binary.LittleEndian.Uint32(t.biOffsets[id*4:]))
	e := int(binary.LittleEndian.Uint32(t.biOffsets[(id+1)*4:]))
	if s < 0 || s >= e || e > t.biCount || e*imcaEntrySize > len(t.biEntries) {
		return nil, 0, 0, false
	}
	return t.biEntries, s, e, true
}

func (t *AssocTable) triRangeByIDs(id1, id2 int) (entries []byte, start, end int, ok bool) {
	if t == nil || id1 <= 0 || id2 <= 0 || t.triKeyCount <= 0 {
		return nil, 0, 0, false
	}
	target := (uint64(uint32(id1)) << 32) | uint64(uint32(id2))
	if t.ver == imcaVersion2 {
		if len(t.v2TriKeys) < t.triKeyCount*8 {
			return nil, 0, 0, false
		}
		lo, hi := 0, t.triKeyCount
		for lo < hi {
			mid := int(uint(lo+hi) >> 1)
			k := binary.LittleEndian.Uint64(t.v2TriKeys[mid*8:])
			if k < target {
				lo = mid + 1
			} else if k > target {
				hi = mid
			} else {
				if len(t.v2TriOffsets) < (mid+2)*4 {
					return nil, 0, 0, false
				}
				s := int(binary.LittleEndian.Uint32(t.v2TriOffsets[mid*4:]))
				e := int(binary.LittleEndian.Uint32(t.v2TriOffsets[(mid+1)*4:]))
				if s < 0 || s >= e || e > t.triEdgeCnt || e*imcaEntrySize > len(t.v2TriEntries) {
					return nil, 0, 0, false
				}
				return t.v2TriEntries, s, e, true
			}
		}
		return nil, 0, 0, false
	}

	data := t.mmapData
	lo, hi := 0, len(t.v1TriPos)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		p := int(t.v1TriPos[mid])
		if p < 0 || p+10 > len(data) {
			return nil, 0, 0, false
		}
		k := (uint64(binary.LittleEndian.Uint32(data[p:])) << 32) | uint64(binary.LittleEndian.Uint32(data[p+4:]))
		if k < target {
			lo = mid + 1
		} else if k > target {
			hi = mid
		} else {
			n := int(binary.LittleEndian.Uint16(data[p+8:]))
			if n <= 0 || n > (len(data)-p-10)/imcaEntrySize {
				return nil, 0, 0, false
			}
			return data[p+10 : p+10+n*imcaEntrySize], 0, n, true
		}
	}
	return nil, 0, 0, false
}

// ForEachBigram 零分配遍历 prev 的全部联想二元后继；fn 返回 false 时提前终止。
func (t *AssocTable) ForEachBigram(prev string, fn func(word string, score uint16) bool) {
	if t == nil || prev == "" || fn == nil {
		return
	}
	id, ok := t.lookupWordID(prev)
	if !ok {
		return
	}
	entries, start, end, ok := t.biRangeByID(id)
	if !ok {
		return
	}
	for i := start; i < end; i++ {
		off := i * imcaEntrySize
		nid := int(binary.LittleEndian.Uint32(entries[off:]))
		score := binary.LittleEndian.Uint16(entries[off+4:])
		if w, ok := t.wordByIDView(nid); ok {
			if !fn(w, score) {
				return
			}
		}
	}
}

// ForEachTrigram 零分配遍历 (prev2, prev1) 的全部联想三元后继；fn 返回 false 时提前终止。
func (t *AssocTable) ForEachTrigram(prev2, prev1 string, fn func(word string, score uint16) bool) {
	if t == nil || prev2 == "" || prev1 == "" || fn == nil {
		return
	}
	id1, ok1 := t.lookupWordID(prev2)
	if !ok1 {
		return
	}
	id2, ok2 := t.lookupWordID(prev1)
	if !ok2 {
		return
	}
	entries, start, end, ok := t.triRangeByIDs(id1, id2)
	if !ok {
		return
	}
	for i := start; i < end; i++ {
		off := i * imcaEntrySize
		nid := int(binary.LittleEndian.Uint32(entries[off:]))
		score := binary.LittleEndian.Uint16(entries[off+4:])
		if w, ok := t.wordByIDView(nid); ok {
			if !fn(w, score) {
				return
			}
		}
	}
}

func (t *AssocTable) Bigrams(prev string) []assocSucc {
	if t == nil || prev == "" {
		return nil
	}
	id, ok := t.lookupWordID(prev)
	if !ok {
		return nil
	}
	entries, start, end, ok := t.biRangeByID(id)
	if !ok {
		return nil
	}
	out := make([]assocSucc, 0, end-start)
	for i := start; i < end; i++ {
		off := i * imcaEntrySize
		nid := int(binary.LittleEndian.Uint32(entries[off:]))
		score := binary.LittleEndian.Uint16(entries[off+4:])
		if w, ok := t.wordByIDView(nid); ok {
			out = append(out, assocSucc{Word: strings.Clone(w), Score: score})
		}
	}
	return out
}

func (t *AssocTable) Trigrams(prev2, prev1 string) []assocSucc {
	if t == nil || prev2 == "" || prev1 == "" {
		return nil
	}
	id1, ok1 := t.lookupWordID(prev2)
	if !ok1 {
		return nil
	}
	id2, ok2 := t.lookupWordID(prev1)
	if !ok2 {
		return nil
	}
	entries, start, end, ok := t.triRangeByIDs(id1, id2)
	if !ok {
		return nil
	}
	out := make([]assocSucc, 0, end-start)
	for i := start; i < end; i++ {
		off := i * imcaEntrySize
		nid := int(binary.LittleEndian.Uint32(entries[off:]))
		score := binary.LittleEndian.Uint16(entries[off+4:])
		if w, ok := t.wordByIDView(nid); ok {
			out = append(out, assocSucc{Word: strings.Clone(w), Score: score})
		}
	}
	return out
}

// BigramScore 原地在 CSR 条目上按整数 wordID 扫描，零堆分配。
func (t *AssocTable) BigramScore(prev, next string) uint16 {
	if t == nil || prev == "" || next == "" {
		return 0
	}
	prevID, ok1 := t.lookupWordID(prev)
	if !ok1 {
		return 0
	}
	nextID, ok2 := t.lookupWordID(next)
	if !ok2 {
		return 0
	}
	entries, start, end, ok := t.biRangeByID(prevID)
	if !ok {
		return 0
	}
	target := uint32(nextID)
	for i := start; i < end; i++ {
		off := i * imcaEntrySize
		if binary.LittleEndian.Uint32(entries[off:]) == target {
			return binary.LittleEndian.Uint16(entries[off+4:])
		}
	}
	return 0
}

// TrigramScore 原地在三元 CSR 条目上按整数 wordID 扫描，零堆分配。
func (t *AssocTable) TrigramScore(prev2, prev1, next string) uint16 {
	if t == nil || prev2 == "" || prev1 == "" || next == "" {
		return 0
	}
	id1, ok1 := t.lookupWordID(prev2)
	if !ok1 {
		return 0
	}
	id2, ok2 := t.lookupWordID(prev1)
	if !ok2 {
		return 0
	}
	nextID, ok3 := t.lookupWordID(next)
	if !ok3 {
		return 0
	}
	entries, start, end, ok := t.triRangeByIDs(id1, id2)
	if !ok {
		return 0
	}
	target := uint32(nextID)
	for i := start; i < end; i++ {
		off := i * imcaEntrySize
		if binary.LittleEndian.Uint32(entries[off:]) == target {
			return binary.LittleEndian.Uint16(entries[off+4:])
		}
	}
	return 0
}

func LoadAssocRanker(path string) (*AssocRanker, error) {
	data, mapped, err := mmapReadOnly(path)
	if err != nil {
		return nil, fmt.Errorf("assoc-rank: read %s: %w", path, err)
	}
	defer func() { _ = munmapReadOnly(data, mapped) }()
	return ParseAssocRanker(data)
}

func ParseAssocRanker(data []byte) (*AssocRanker, error) {
	need := imarHeaderSize + (assocH1*assocFeatDim+assocH1+assocH2*assocH1+assocH2+assocH2+1)*4
	if len(data) != need || string(data[:4]) != imarMagic {
		return nil, fmt.Errorf("assoc-rank: bad model")
	}
	ver := binary.LittleEndian.Uint32(data[4:8])
	inDim := int(binary.LittleEndian.Uint32(data[8:12]))
	h1 := int(binary.LittleEndian.Uint32(data[12:16]))
	h2 := int(binary.LittleEndian.Uint32(data[16:20]))
	if ver != imarVersion || inDim != assocFeatDim || h1 != assocH1 || h2 != assocH2 {
		return nil, fmt.Errorf("assoc-rank: unsupported header")
	}
	r := &AssocRanker{}
	pos := imarHeaderSize
	read := func() float32 {
		v := mathFloat32(binary.LittleEndian.Uint32(data[pos:]))
		pos += 4
		return v
	}
	for i := 0; i < assocH1; i++ {
		for j := 0; j < assocFeatDim; j++ {
			r.w0[i][j] = read()
		}
	}
	for i := 0; i < assocH1; i++ {
		r.b0[i] = read()
	}
	for i := 0; i < assocH2; i++ {
		for j := 0; j < assocH1; j++ {
			r.w1[i][j] = read()
		}
	}
	for i := 0; i < assocH2; i++ {
		r.b1[i] = read()
	}
	for i := 0; i < assocH2; i++ {
		r.w2[i] = read()
	}
	r.b2 = read()
	return r, nil
}

func mathFloat32(bits uint32) float32 {
	return math.Float32frombits(bits)
}

func (r *AssocRanker) Score(feat *[assocFeatDim]float32) float32 {
	if r == nil || feat == nil {
		return 0
	}
	var h1 [assocH1]float32
	for i := 0; i < assocH1; i++ {
		sum := r.b0[i]
		for j := 0; j < assocFeatDim; j++ {
			sum += r.w0[i][j] * feat[j]
		}
		if sum > 0 {
			h1[i] = sum
		}
	}
	var h2 [assocH2]float32
	for i := 0; i < assocH2; i++ {
		sum := r.b1[i]
		for j := 0; j < assocH1; j++ {
			sum += r.w1[i][j] * h1[j]
		}
		if sum > 0 {
			h2[i] = sum
		}
	}
	out := r.b2
	for i := 0; i < assocH2; i++ {
		out += r.w2[i] * h2[i]
	}
	return out
}

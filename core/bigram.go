package imecore

// bigram.go — IMCB v1/v2 零拷贝 mmap 词间搭配表加载与查询。

import (
	"encoding/binary"
	"errors"
	"fmt"
	"unsafe"
)

const (
	imcbMagic      = "IMCB"
	imcbVersion1   = 1
	imcbVersion2   = 2
	imcbHeaderSize = 24
	imcbEntrySize  = 6 // curID(uint32) + cost(int16)
	imcbHashDirLen = 65537
)

// DefaultBigramCost 是未命中或未映射时的回退代价。
var DefaultBigramCost = float64(400)

// Bigram 是加载后的搭配表。加载完成后只读查询，并发安全。
type Bigram struct {
	idCount    int
	maxScore   int
	minCost    float64
	keyCnt     int
	entryCnt   int
	EntryCount int

	mmapData      []byte
	mapped        bool
	rawOffsets    []byte // (maxWordID + 2) * uint32 little-endian
	nativeEntries []byte // entryCnt * (curID uint32, cost int16)

	// IMCB v2 自包含零拷贝词表段（零 Go 指针，零堆分配）
	hasStaticVocab  bool
	idWordOffsets   []byte // (maxWordID + 2) * uint32 -> vocabBlob 偏移
	wordHashDir     []byte // 65537 * uint32 -> wordHashEntries 桶边界
	wordHashEntries []byte // hashCnt * (hashLo32 uint32, wordID uint32)
	vocabBlob       []byte // 连续 UTF-8 词面字节

	// 动态词映射层：仅在 IMCB v1 或测试显式调用 SetWordID 写入非静态词时惰性分配。
	dynWordID map[string]int
	dynIDWord map[int]string
}

// LoadBigram 使用零拷贝 mmap（Linux/macOS/Windows，其他平台回退 ReadFile）加载 IMCB v1/v2 bigram 文件。
func LoadBigram(path string) (*Bigram, error) {
	data, mapped, err := mmapReadOnly(path)
	if err != nil {
		return nil, fmt.Errorf("bigram: open %s: %w", path, err)
	}
	if len(data) < imcbHeaderSize || string(data[:4]) != imcbMagic {
		_ = munmapReadOnly(data, mapped)
		return nil, errors.New("bigram: bad magic (want IMCB)")
	}
	bg, err := parseNativeBigram(data, mapped)
	if err != nil {
		_ = munmapReadOnly(data, mapped)
		return nil, err
	}
	return bg, nil
}

// ParseBigram 从内存字节解析 IMCB v1/v2 bigram。
func ParseBigram(data []byte) (*Bigram, error) {
	if len(data) < imcbHeaderSize || string(data[:4]) != imcbMagic {
		return nil, errors.New("bigram: bad magic (want IMCB)")
	}
	return parseNativeBigram(data, false)
}

// Close 释放底层 mmap 映射（幂等；ParseBigram 内存实例上为空操作）。
func (b *Bigram) Close() error {
	if b == nil {
		return nil
	}
	data := b.mmapData
	mapped := b.mapped
	b.mmapData = nil
	b.mapped = false
	b.rawOffsets = nil
	b.nativeEntries = nil
	b.idWordOffsets = nil
	b.wordHashDir = nil
	b.wordHashEntries = nil
	b.vocabBlob = nil
	b.hasStaticVocab = false
	b.dynWordID = nil
	b.dynIDWord = nil
	b.idCount = 0
	b.keyCnt = 0
	b.entryCnt = 0
	b.EntryCount = 0
	return munmapReadOnly(data, mapped)
}

// HasStaticVocab 报告该 Bigram 是否内嵌 IMCB v2 零拷贝静态词表（无需从 Dict 回填 SetWordID）。
func (b *Bigram) HasStaticVocab() bool {
	return b != nil && b.hasStaticVocab
}

func (b *Bigram) IDCount() int {
	if b == nil {
		return 0
	}
	return b.idCount
}

func (b *Bigram) MaxScore() int {
	if b == nil {
		return 0
	}
	return b.maxScore
}

func (b *Bigram) SetWordID(word string, id int) {
	if b == nil || word == "" {
		return
	}
	if b.hasStaticVocab {
		if curID, ok := b.staticWordID(word); ok && curID == id {
			return
		}
	}
	if b.dynWordID == nil {
		hint := 16
		if !b.hasStaticVocab && b.idCount > 64 {
			hint = min(b.idCount, 200000)
		}
		b.dynWordID = make(map[string]int, hint)
	}
	if b.dynIDWord == nil {
		hint := 16
		if !b.hasStaticVocab && b.idCount > 64 {
			hint = min(b.idCount, 200000)
		}
		b.dynIDWord = make(map[int]string, hint)
	}
	b.dynWordID[word] = id
	if id > 0 {
		if _, exists := b.dynIDWord[id]; !exists {
			if _, staticOK := b.staticWordByID(id); !staticOK {
				b.dynIDWord[id] = word
			}
		}
	}
}

func (b *Bigram) staticWordByID(id int) (string, bool) {
	if !b.hasStaticVocab || id <= 0 || id > b.idCount || len(b.idWordOffsets) < (id+2)*4 {
		return "", false
	}
	s := int(binary.LittleEndian.Uint32(b.idWordOffsets[id*4:]))
	e := int(binary.LittleEndian.Uint32(b.idWordOffsets[(id+1)*4:]))
	if s < 0 || s >= e || e > len(b.vocabBlob) {
		return "", false
	}
	return unsafe.String(&b.vocabBlob[s], e-s), true
}

func (b *Bigram) staticWordID(word string) (int, bool) {
	if !b.hasStaticVocab || word == "" || len(b.wordHashDir) < imcbHashDirLen*4 {
		return 0, false
	}
	h := fnv64aStr(word)
	bucket := int(h >> 48)
	targetLo := uint32(h)
	lo := int(binary.LittleEndian.Uint32(b.wordHashDir[bucket*4:]))
	hi := int(binary.LittleEndian.Uint32(b.wordHashDir[(bucket+1)*4:]))
	if lo < 0 || lo >= hi || hi*8 > len(b.wordHashEntries) {
		return 0, false
	}
	l, r := lo, hi
	for l < r {
		mid := int(uint(l+r) >> 1)
		hLo := binary.LittleEndian.Uint32(b.wordHashEntries[mid*8:])
		if hLo < targetLo {
			l = mid + 1
		} else {
			r = mid
		}
	}
	for i := l; i < hi; i++ {
		off := i * 8
		if binary.LittleEndian.Uint32(b.wordHashEntries[off:]) != targetLo {
			break
		}
		id := int(binary.LittleEndian.Uint32(b.wordHashEntries[off+4:]))
		if w, ok := b.staticWordByID(id); ok && w == word {
			return id, true
		}
	}
	return 0, false
}

// WordByID 把 bigram 词 ID 反查为词面。
func (b *Bigram) WordByID(id int) (string, bool) {
	if b == nil || id <= 0 {
		return "", false
	}
	if b.dynIDWord != nil {
		if w, ok := b.dynIDWord[id]; ok {
			return w, true
		}
	}
	return b.staticWordByID(id)
}

func (b *Bigram) WordID(word string) (int, bool) {
	if b == nil || word == "" {
		return 0, false
	}
	if b.dynWordID != nil {
		if id, ok := b.dynWordID[word]; ok {
			return id, true
		}
	}
	return b.staticWordID(word)
}

// parseNativeBigram 解析 IMCB v1/v2 CSR 二进制 Bigram。
func parseNativeBigram(data []byte, mapped bool) (*Bigram, error) {
	ver := binary.LittleEndian.Uint32(data[4:8])
	if ver != imcbVersion1 && ver != imcbVersion2 {
		return nil, fmt.Errorf("bigram: unsupported IMCB version %d", ver)
	}
	maxWordID := int(int32(binary.LittleEndian.Uint32(data[8:12])))
	entryCnt := int(int32(binary.LittleEndian.Uint32(data[12:16])))
	fbCost := int(binary.LittleEndian.Uint16(data[16:18]))
	minC := int(int16(binary.LittleEndian.Uint16(data[18:20])))
	hdrBlobLen := int(binary.LittleEndian.Uint32(data[20:24]))
	if maxWordID < 0 || maxWordID > 50_000_000 || entryCnt < 0 || entryCnt > 200_000_000 {
		return nil, errors.New("bigram: invalid IMCB header counts")
	}
	nOff := maxWordID + 2
	offBytes := nOff * 4
	entBytes := entryCnt * imcbEntrySize
	csrEnd := imcbHeaderSize + offBytes + entBytes
	if csrEnd > len(data) || (ver == imcbVersion1 && csrEnd != len(data)) {
		return nil, fmt.Errorf("bigram: IMCB length mismatch %d vs %d", csrEnd, len(data))
	}

	rawOffsets := data[imcbHeaderSize : imcbHeaderSize+offBytes]
	nativeEntries := data[imcbHeaderSize+offBytes : csrEnd]

	firstOff := binary.LittleEndian.Uint32(rawOffsets[:4])
	lastOff := binary.LittleEndian.Uint32(rawOffsets[(nOff-1)*4:])
	if firstOff != 0 || int(lastOff) != entryCnt {
		return nil, fmt.Errorf("bigram: invalid IMCB CSR boundary offsets (%d..%d, want 0..%d)", firstOff, lastOff, entryCnt)
	}
	// 对小型内存切片执行完整单调性校验；大文件 mmap 仅触碰首尾页并在查询时做 O(1) 边界保护。
	if !mapped && nOff <= 4096 {
		var prev uint32
		for i := 0; i < nOff; i++ {
			v := binary.LittleEndian.Uint32(rawOffsets[i*4:])
			if v < prev || int(v) > entryCnt {
				return nil, fmt.Errorf("bigram: invalid IMCB CSR offset[%d]=%d", i, v)
			}
			prev = v
		}
	}

	bg := &Bigram{
		idCount:       maxWordID,
		keyCnt:        maxWordID + 1,
		entryCnt:      entryCnt,
		EntryCount:    entryCnt,
		maxScore:      fbCost,
		minCost:       float64(minC),
		mmapData:      data,
		mapped:        mapped,
		rawOffsets:    rawOffsets,
		nativeEntries: nativeEntries,
	}

	if ver == imcbVersion2 && (hdrBlobLen > 0 || len(data) > csrEnd) {
		if hdrBlobLen < 0 {
			return nil, errors.New("bigram: negative IMCB v2 wordBlobLen")
		}
		pad := (4 - (entBytes % 4)) % 4
		pos := csrEnd + pad
		idWordOffBytes := (maxWordID + 2) * 4
		hashDirBytes := imcbHashDirLen * 4
		if pos+idWordOffBytes+hashDirBytes > len(data) {
			return nil, errors.New("bigram: truncated IMCB v2 vocab directory")
		}
		idWordOffsets := data[pos : pos+idWordOffBytes]
		pos += idWordOffBytes
		wordHashDir := data[pos : pos+hashDirBytes]
		pos += hashDirBytes

		if binary.LittleEndian.Uint32(idWordOffsets[:4]) != 0 ||
			int(binary.LittleEndian.Uint32(idWordOffsets[(maxWordID+1)*4:])) != hdrBlobLen {
			return nil, errors.New("bigram: invalid IMCB v2 idWordOffsets bounds")
		}
		hashCnt := int(binary.LittleEndian.Uint32(wordHashDir[(imcbHashDirLen-1)*4:]))
		if binary.LittleEndian.Uint32(wordHashDir[:4]) != 0 || hashCnt < 0 || hashCnt > maxWordID {
			return nil, errors.New("bigram: invalid IMCB v2 wordHashDir bounds")
		}
		hashEntBytes := hashCnt * 8
		if pos+hashEntBytes+hdrBlobLen != len(data) {
			return nil, fmt.Errorf("bigram: IMCB v2 vocab size mismatch %d != %d", pos+hashEntBytes+hdrBlobLen, len(data))
		}
		bg.idWordOffsets = idWordOffsets
		bg.wordHashDir = wordHashDir
		bg.wordHashEntries = data[pos : pos+hashEntBytes]
		bg.vocabBlob = data[pos+hashEntBytes : pos+hashEntBytes+hdrBlobLen]
		bg.hasStaticVocab = true
	}

	return bg, nil
}

func (b *Bigram) offsetRange(prevID int) (start, end int, ok bool) {
	if b == nil || prevID < 0 || prevID >= b.keyCnt || len(b.rawOffsets) < (prevID+2)*4 {
		return 0, 0, false
	}
	s := int(binary.LittleEndian.Uint32(b.rawOffsets[prevID*4:]))
	e := int(binary.LittleEndian.Uint32(b.rawOffsets[(prevID+1)*4:]))
	if s < 0 || s >= e || e > b.entryCnt || e*imcbEntrySize > len(b.nativeEntries) {
		return 0, 0, false
	}
	return s, e, true
}

// FindBigramByID 精确查找 (prevID, curID) 的转移代价。
func (b *Bigram) FindBigramByID(prevID, curID int) (float64, bool) {
	if b == nil || prevID < 1 || curID < 1 || curID > b.idCount {
		return 0, false
	}
	start, end, ok := b.offsetRange(prevID)
	if !ok {
		return 0, false
	}
	lo, hi := start, end
	target := uint32(curID)
	entries := b.nativeEntries
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		id := binary.LittleEndian.Uint32(entries[mid*imcbEntrySize:])
		if id < target {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo >= end {
		return 0, false
	}
	off := lo * imcbEntrySize
	if binary.LittleEndian.Uint32(entries[off:]) != target {
		return 0, false
	}
	return float64(int16(binary.LittleEndian.Uint16(entries[off+4:]))), true
}

func (b *Bigram) BigramCostByID(prevID, curID int) float64 {
	if c, ok := b.FindBigramByID(prevID, curID); ok {
		return c
	}
	return b.fallbackCost()
}

func (b *Bigram) fallbackCost() float64 {
	if b == nil || b.maxScore <= 0 {
		return DefaultBigramCost
	}
	return float64(b.maxScore)
}

func (b *Bigram) BigramCost(prev, cur string) float64 {
	if b == nil {
		return DefaultBigramCost
	}
	prevID, ok := b.WordID(prev)
	if !ok {
		return b.fallbackCost()
	}
	curID, ok := b.WordID(cur)
	if !ok {
		return b.fallbackCost()
	}
	return b.BigramCostByID(prevID, curID)
}

// ForEachRight 零分配遍历 prevID 的全部后继 (curID, cost)；fn 返回 false 时提前终止。
func (b *Bigram) ForEachRight(prevID int, fn func(curID int, cost float64) bool) {
	start, end, ok := b.offsetRange(prevID)
	if !ok || fn == nil {
		return
	}
	entries := b.nativeEntries
	for i := start; i < end; i++ {
		off := i * imcbEntrySize
		cid := int(binary.LittleEndian.Uint32(entries[off:]))
		cost := float64(int16(binary.LittleEndian.Uint16(entries[off+4:])))
		if !fn(cid, cost) {
			return
		}
	}
}

func (b *Bigram) RightValues(prevID int) []int {
	start, end, ok := b.offsetRange(prevID)
	if !ok {
		return nil
	}
	out := make([]int, 0, end-start)
	entries := b.nativeEntries
	for i := start; i < end; i++ {
		out = append(out, int(binary.LittleEndian.Uint32(entries[i*imcbEntrySize:])))
	}
	return out
}

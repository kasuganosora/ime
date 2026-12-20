package imecore

// bigram.go — IMCB v1 词间搭配表加载与查询。

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

const (
	imcbMagic      = "IMCB"
	imcbVersion    = 1
	imcbHeaderSize = 24
	imcbEntrySize  = 6 // curID(uint32) + cost(int16)
)

// DefaultBigramCost 是未命中或未映射时的回退代价。
var DefaultBigramCost = float64(400)

// Bigram 是加载后的搭配表。加载完成后只读查询，并发安全。
type Bigram struct {
	idCount       int
	maxScore      int
	minCost       float64
	keyCnt        int
	entryCnt      int
	nativeOffsets []uint32
	nativeEntries []byte
	wordID        map[string]int
	idWord        map[int]string
	EntryCount    int
}

// LoadBigram 读取并解析 IMCB v1 bigram 文件。
func LoadBigram(path string) (*Bigram, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("bigram: open %s: %w", path, err)
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("bigram: read: %w", err)
	}
	return ParseBigram(data)
}

// ParseBigram 从内存字节解析 IMCB v1 bigram。
func ParseBigram(data []byte) (*Bigram, error) {
	if len(data) < imcbHeaderSize || string(data[:4]) != imcbMagic {
		return nil, errors.New("bigram: bad magic (want IMCB)")
	}
	return parseNativeBigram(data)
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
	if b == nil {
		return
	}
	if b.wordID == nil {
		b.wordID = make(map[string]int)
	}
	if b.idWord == nil {
		b.idWord = make(map[int]string)
	}
	b.wordID[word] = id
	if id > 0 {
		if _, exists := b.idWord[id]; !exists {
			b.idWord[id] = word
		}
	}
}

// WordByID 把 bigram 词 ID 反查为词面。
func (b *Bigram) WordByID(id int) (string, bool) {
	if b == nil || id <= 0 || b.idWord == nil {
		return "", false
	}
	w, ok := b.idWord[id]
	return w, ok
}

func (b *Bigram) WordID(word string) (int, bool) {
	if b == nil || b.wordID == nil {
		return 0, false
	}
	id, ok := b.wordID[word]
	return id, ok
}

// parseNativeBigram 解析 IMCB v1 CSR 二进制 Bigram。
// 布局：Header(24B) + offsets[(maxWordID+2)*uint32] + entries[entryCount*(curID uint32, cost int16)]
func parseNativeBigram(data []byte) (*Bigram, error) {
	ver := binary.LittleEndian.Uint32(data[4:8])
	if ver != imcbVersion {
		return nil, fmt.Errorf("bigram: unsupported IMCB version %d", ver)
	}
	maxWordID := int(binary.LittleEndian.Uint32(data[8:12]))
	entryCnt := int(binary.LittleEndian.Uint32(data[12:16]))
	fbCost := int(binary.LittleEndian.Uint16(data[16:18]))
	minC := int(int16(binary.LittleEndian.Uint16(data[18:20])))
	if maxWordID < 0 || entryCnt < 0 {
		return nil, errors.New("bigram: invalid IMCB header counts")
	}
	nOff := maxWordID + 2
	offBytes := nOff * 4
	entBytes := entryCnt * imcbEntrySize
	if imcbHeaderSize+offBytes+entBytes != len(data) {
		return nil, fmt.Errorf("bigram: IMCB length mismatch %d != %d", imcbHeaderSize+offBytes+entBytes, len(data))
	}
	offsets := make([]uint32, nOff)
	pos := imcbHeaderSize
	var prev uint32
	for i := 0; i < nOff; i++ {
		v := binary.LittleEndian.Uint32(data[pos:])
		if v < prev || int(v) > entryCnt {
			return nil, fmt.Errorf("bigram: invalid IMCB CSR offset[%d]=%d", i, v)
		}
		offsets[i] = v
		prev = v
		pos += 4
	}
	return &Bigram{
		idCount:       maxWordID,
		keyCnt:        maxWordID + 1,
		entryCnt:      entryCnt,
		maxScore:      fbCost,
		minCost:       float64(minC),
		nativeOffsets: offsets,
		nativeEntries: data[pos:],
		EntryCount:    entryCnt,
		wordID:        make(map[string]int),
		idWord:        make(map[int]string),
	}, nil
}

// FindBigramByID 精确查找 (prevID, curID) 的转移代价。
func (b *Bigram) FindBigramByID(prevID, curID int) (float64, bool) {
	if b == nil || prevID < 1 || curID < 1 || curID > b.idCount || prevID >= b.keyCnt {
		return 0, false
	}
	start := int(b.nativeOffsets[prevID])
	end := int(b.nativeOffsets[prevID+1])
	if start >= end {
		return 0, false
	}
	lo, hi := start, end
	target := uint32(curID)
	entries := b.nativeEntries
	for lo < hi {
		mid := lo + (hi-lo)/2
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
	if b == nil || b.wordID == nil {
		return b.fallbackCost()
	}
	prevID, ok := b.wordID[prev]
	if !ok {
		return b.fallbackCost()
	}
	curID, ok := b.wordID[cur]
	if !ok {
		return b.fallbackCost()
	}
	return b.BigramCostByID(prevID, curID)
}

func (b *Bigram) RightValues(prevID int) []int {
	if b == nil || prevID < 0 || prevID >= b.keyCnt {
		return nil
	}
	start := int(b.nativeOffsets[prevID])
	end := int(b.nativeOffsets[prevID+1])
	if start >= end {
		return nil
	}
	out := make([]int, 0, end-start)
	for i := start; i < end; i++ {
		out = append(out, int(binary.LittleEndian.Uint32(b.nativeEntries[i*imcbEntrySize:])))
	}
	return out
}

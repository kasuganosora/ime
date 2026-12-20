package imecore

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
)

const (
	imcaMagic      = "IMCA"
	imcaVersion    = 1
	imcaHeaderSize = 24
	imcaEntrySize  = 6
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

// AssocTable 是从开源句子下一词频次挖出的联想表，按条件频次而不是句子 PMI 排序。
type AssocTable struct {
	words   []string
	wordID  map[string]int
	offsets []uint32
	entries []byte
	tri     map[uint64][]assocSucc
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
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("assoc: read %s: %w", path, err)
	}
	return ParseAssocTable(data)
}

func ParseAssocTable(data []byte) (*AssocTable, error) {
	if len(data) < imcaHeaderSize || string(data[:4]) != imcaMagic {
		return nil, fmt.Errorf("assoc: bad magic")
	}
	ver := binary.LittleEndian.Uint32(data[4:8])
	wordCount := int(binary.LittleEndian.Uint32(data[8:12]))
	biCount := int(binary.LittleEndian.Uint32(data[12:16]))
	triCount := int(binary.LittleEndian.Uint32(data[16:20]))
	if ver != imcaVersion || wordCount <= 0 {
		return nil, fmt.Errorf("assoc: unsupported header ver=%d words=%d", ver, wordCount)
	}
	pos := imcaHeaderSize
	words := make([]string, wordCount+1)
	wordID := make(map[string]int, wordCount)
	for i := 1; i <= wordCount; i++ {
		if pos >= len(data) {
			return nil, fmt.Errorf("assoc: truncated word table")
		}
		n := int(data[pos])
		pos++
		if n <= 0 || pos+n > len(data) {
			return nil, fmt.Errorf("assoc: bad word %d", i)
		}
		words[i] = string(data[pos : pos+n])
		wordID[words[i]] = i
		pos += n
	}
	offCount := wordCount + 2
	if pos+offCount*4+biCount*imcaEntrySize > len(data) {
		return nil, fmt.Errorf("assoc: truncated bigram CSR")
	}
	offsets := make([]uint32, offCount)
	for i := 0; i < offCount; i++ {
		offsets[i] = binary.LittleEndian.Uint32(data[pos:])
		pos += 4
	}
	entries := make([]byte, biCount*imcaEntrySize)
	copy(entries, data[pos:pos+len(entries)])
	pos += len(entries)

	tri := make(map[uint64][]assocSucc, triCount)
	for i := 0; i < triCount; i++ {
		if pos+10 > len(data) {
			return nil, fmt.Errorf("assoc: truncated trigram")
		}
		id1 := binary.LittleEndian.Uint32(data[pos:])
		id2 := binary.LittleEndian.Uint32(data[pos+4:])
		n := int(binary.LittleEndian.Uint16(data[pos+8:]))
		pos += 10
		if pos+n*imcaEntrySize > len(data) {
			return nil, fmt.Errorf("assoc: truncated trigram successors")
		}
		succ := make([]assocSucc, 0, n)
		for j := 0; j < n; j++ {
			nid := int(binary.LittleEndian.Uint32(data[pos:]))
			score := binary.LittleEndian.Uint16(data[pos+4:])
			pos += imcaEntrySize
			if nid > 0 && nid <= wordCount {
				succ = append(succ, assocSucc{Word: words[nid], Score: score})
			}
		}
		tri[(uint64(id1)<<32)|uint64(id2)] = succ
	}
	return &AssocTable{words: words, wordID: wordID, offsets: offsets, entries: entries, tri: tri}, nil
}

func (t *AssocTable) Bigrams(prev string) []assocSucc {
	if t == nil {
		return nil
	}
	id, ok := t.wordID[prev]
	if !ok || id <= 0 || id+1 >= len(t.offsets) {
		return nil
	}
	start, end := int(t.offsets[id]), int(t.offsets[id+1])
	if start >= end {
		return nil
	}
	out := make([]assocSucc, 0, end-start)
	for i := start; i < end; i++ {
		off := i * imcaEntrySize
		nid := int(binary.LittleEndian.Uint32(t.entries[off:]))
		score := binary.LittleEndian.Uint16(t.entries[off+4:])
		if nid > 0 && nid < len(t.words) {
			out = append(out, assocSucc{Word: t.words[nid], Score: score})
		}
	}
	return out
}

func (t *AssocTable) Trigrams(prev2, prev1 string) []assocSucc {
	if t == nil || prev2 == "" || prev1 == "" {
		return nil
	}
	id1, ok1 := t.wordID[prev2]
	id2, ok2 := t.wordID[prev1]
	if !ok1 || !ok2 {
		return nil
	}
	return t.tri[(uint64(id1)<<32)|uint64(id2)]
}

func (t *AssocTable) BigramScore(prev, next string) uint16 {
	for _, item := range t.Bigrams(prev) {
		if item.Word == next {
			return item.Score
		}
	}
	return 0
}

func (t *AssocTable) TrigramScore(prev2, prev1, next string) uint16 {
	for _, item := range t.Trigrams(prev2, prev1) {
		if item.Word == next {
			return item.Score
		}
	}
	return 0
}

func LoadAssocRanker(path string) (*AssocRanker, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("assoc-rank: read %s: %w", path, err)
	}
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

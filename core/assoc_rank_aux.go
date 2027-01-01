package imecore

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"os"
	"unicode/utf8"
)

// An optional IMAX v1 file binds the IMAR feature version and exact model
// bytes to a bigram-only IMCA v2 payload. It cannot add a candidate. A word
// absent from this table always has auxiliary input zero.
const assocAuxHeaderSize = 12 + 2*sha256.Size

type assocAux struct {
	table      *AssocTable
	diagnostic string
}

func readAssocAux(path string, model []byte) assocAux {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return assocAux{}
	}
	if err != nil {
		return assocAux{diagnostic: err.Error()}
	}
	table, err := parseAssocAux(data, sha256.Sum256(model))
	if err != nil {
		return assocAux{diagnostic: err.Error()}
	}
	return assocAux{table: table}
}

func parseAssocAux(data []byte, model [sha256.Size]byte) (*AssocTable, error) {
	if len(data) < assocAuxHeaderSize || string(data[:4]) != "IMAX" ||
		binary.LittleEndian.Uint32(data[4:]) != 1 ||
		binary.LittleEndian.Uint32(data[8:]) != AssocFeatureVersion {
		return nil, errors.New("assoc-aux: unsupported layout")
	}
	if [sha256.Size]byte(data[12:44]) != model {
		return nil, errors.New("assoc-aux: wrong IMAR model")
	}
	payload := data[assocAuxHeaderSize:]
	if [sha256.Size]byte(data[44:assocAuxHeaderSize]) != sha256.Sum256(payload) {
		return nil, errors.New("assoc-aux: bad checksum")
	}
	t, err := ParseAssocTable(payload)
	if err != nil {
		return nil, err
	}
	if t.ver != imcaVersion2 || t.triKeyCount != 0 || t.triEdgeCnt != 0 {
		return nil, errors.New("assoc-aux: expected bigram-only IMCA v2")
	}
	// Require the word and edge order used by the binary searches below.
	last := ""
	for prev := 1; prev <= t.wordCount; prev++ {
		word, ok := t.wordByIDView(prev)
		if !ok || !utf8.ValidString(word) || word <= last {
			return nil, errors.New("assoc-aux: invalid word index")
		}
		last = word
		a := binary.LittleEndian.Uint32(t.biOffsets[prev*4:])
		b := binary.LittleEndian.Uint32(t.biOffsets[(prev+1)*4:])
		if prev == 1 && a != 0 || a > b || b > uint32(t.biCount) {
			return nil, errors.New("assoc-aux: invalid offsets")
		}
		var prevID uint32
		for j := a; j < b; j++ {
			entry := t.biEntries[int(j)*imcaEntrySize:]
			id := binary.LittleEndian.Uint32(entry)
			if id <= prevID || id > uint32(t.wordCount) || binary.LittleEndian.Uint16(entry[4:]) == 0 {
				return nil, errors.New("assoc-aux: invalid or unsorted edge")
			}
			prevID = id
		}
	}
	return t, nil
}

type auxRow struct {
	t       *AssocTable
	entries []byte
}

func (a assocAux) lookup(prev string) auxRow {
	if a.table == nil {
		return auxRow{}
	}
	id, ok := a.table.lookupWordID(prev)
	if !ok {
		return auxRow{}
	}
	values, lo, hi, ok := a.table.biRangeByID(id)
	if !ok {
		return auxRow{}
	}
	return auxRow{a.table, values[lo*imcaEntrySize : hi*imcaEntrySize]}
}

func (a auxRow) score(next string) float32 {
	lo, hi := 0, len(a.entries)/imcaEntrySize
	for lo < hi {
		mid := (lo + hi) / 2
		entry := a.entries[mid*imcaEntrySize:]
		word, _ := a.t.wordByIDView(int(binary.LittleEndian.Uint32(entry)))
		if word == next {
			return float32(binary.LittleEndian.Uint16(entry[4:])) / 65535
		}
		if word < next {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return 0
}

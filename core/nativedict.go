package imecore

// nativedict.go — imecore 原生开源词典格式（IMCD v1）加载器。
//
// 文件布局（小端序）：
//   Header (16B):
//     [0..3]   magic      = "IMCD"
//     [4..7]   version    = uint32(1)
//     [8..11]  sylCount   = uint32
//     [12..15] entryCount = uint32
//   Syllable Table (sylCount 项):
//     [len uint8][ascii bytes]
//   Entries (entryCount 项):
//     [wordLen uint8][utf8 bytes][nSyl uint8][sylID uint16 * nSyl][rawCost uint16][bigramID uint32]

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
)

const (
	nativeDictMagic     = "IMCD"
	nativeDictVersion   = 1
	nativeDictHeaderLen = 16
)

// LoadNativeDict 从 IMCD v1 二进制词典文件加载词条到 d（并向 bg 注册 bigramID）。
func LoadNativeDict(path string, d *Dict, bg *Bigram) (int, error) {
	if d == nil {
		return 0, errors.New("nativedict: nil Dict")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("nativedict: read %s: %w", path, err)
	}
	return ParseNativeDict(data, d, bg)
}

// ParseNativeDict 从内存字节流解析 IMCD v1 原生词典。
func ParseNativeDict(data []byte, d *Dict, bg *Bigram) (int, error) {
	if d == nil {
		return 0, errors.New("nativedict: nil Dict")
	}
	if len(data) < nativeDictHeaderLen {
		return 0, errors.New("nativedict: file too small")
	}
	if string(data[:4]) != nativeDictMagic {
		return 0, fmt.Errorf("nativedict: bad magic %q, want %q", data[:4], nativeDictMagic)
	}
	ver := binary.LittleEndian.Uint32(data[4:8])
	if ver != nativeDictVersion {
		return 0, fmt.Errorf("nativedict: unsupported version %d", ver)
	}
	sylCnt := int(binary.LittleEndian.Uint32(data[8:12]))
	entryCnt := int(binary.LittleEndian.Uint32(data[12:16]))
	if sylCnt <= 0 || sylCnt > 4096 || entryCnt < 0 {
		return 0, fmt.Errorf("nativedict: invalid header sylCount=%d entryCount=%d", sylCnt, entryCnt)
	}

	pos := nativeDictHeaderLen
	sylTable := make([]string, sylCnt)
	for i := 0; i < sylCnt; i++ {
		if pos >= len(data) {
			return 0, errors.New("nativedict: truncated syllable table")
		}
		slen := int(data[pos])
		pos++
		if slen == 0 || pos+slen > len(data) {
			return 0, errors.New("nativedict: invalid syllable entry")
		}
		sylTable[i] = internSyl(NormalizeSyllable(string(data[pos : pos+slen])))
		pos += slen
	}

	defer d.Finalize()
	loaded := 0
	sylBuf := make([]string, 0, 16)
	for i := 0; i < entryCnt; i++ {
		if pos >= len(data) {
			return loaded, fmt.Errorf("nativedict: truncated at entry %d", i)
		}
		wlen := int(data[pos])
		pos++
		if wlen == 0 || pos+wlen >= len(data) {
			return loaded, fmt.Errorf("nativedict: invalid word length at entry %d", i)
		}
		word := string(data[pos : pos+wlen])
		pos += wlen

		nSyl := int(data[pos])
		pos++
		need := nSyl*2 + 6
		if nSyl == 0 || nSyl > 32 || pos+need > len(data) {
			return loaded, fmt.Errorf("nativedict: invalid entry %d (nSyl=%d)", i, nSyl)
		}
		sylBuf = sylBuf[:0]
		valid := true
		for j := 0; j < nSyl; j++ {
			sid := int(binary.LittleEndian.Uint16(data[pos:]))
			pos += 2
			if sid >= sylCnt {
				return loaded, fmt.Errorf("nativedict: entry %d bad sylID %d", i, sid)
			}
			sy := sylTable[sid]
			if !sylSet[sy] {
				valid = false
			}
			sylBuf = append(sylBuf, sy)
		}
		rawCost := int(binary.LittleEndian.Uint16(data[pos:]))
		pos += 2
		bid := int(binary.LittleEndian.Uint32(data[pos:]))
		pos += 4

		if bg != nil && bid > 0 {
			if _, exists := bg.WordID(word); !exists {
				bg.SetWordID(word, bid)
			}
		}
		if valid {
			d.AddSysWord(word, sylBuf, rawCost, bid)
			loaded++
		}
	}
	return loaded, nil
}

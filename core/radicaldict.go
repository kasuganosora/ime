package imecore

// radicaldict.go — IMCR v1 零拷贝预索引 mmap 部件拆字、GB13000.1 笔顺与带调读音词典。

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"unsafe"
)

const (
	imcrMagic        = "IMCR"
	imcrVersionV1    = 1
	imcrHeaderSize   = 256
	imcrSectionCount = 12
	imcrMaxSylCount  = 512
	imcrNoSyl        = uint16(0xFFFF)

	secRadSylTable    = 0
	secRadCompTable   = 1
	secRadCharTable   = 2
	secRadToneBlob    = 3
	secRadStrokeBlob  = 4
	secRadStrokeIndex = 5
	secRadDecompTable = 6
	secRadCompStream  = 7
	secRadByOrdSyl    = 8
	secRadByBagSyl    = 9
	secRadByFirstSyl  = 10
	secRadByInit      = 11
)

type imcrSectionDesc struct {
	offset uint64
	length uint32
	count  uint32
}

// imcrComp (12 bytes, 4-byte aligned, 0 Go pointers)
type imcrComp struct {
	runeVal    uint32
	primarySyl uint16
	altSyl1    uint16
	altSyl2    uint16
	radTag     uint8
	flags      uint8 // bit 0 = isRawStroke, bits 1..7 = strokeLen
}

func (c *imcrComp) isRawStroke() bool { return c.flags&1 != 0 }
func (c *imcrComp) strokeLen() int    { return int(c.flags >> 1) }

// imcrChar (16 bytes, 4-byte aligned, 0 Go pointers)
type imcrChar struct {
	runeVal    uint32
	rawCost    uint16
	learnSylID uint16
	toneRef    uint32 // low 24 = toneOff, high 8 = toneLen
	strokeRef  uint32 // low 24 = strokeOff, bits 24..29 = strokeLen, bit 30 = in8105, bit 31 = isStrokeTarget
}

func (c *imcrChar) toneOff() uint32        { return c.toneRef & 0x00FFFFFF }
func (c *imcrChar) toneLen() uint32        { return c.toneRef >> 24 }
func (c *imcrChar) strokeOff() uint32      { return c.strokeRef & 0x00FFFFFF }
func (c *imcrChar) strokeLen() uint32      { return (c.strokeRef >> 24) & 0x3F }
func (c *imcrChar) in8105() bool           { return (c.strokeRef & (1 << 30)) != 0 }
func (c *imcrChar) isStrokeTarget() bool   { return (c.strokeRef & (1 << 31)) != 0 }

// imcrStrokeEntry (8 bytes, 4-byte aligned, 0 Go pointers)
type imcrStrokeEntry struct {
	w0      uint32 // low 24 = strokeOff, bits 24..30 = strokeLen, bit 31 = isVariant
	charIdx uint32
}

func (e *imcrStrokeEntry) strokeOff() uint32 { return e.w0 & 0x00FFFFFF }
func (e *imcrStrokeEntry) strokeLen() uint32 { return (e.w0 >> 24) & 0x7F }
func (e *imcrStrokeEntry) isVariant() bool   { return (e.w0 & 0x80000000) != 0 }

// imcrDecomp (8 bytes, 4-byte aligned, 0 Go pointers)
type imcrDecomp struct {
	w0      uint32 // low 20 = charIdx, bits 20..23 = compLen, bits 24..31 = penDiv10
	compOff uint32
}

func (d *imcrDecomp) charIdx() uint32  { return d.w0 & 0x000FFFFF }
func (d *imcrDecomp) compLen() uint32  { return (d.w0 >> 20) & 0x0F }
func (d *imcrDecomp) basePenalty() int { return int(d.w0>>24) * 10 }

// Compile-time struct layout assertions.
var (
	_ [12 - unsafe.Sizeof(imcrComp{})]byte
	_ [unsafe.Sizeof(imcrComp{}) - 12]byte
	_ [16 - unsafe.Sizeof(imcrChar{})]byte
	_ [unsafe.Sizeof(imcrChar{}) - 16]byte
	_ [8 - unsafe.Sizeof(imcrStrokeEntry{})]byte
	_ [unsafe.Sizeof(imcrStrokeEntry{}) - 8]byte
	_ [8 - unsafe.Sizeof(imcrDecomp{})]byte
	_ [unsafe.Sizeof(imcrDecomp{}) - 8]byte
)

// RadicalDict 保存零拷贝只读 mmap 映射的 IMCR v1 拆字、笔画与读音索引。
type RadicalDict struct {
	mu       sync.RWMutex
	mmapData []byte
	mapped   bool

	sylCount   int
	sylBlob    []byte
	sylOffsets [imcrMaxSylCount]uint16
	sylLengths [imcrMaxSylCount]uint8

	comps       []imcrComp
	chars       []imcrChar
	toneBlob    string
	strokeBlob  string
	strokeIndex []imcrStrokeEntry
	decomps     []imcrDecomp
	compStream  []uint16

	byOrdSyl   v2HashCSR
	byBagSyl   v2HashCSR
	fsOffsets  []uint32
	fsValues   []uint32
	byInitHash v2HashCSR
}

func imcrHeaderChecksum(hdr []byte) uint64 {
	var buf [48 + (imcrHeaderSize - 64)]byte
	copy(buf[0:48], hdr[0:48])
	copy(buf[48:], hdr[64:imcrHeaderSize])
	return fnv64aBytes(buf[:])
}

func fnv64aU16Slice(ids []uint16) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for _, sid := range ids {
		h ^= uint64(byte(sid))
		h *= prime64
		h ^= uint64(byte(sid >> 8))
		h *= prime64
	}
	return h
}

// LoadRadicalDict 通过零拷贝只读 mmap 加载 IMCR v1 词典（如 dicts/imecore_radical.bin）。
func LoadRadicalDict(path string) (*RadicalDict, error) {
	data, mapped, err := mmapReadOnly(path)
	if err != nil {
		return nil, fmt.Errorf("radicaldict: read %s: %w", path, err)
	}
	rd, err := parseRadicalDictV1(data, mapped)
	if err != nil {
		_ = munmapReadOnly(data, mapped)
		return nil, err
	}
	return rd, nil
}

// ParseRadicalDict 从内存字节切片解析并校验 IMCR v1 词典映像。
func ParseRadicalDict(data []byte) (*RadicalDict, error) {
	return parseRadicalDictV1(data, false)
}

func parseRadicalDictV1(data []byte, mapped bool) (*RadicalDict, error) {
	if len(data) < imcrHeaderSize {
		return nil, errors.New("radicaldict: file smaller than 256B header")
	}
	if string(data[:4]) != imcrMagic {
		return nil, fmt.Errorf("radicaldict: bad magic %q, want %q", data[:4], imcrMagic)
	}
	ver := binary.LittleEndian.Uint32(data[4:8])
	if ver != imcrVersionV1 {
		return nil, fmt.Errorf("radicaldict: unsupported version %d", ver)
	}
	hdrSize := binary.LittleEndian.Uint32(data[12:16])
	if hdrSize != imcrHeaderSize {
		return nil, fmt.Errorf("radicaldict: bad headerSize %d", hdrSize)
	}
	fileSize := binary.LittleEndian.Uint64(data[16:24])
	if fileSize != uint64(len(data)) {
		return nil, fmt.Errorf("radicaldict: fileSize mismatch header=%d actual=%d", fileSize, len(data))
	}
	secCnt := binary.LittleEndian.Uint32(data[44:48])
	if secCnt != imcrSectionCount {
		return nil, fmt.Errorf("radicaldict: bad sectionCount %d", secCnt)
	}
	wantSum := binary.LittleEndian.Uint64(data[48:56])
	if gotSum := imcrHeaderChecksum(data[:imcrHeaderSize]); gotSum != wantSum {
		return nil, fmt.Errorf("radicaldict: header checksum mismatch %x != %x", gotSum, wantSum)
	}

	sylCnt := int(binary.LittleEndian.Uint32(data[24:28]))
	compCnt := int(binary.LittleEndian.Uint32(data[28:32]))
	charCnt := int(binary.LittleEndian.Uint32(data[32:36]))
	decompCnt := int(binary.LittleEndian.Uint32(data[36:40]))
	strokeCnt := int(binary.LittleEndian.Uint32(data[40:44]))
	if sylCnt <= 0 || sylCnt > imcrMaxSylCount || compCnt < 0 || charCnt <= 0 || charCnt > (1<<20) ||
		decompCnt < 0 || strokeCnt < 0 {
		return nil, fmt.Errorf("radicaldict: invalid header counts syl=%d comp=%d char=%d decomp=%d stroke=%d",
			sylCnt, compCnt, charCnt, decompCnt, strokeCnt)
	}

	// Ensure 8-byte alignment for unsafe.Slice (handles unaligned test slices data[1:] under -race checkptr).
	if len(data) > 0 && uintptr(unsafe.Pointer(unsafe.SliceData(data)))&7 != 0 {
		aligned := make([]uint64, (len(data)+7)/8)
		b := unsafe.Slice((*byte)(unsafe.Pointer(&aligned[0])), len(data))
		copy(b, data)
		data = b
		mapped = false
	}

	var secs [imcrSectionCount]imcrSectionDesc
	for i := 0; i < imcrSectionCount; i++ {
		off := 64 + i*16
		s := imcrSectionDesc{
			offset: binary.LittleEndian.Uint64(data[off : off+8]),
			length: binary.LittleEndian.Uint32(data[off+8 : off+12]),
			count:  binary.LittleEndian.Uint32(data[off+12 : off+16]),
		}
		if s.length > 0 {
			if s.offset&7 != 0 || s.offset > uint64(len(data)) || uint64(s.length) > uint64(len(data))-s.offset {
				return nil, fmt.Errorf("radicaldict: invalid section %d bounds (off=%d len=%d)", i, s.offset, s.length)
			}
		}
		secs[i] = s
	}

	secBytes := func(id int) []byte {
		s := secs[id]
		if s.length == 0 {
			return nil
		}
		return data[s.offset : s.offset+uint64(s.length)]
	}
	decodeHashCSR := func(id int) (v2HashCSR, error) {
		if secs[id].length == 0 && secs[id].count == 0 {
			return v2HashCSR{}, nil
		}
		b := secBytes(id)
		if len(b) < 65537*4 {
			return v2HashCSR{}, fmt.Errorf("radicaldict: section %d smaller than HashCSR dir (%d)", id, len(b))
		}
		k64 := uint64(secs[id].count)
		if k64 > uint64(len(b)-65537*4)/6 {
			return v2HashCSR{}, fmt.Errorf("radicaldict: section %d truncated HashCSR (len=%d K=%d)", id, len(b), k64)
		}
		k := int(k64)
		hashLoBytes := k * 2
		u32Bytes := len(b) - hashLoBytes
		if u32Bytes&3 != 0 {
			return v2HashCSR{}, fmt.Errorf("radicaldict: section %d u32 region %d not 4B-aligned", id, u32Bytes)
		}
		u := unsafe.Slice((*uint32)(unsafe.Pointer(&b[0])), u32Bytes/4)
		dir := u[0:65537]
		if dir[0] != 0 || int(dir[65536]) != k {
			return v2HashCSR{}, fmt.Errorf("radicaldict: section %d corrupt dir endpoints", id)
		}
		var hashLo []uint16
		if k > 0 {
			hashLo = unsafe.Slice((*uint16)(unsafe.Pointer(&b[u32Bytes])), k)
		}
		return v2HashCSR{dir: dir, spans: u[65537 : 65537+k], values: u[65537+k:], hashLo: hashLo}, nil
	}

	rd := &RadicalDict{
		mmapData: data,
		mapped:   mapped,
		sylCount: sylCnt,
	}

	// [0] SylTable (1.8 KB, sorted ASCII syllables, zero Go pointers)
	sb := secBytes(secRadSylTable)
	if len(sb) == 0 || len(sb) > 65535 {
		return nil, errors.New("radicaldict: invalid SylTable byte length")
	}
	p := 0
	var prevSyl []byte
	for i := 0; i < sylCnt; i++ {
		if p >= len(sb) {
			return nil, errors.New("radicaldict: truncated SylTable")
		}
		slen := int(sb[p])
		p++
		if slen == 0 || slen > 16 || p+slen > len(sb) {
			return nil, errors.New("radicaldict: invalid syllable entry in SylTable")
		}
		cur := sb[p : p+slen]
		for _, ch := range cur {
			if ch < 'a' || ch > 'z' {
				return nil, errors.New("radicaldict: non-lowercase-ASCII syllable in SylTable")
			}
		}
		if prevSyl != nil && bytes.Compare(prevSyl, cur) >= 0 {
			return nil, errors.New("radicaldict: SylTable not strictly sorted")
		}
		rd.sylOffsets[i] = uint16(p)
		rd.sylLengths[i] = uint8(slen)
		prevSyl = cur
		p += slen
	}
	if p != len(sb) {
		return nil, errors.New("radicaldict: trailing bytes in SylTable")
	}
	rd.sylBlob = sb

	// [1] CompTable (demand-paged, bounds-checked on lookup)
	cb := secBytes(secRadCompTable)
	if uint64(len(cb)) != uint64(compCnt)*12 {
		return nil, fmt.Errorf("radicaldict: CompTable length %d != %d*12", len(cb), compCnt)
	}
	if compCnt > 0 {
		rd.comps = unsafe.Slice((*imcrComp)(unsafe.Pointer(&cb[0])), compCnt)
	}

	// [3] ToneBlob & [4] StrokeBlob (demand-paged)
	tb := secBytes(secRadToneBlob)
	if len(tb) > 0 {
		rd.toneBlob = unsafe.String(&tb[0], len(tb))
	}
	stb := secBytes(secRadStrokeBlob)
	if len(stb) > 0 {
		rd.strokeBlob = unsafe.String(&stb[0], len(stb))
	}

	// [2] CharTable (demand-paged)
	chb := secBytes(secRadCharTable)
	if uint64(len(chb)) != uint64(charCnt)*16 {
		return nil, fmt.Errorf("radicaldict: CharTable length %d != %d*16", len(chb), charCnt)
	}
	rd.chars = unsafe.Slice((*imcrChar)(unsafe.Pointer(&chb[0])), charCnt)

	// [5] StrokeIndex (demand-paged)
	sib := secBytes(secRadStrokeIndex)
	if uint64(len(sib)) != uint64(strokeCnt)*8 {
		return nil, fmt.Errorf("radicaldict: StrokeIndex length %d != %d*8", len(sib), strokeCnt)
	}
	if strokeCnt > 0 {
		rd.strokeIndex = unsafe.Slice((*imcrStrokeEntry)(unsafe.Pointer(&sib[0])), strokeCnt)
	}

	// [6] DecompTable & [7] CompStream (demand-paged)
	dcb := secBytes(secRadDecompTable)
	if uint64(len(dcb)) != uint64(decompCnt)*8 {
		return nil, fmt.Errorf("radicaldict: DecompTable length %d != %d*8", len(dcb), decompCnt)
	}
	csb := secBytes(secRadCompStream)
	if len(csb)&1 != 0 || uint64(len(csb)) != uint64(secs[secRadCompStream].count)*2 {
		return nil, errors.New("radicaldict: invalid CompStream byte length")
	}
	if len(csb) > 0 {
		rd.compStream = unsafe.Slice((*uint16)(unsafe.Pointer(&csb[0])), len(csb)/2)
	}
	if decompCnt > 0 {
		rd.decomps = unsafe.Slice((*imcrDecomp)(unsafe.Pointer(&dcb[0])), decompCnt)
	}

	// [8..11] CSR lookup indexes (O(1) endpoint check, bounds-checked on lookup)
	var err error
	if rd.byOrdSyl, err = decodeHashCSR(secRadByOrdSyl); err != nil {
		return nil, err
	}
	if rd.byBagSyl, err = decodeHashCSR(secRadByBagSyl); err != nil {
		return nil, err
	}
	if rd.byInitHash, err = decodeHashCSR(secRadByInit); err != nil {
		return nil, err
	}

	fsb := secBytes(secRadByFirstSyl)
	wantFsBytes := uint64(sylCnt+1+int(secs[secRadByFirstSyl].count)) * 4
	if uint64(len(fsb)) != wantFsBytes {
		return nil, fmt.Errorf("radicaldict: ByFirstSylCSR length %d != %d", len(fsb), wantFsBytes)
	}
	if len(fsb) > 0 {
		u := unsafe.Slice((*uint32)(unsafe.Pointer(&fsb[0])), len(fsb)/4)
		rd.fsOffsets = u[:sylCnt+1]
		rd.fsValues = u[sylCnt+1:]
		if rd.fsOffsets[0] != 0 || int(rd.fsOffsets[sylCnt]) != len(rd.fsValues) {
			return nil, errors.New("radicaldict: corrupt ByFirstSylCSR endpoints")
		}
	}

	return rd, nil
}

func nilHashCSR() v2HashCSR { return v2HashCSR{} }

// Close 释放底层只读 mmap 映射并清空所有切片头，可重复安全调用。
func (rd *RadicalDict) Close() error {
	if rd == nil {
		return nil
	}
	rd.mu.Lock()
	data := rd.mmapData
	mapped := rd.mapped
	rd.mmapData = nil
	rd.mapped = false
	rd.sylCount = 0
	rd.sylBlob = nil
	rd.comps = nil
	rd.chars = nil
	rd.toneBlob = ""
	rd.strokeBlob = ""
	rd.strokeIndex = nil
	rd.decomps = nil
	rd.compStream = nil
	rd.byOrdSyl = v2HashCSR{}
	rd.byBagSyl = v2HashCSR{}
	rd.fsOffsets = nil
	rd.fsValues = nil
	rd.byInitHash = v2HashCSR{}
	rd.mu.Unlock()
	return munmapReadOnly(data, mapped)
}

// CharCount 返回词典收录的目标汉字总数。
func (rd *RadicalDict) CharCount() int {
	if rd == nil {
		return 0
	}
	rd.mu.RLock()
	n := len(rd.chars)
	rd.mu.RUnlock()
	return n
}

func (rd *RadicalDict) sylString(id uint16) string {
	if int(id) >= rd.sylCount {
		return ""
	}
	off := int(rd.sylOffsets[id])
	n := int(rd.sylLengths[id])
	return unsafe.String(&rd.sylBlob[off], n)
}

func (rd *RadicalDict) lookupSylID(s string) (uint16, bool) {
	lo, hi := 0, rd.sylCount
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		ms := rd.sylString(uint16(mid))
		if ms < s {
			lo = mid + 1
		} else if ms > s {
			hi = mid
		} else {
			return uint16(mid), true
		}
	}
	return imcrNoSyl, false
}

func (rd *RadicalDict) hasSylWithPrefix(pref string) bool {
	if pref == "" {
		return false
	}
	lo, hi := 0, rd.sylCount
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if rd.sylString(uint16(mid)) < pref {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo < rd.sylCount {
		s := rd.sylString(uint16(lo))
		if len(s) > len(pref) && s[:len(pref)] == pref {
			return true
		}
	}
	if lo+1 < rd.sylCount {
		s := rd.sylString(uint16(lo+1))
		if len(s) > len(pref) && s[:len(pref)] == pref {
			return true
		}
	}
	return false
}

func (rd *RadicalDict) charTone(ch *imcrChar) string {
	n := uint64(ch.toneLen())
	if n == 0 {
		return rd.sylString(ch.learnSylID)
	}
	off := uint64(ch.toneOff())
	if off+n > uint64(len(rd.toneBlob)) {
		return rd.sylString(ch.learnSylID)
	}
	return rd.toneBlob[off : off+n]
}

func (rd *RadicalDict) charStroke(ch *imcrChar) string {
	n := uint64(ch.strokeLen())
	if n == 0 {
		return ""
	}
	off := uint64(ch.strokeOff())
	if off+n > uint64(len(rd.strokeBlob)) {
		return ""
	}
	return rd.strokeBlob[off : off+n]
}

func (rd *RadicalDict) strokeEntryString(se *imcrStrokeEntry) string {
	off := uint64(se.strokeOff())
	n := uint64(se.strokeLen())
	if n == 0 || off+n > uint64(len(rd.strokeBlob)) {
		return ""
	}
	return rd.strokeBlob[off : off+n]
}

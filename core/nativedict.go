package imecore

// nativedict.go — imecore 原生开源词典格式（IMCD v2 零拷贝预索引 mmap + IMCD v1 兼容加载器）与 Rime YAML 热叠加器。

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
	"unsafe"
)

const (
	nativeDictMagic     = "IMCD"
	nativeDictVersionV1 = 1
	nativeDictVersionV2 = 2
	nativeDictHeaderLen = 16

	imcdV2HeaderSize = 320 // 64B fixed header + 16 * 16B section table
	imcdV2MaxSecs    = 16

	secV2SylTable       = 0
	secV2WordBlob       = 1
	secV2SylIDs         = 2
	secV2Entries        = 3
	secV2BigramVocab    = 4
	secV2ByKey          = 5
	secV2ByWordBest     = 6
	secV2ByLastPrefix   = 7
	secV2BySylPrefix    = 8
	secV2ByInitials     = 9
	secV2ByInitialsPref = 10
	secV2TailInitials   = 11
	secV2PhrasePrefix   = 12
	imcdV2ActiveSecs    = 13
)

type imcdV2SectionDesc struct {
	offset uint64
	length uint32
	count  uint32
}

var (
	canonSylOnce      sync.Once
	canonSylRawBytes  []byte
	canonSylTable     []string
	canonSylSingle    [][1]string
	canonSylFirstByte []byte
	canonSylToID      map[string]uint16

	cachedV2SylMu     sync.Mutex
	cachedV2SylRaw    []byte
	cachedV2SylTable  []string
	cachedV2SylSingle [][1]string
	cachedV2SylFirst  []byte
	cachedV2SylToID   map[string]uint16
)

func initCanonSyllables() {
	canonSylOnce.Do(func() {
		sorted := make([]string, len(baseSyllables))
		copy(sorted, baseSyllables)
		slices.Sort(sorted)

		raw := make([]byte, 0, 2048)
		tbl := make([]string, len(sorted))
		sng := make([][1]string, len(sorted))
		fst := make([]byte, len(sorted))
		m := make(map[string]uint16, len(sorted))
		for i, s := range sorted {
			is := internSyl(s)
			tbl[i] = is
			sng[i][0] = is
			fst[i] = is[0]
			m[is] = uint16(i)
			raw = append(raw, byte(len(is)))
			raw = append(raw, is...)
		}
		canonSylRawBytes = raw
		canonSylTable = tbl
		canonSylSingle = sng
		canonSylFirstByte = fst
		canonSylToID = m
	})
}

func loadOrShareV2SylTable(sb []byte, sylCnt int) ([]string, [][1]string, []byte, map[string]uint16, error) {
	if sylCnt == len(canonSylTable) && bytes.Equal(sb, canonSylRawBytes) {
		return canonSylTable, canonSylSingle, canonSylFirstByte, canonSylToID, nil
	}
	cachedV2SylMu.Lock()
	if sylCnt == len(cachedV2SylTable) && len(sb) > 0 && bytes.Equal(sb, cachedV2SylRaw) {
		tbl, sng, fst, m := cachedV2SylTable, cachedV2SylSingle, cachedV2SylFirst, cachedV2SylToID
		cachedV2SylMu.Unlock()
		return tbl, sng, fst, m, nil
	}
	cachedV2SylMu.Unlock()

	sylTable := make([]string, sylCnt)
	sylSingle := make([][1]string, sylCnt)
	sylFirst := make([]byte, sylCnt)
	sylToID := make(map[string]uint16, sylCnt)
	p := 0
	for i := 0; i < sylCnt; i++ {
		if p >= len(sb) {
			return nil, nil, nil, nil, errors.New("nativedict v2: truncated syllable table")
		}
		slen := int(sb[p])
		p++
		if slen == 0 || p+slen > len(sb) {
			return nil, nil, nil, nil, errors.New("nativedict v2: invalid syllable entry")
		}
		sy := NormalizeSyllable(string(sb[p : p+slen]))
		if ortho := orthographicUmlautOf(sy); ortho != "" && !sylSet[sy] {
			sy = ortho
		}
		sy = internSyl(sy)
		if !sylSet[sy] {
			return nil, nil, nil, nil, fmt.Errorf("nativedict v2: invalid syllable %q", sy)
		}
		sylTable[i] = sy
		sylSingle[i][0] = sy
		sylFirst[i] = sy[0]
		sylToID[sy] = uint16(i)
		p += slen
	}
	if p != len(sb) {
		return nil, nil, nil, nil, errors.New("nativedict v2: trailing bytes in syllable table")
	}
	if sylCnt >= 256 {
		cachedV2SylMu.Lock()
		cachedV2SylRaw = append([]byte(nil), sb...)
		cachedV2SylTable = sylTable
		cachedV2SylSingle = sylSingle
		cachedV2SylFirst = sylFirst
		cachedV2SylToID = sylToID
		cachedV2SylMu.Unlock()
	}
	return sylTable, sylSingle, sylFirst, sylToID, nil
}

func fnv64aBytes(b []byte) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for i := 0; i < len(b); i++ {
		h ^= uint64(b[i])
		h *= prime64
	}
	return h
}

func imcdV2HeaderChecksum(hdr []byte) uint64 {
	var buf [48 + 256]byte
	copy(buf[0:48], hdr[0:48])
	copy(buf[48:], hdr[64:320])
	return fnv64aBytes(buf[:])
}

type keyedCompact struct {
	keyHash uint64
	entry   compactEntry
}

// LoadNativeDict 从 IMCD v2（零拷贝 mmap）或 IMCD v1 二进制词典文件加载词条到 d。
func LoadNativeDict(path string, d *Dict, bg *Bigram) (int, error) {
	return loadNativeDictOpts(path, d, bg, true)
}

func loadNativeDictOpts(path string, d *Dict, bg *Bigram, finalize bool) (int, error) {
	if d == nil {
		return 0, errors.New("nativedict: nil Dict")
	}
	data, mapped, err := mmapReadOnly(path)
	if err != nil {
		return 0, fmt.Errorf("nativedict: read %s: %w", path, err)
	}
	if len(data) < nativeDictHeaderLen {
		_ = munmapReadOnly(data, mapped)
		return 0, errors.New("nativedict: file too small")
	}
	if string(data[:4]) != nativeDictMagic {
		_ = munmapReadOnly(data, mapped)
		return 0, fmt.Errorf("nativedict: bad magic %q, want %q", data[:4], nativeDictMagic)
	}
	ver := binary.LittleEndian.Uint32(data[4:8])
	switch ver {
	case nativeDictVersionV2:
		if d.hasBaseDict() {
			defer munmapReadOnly(data, mapped)
			return overlayNativeDictV2(data, d, bg, finalize)
		}
		n, err := parseNativeDictV2(data, mapped, d, bg, finalize)
		if err != nil {
			_ = munmapReadOnly(data, mapped)
			return 0, err
		}
		return n, nil
	case nativeDictVersionV1:
		defer munmapReadOnly(data, mapped)
		return parseNativeDictV1(data, d, bg, finalize)
	default:
		_ = munmapReadOnly(data, mapped)
		return 0, fmt.Errorf("nativedict: unsupported version %d", ver)
	}
}

// ParseNativeDict 从内存字节流解析 IMCD v2 或 IMCD v1 原生词典。
func ParseNativeDict(data []byte, d *Dict, bg *Bigram) (int, error) {
	return parseNativeDictOpts(data, d, bg, true)
}

func parseNativeDictOpts(data []byte, d *Dict, bg *Bigram, finalize bool) (int, error) {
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
	switch ver {
	case nativeDictVersionV2:
		if d.hasBaseDict() {
			return overlayNativeDictV2(data, d, bg, finalize)
		}
		return parseNativeDictV2(data, false, d, bg, finalize)
	case nativeDictVersionV1:
		return parseNativeDictV1(data, d, bg, finalize)
	default:
		return 0, fmt.Errorf("nativedict: unsupported version %d", ver)
	}
}

// parseNativeDictV2 零拷贝解析并校验 IMCD v2 预索引词典映像。
func parseNativeDictV2(data []byte, mapped bool, d *Dict, bg *Bigram, finalize bool) (int, error) {
	if len(data) < imcdV2HeaderSize {
		return 0, errors.New("nativedict v2: file smaller than 320B header")
	}
	hdrSize := binary.LittleEndian.Uint32(data[12:16])
	if hdrSize != imcdV2HeaderSize {
		return 0, fmt.Errorf("nativedict v2: bad headerSize %d", hdrSize)
	}
	fileSize := binary.LittleEndian.Uint64(data[16:24])
	if fileSize != uint64(len(data)) {
		return 0, fmt.Errorf("nativedict v2: fileSize mismatch header=%d actual=%d", fileSize, len(data))
	}
	wantSum := binary.LittleEndian.Uint64(data[48:56])
	if gotSum := imcdV2HeaderChecksum(data[:imcdV2HeaderSize]); gotSum != wantSum {
		return 0, fmt.Errorf("nativedict v2: header checksum mismatch %x != %x", gotSum, wantSum)
	}

	sylCnt := int(binary.LittleEndian.Uint32(data[24:28]))
	entryCnt := int(binary.LittleEndian.Uint32(data[28:32]))
	uniqWordCnt := int(binary.LittleEndian.Uint32(data[32:36]))
	maxSyl := int(binary.LittleEndian.Uint32(data[36:40]))
	maxBid := int(binary.LittleEndian.Uint32(data[40:44]))
	if sylCnt <= 0 || sylCnt > 4096 || entryCnt < 0 || uint64(entryCnt)*12 > uint64(len(data)) ||
		uniqWordCnt < 0 || (entryCnt == 0 && uniqWordCnt != 0) || (entryCnt > 0 && (uniqWordCnt <= 0 || uniqWordCnt > entryCnt)) ||
		maxSyl < 0 || maxSyl > 32 || (entryCnt > 0 && maxSyl == 0) || maxBid < 0 {
		return 0, fmt.Errorf("nativedict v2: invalid header counts syl=%d entries=%d words=%d maxSyl=%d", sylCnt, entryCnt, uniqWordCnt, maxSyl)
	}

	// 保证基地址 8 字节对齐（mmap 与 os.ReadFile 天然满足；仅在测试传入未对齐子切片 data[1:] 时触发一次对齐拷贝以通过 -race checkptr）
	if len(data) > 0 && uintptr(unsafe.Pointer(unsafe.SliceData(data)))&7 != 0 {
		aligned := make([]uint64, (len(data)+7)/8)
		b := unsafe.Slice((*byte)(unsafe.Pointer(&aligned[0])), len(data))
		copy(b, data)
		data = b
		mapped = false
	}

	var secs [imcdV2MaxSecs]imcdV2SectionDesc
	for i := 0; i < imcdV2MaxSecs; i++ {
		off := 64 + i*16
		s := imcdV2SectionDesc{
			offset: binary.LittleEndian.Uint64(data[off : off+8]),
			length: binary.LittleEndian.Uint32(data[off+8 : off+12]),
			count:  binary.LittleEndian.Uint32(data[off+12 : off+16]),
		}
		if s.length > 0 {
			if s.offset&7 != 0 || s.offset > uint64(len(data)) || uint64(s.length) > uint64(len(data))-s.offset {
				return 0, fmt.Errorf("nativedict v2: invalid section %d bounds (off=%d len=%d)", i, s.offset, s.length)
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
	secU32 := func(id int) ([]uint32, error) {
		b := secBytes(id)
		if len(b)&3 != 0 {
			return nil, fmt.Errorf("nativedict v2: section %d length %d not uint32-aligned", id, len(b))
		}
		if len(b) == 0 {
			return nil, nil
		}
		return unsafe.Slice((*uint32)(unsafe.Pointer(&b[0])), len(b)/4), nil
	}
	decodeHashCSR := func(id int) (v2HashCSR, error) {
		if secs[id].length == 0 && secs[id].count == 0 {
			return v2HashCSR{}, nil
		}
		b := secBytes(id)
		if len(b) < 65537*4 {
			return v2HashCSR{}, fmt.Errorf("nativedict v2: section %d smaller than HashCSR dir (%d)", id, len(b))
		}
		K64 := uint64(secs[id].count)
		if K64 > uint64(len(b)-65537*4)/6 {
			return v2HashCSR{}, fmt.Errorf("nativedict v2: section %d truncated HashCSR (len=%d K=%d)", id, len(b), K64)
		}
		K := int(K64)
		hashLoBytes := K * 2
		u32Bytes := len(b) - hashLoBytes
		if u32Bytes&3 != 0 {
			return v2HashCSR{}, fmt.Errorf("nativedict v2: section %d u32 region %d not 4B-aligned", id, u32Bytes)
		}
		u := unsafe.Slice((*uint32)(unsafe.Pointer(&b[0])), u32Bytes/4)
		dir := u[0:65537]
		if dir[0] != 0 || int(dir[65536]) != K {
			return v2HashCSR{}, fmt.Errorf("nativedict v2: section %d corrupt dir endpoints (%d..%d != %d)", id, dir[0], dir[65536], K)
		}
		var hashLo []uint16
		if K > 0 {
			hashLo = unsafe.Slice((*uint16)(unsafe.Pointer(&b[u32Bytes])), K)
		}
		return v2HashCSR{
			dir:    dir,
			spans:  u[65537 : 65537+K],
			values: u[65537+K:],
			hashLo: hashLo,
		}, nil
	}

	// 0. Syllable table（与上次加载字节一致时直接共享只读音节表，0 B 分配）
	initCanonSyllables()
	sb := secBytes(secV2SylTable)
	sylTable, sylSingle, sylFirst, sylToID, err := loadOrShareV2SylTable(sb, sylCnt)
	if err != nil {
		return 0, err
	}

	// 1. WordBlob
	wb := secBytes(secV2WordBlob)
	if entryCnt > 0 && len(wb) == 0 {
		return 0, errors.New("nativedict v2: empty WordBlob with non-zero entries")
	}
	var wordBlob string
	if len(wb) > 0 {
		wordBlob = unsafe.String(&wb[0], len(wb))
	}

	// 2. SylIDs (byte-packed 0..253=1B, 254..508=2B, >=509=3B)
	v2SylBytes := secBytes(secV2SylIDs)

	// 3. Entries (12B * entryCnt)
	eb := secBytes(secV2Entries)
	if uint64(len(eb)) != uint64(entryCnt)*12 {
		return 0, fmt.Errorf("nativedict v2: entries byte length %d != %d*12", len(eb), entryCnt)
	}
	var entries []v2Entry
	if entryCnt > 0 {
		entries = unsafe.Slice((*v2Entry)(unsafe.Pointer(&eb[0])), entryCnt)
	}

	// 4. BigramVocab
	biVocab, err := secU32(secV2BigramVocab)
	if err != nil {
		return 0, err
	}
	if len(biVocab) > 0 && len(biVocab) != maxBid+1 {
		return 0, fmt.Errorf("nativedict v2: SecBigramVocab len %d != maxBigramID+1 (%d)", len(biVocab), maxBid+1)
	}

	// 5. ByKey ([65537]uint32 into entries)
	var keyDir []uint32
	if entryCnt > 0 || secs[secV2ByKey].length > 0 {
		keyDir, err = secU32(secV2ByKey)
		if err != nil {
			return 0, err
		}
		if len(keyDir) != 65537 || keyDir[0] != 0 || int(keyDir[65536]) != entryCnt {
			return 0, errors.New("nativedict v2: invalid SecByKey directory")
		}
	}

	// 6. ByWordBest (dir[65537] + wordBestIdx[uniqWordCnt])
	var wordDir, wordBestIdx []uint32
	if uniqWordCnt > 0 || secs[secV2ByWordBest].length > 0 {
		wbU32, err := secU32(secV2ByWordBest)
		if err != nil {
			return 0, err
		}
		if len(wbU32) != 65537+uniqWordCnt || wbU32[0] != 0 || int(wbU32[65536]) != uniqWordCnt {
			return 0, errors.New("nativedict v2: invalid SecByWordBest directory")
		}
		wordDir = wbU32[:65537]
		wordBestIdx = wbU32[65537:]
	}

	// 7..12. HashCSR lookup sections
	byLP, err := decodeHashCSR(secV2ByLastPrefix)
	if err != nil {
		return 0, err
	}
	bySP, err := decodeHashCSR(secV2BySylPrefix)
	if err != nil {
		return 0, err
	}
	byIE, err := decodeHashCSR(secV2ByInitials)
	if err != nil {
		return 0, err
	}
	byIP, err := decodeHashCSR(secV2ByInitialsPref)
	if err != nil {
		return 0, err
	}
	byTI, err := decodeHashCSR(secV2TailInitials)
	if err != nil {
		return 0, err
	}
	byPP, err := decodeHashCSR(secV2PhrasePrefix)
	if err != nil {
		return 0, err
	}

	tmp := Dict{
		hasV2:          true,
		wordBlob:       wordBlob,
		sylTable:       sylTable,
		sylSingle:      sylSingle,
		sylFirstByte:   sylFirst,
		sylToID:        sylToID,
		v2SylBytes:     v2SylBytes,
		v2Entries:      entries,
		v2BigramVocab:  biVocab,
		v2KeyDir:       keyDir,
		v2WordDir:      wordDir,
		v2WordBestIdx:  wordBestIdx,
		v2LastPrefix:   byLP,
		v2SylPrefix:    bySP,
		v2Initials:     byIE,
		v2InitialsPref: byIP,
		v2TailInitials: byTI,
		v2PhrasePrefix: byPP,
		maxSyl:         maxSyl,
	}

	// 对内存切片调用（ParseNativeDict）或 <= 4 MiB 的小型词典文件（含 8 组 256 KiB 目录表的最小 IMCD v2 约 2.1 MiB）
	// 执行完整内部偏移与 CSR 边界校验；对生产级 ~90 MiB 只读 mmap 文件保持 O(1) 零页故障启动，由查询侧 O(1) 边界守卫兜底。
	if !mapped || len(data) <= 4<<20 {
		if err := validateV2Payload(&tmp); err != nil {
			return 0, err
		}
	}

	if bg != nil && !bigramHasStaticVocab(bg) {
		for bid := 1; bid < len(biVocab); bid++ {
			cIdx := biVocab[bid]
			if cIdx == 0xFFFFFFFF {
				continue
			}
			if int(cIdx) >= len(entries) {
				return 0, fmt.Errorf("nativedict v2: SecBigramVocab[%d]=%d >= entryCount %d", bid, cIdx, len(entries))
			}
			w, ok := tmp.v2WordChecked(cIdx)
			if !ok {
				return 0, fmt.Errorf("nativedict v2: SecBigramVocab[%d] entry %d word bounds out of range", bid, cIdx)
			}
			if _, exists := bg.WordID(w); !exists {
				bg.SetWordID(w, bid)
			}
		}
	}

	d.mmapData = data
	d.mmapOwned = mapped
	d.hasV2 = true
	d.wordBlob = wordBlob
	d.sylTable = sylTable
	d.sylSingle = sylSingle
	d.sylFirstByte = sylFirst
	d.sylToID = sylToID
	d.v2SylBytes = v2SylBytes
	d.v2Entries = entries
	d.v2BigramVocab = biVocab
	d.v2KeyDir = keyDir
	d.v2WordDir = wordDir
	d.v2WordBestIdx = wordBestIdx
	d.v2LastPrefix = byLP
	d.v2SylPrefix = bySP
	d.v2Initials = byIE
	d.v2InitialsPref = byIP
	d.v2TailInitials = byTI
	d.v2PhrasePrefix = byPP
	d.hasSys = entryCnt > 0
	if maxSyl > d.maxSyl {
		d.maxSyl = maxSyl
	}
	d.nEntry += entryCnt

	if finalize {
		d.Finalize()
	}
	return entryCnt, nil
}

func validateV2HashCSR(secName string, c *v2HashCSR, entryCnt uint32) error {
	if len(c.dir) == 0 {
		if len(c.spans) != 0 || len(c.hashLo) != 0 {
			return fmt.Errorf("nativedict v2: %s empty dir with non-empty spans", secName)
		}
		return nil
	}
	if len(c.dir) != 65537 || len(c.spans) != len(c.hashLo) || int(c.dir[65536]) != len(c.spans) {
		return fmt.Errorf("nativedict v2: %s invalid CSR header lengths", secName)
	}
	for b := 0; b < 65536; b++ {
		if c.dir[b] > c.dir[b+1] {
			return fmt.Errorf("nativedict v2: %s non-monotonic dir at bucket %d (%d > %d)", secName, b, c.dir[b], c.dir[b+1])
		}
	}
	valLen := uint64(len(c.values))
	for i, sp := range c.spans {
		if sp&0x80000000 != 0 {
			if (sp & 0x7FFFFFFF) >= entryCnt {
				return fmt.Errorf("nativedict v2: %s span[%d] inline entryIdx %d >= %d", secName, i, sp&0x7FFFFFFF, entryCnt)
			}
			continue
		}
		start := uint64(sp & 0x003FFFFF)
		cnt := uint64((sp >> 22) & 0x1FF)
		var slice []uint32
		if cnt == 0 {
			if start >= valLen {
				return fmt.Errorf("nativedict v2: %s span[%d] escape start %d >= %d", secName, i, start, valLen)
			}
			n := uint64(c.values[start])
			end := start + 1 + n
			if end > valLen {
				return fmt.Errorf("nativedict v2: %s span[%d] escape range %d..%d > %d", secName, i, start+1, end, valLen)
			}
			slice = c.values[start+1 : end]
		} else {
			end := start + cnt
			if end > valLen {
				return fmt.Errorf("nativedict v2: %s span[%d] range %d..%d > %d", secName, i, start, end, valLen)
			}
			slice = c.values[start:end]
		}
		for _, idx := range slice {
			if idx >= entryCnt {
				return fmt.Errorf("nativedict v2: %s value entryIdx %d >= %d", secName, idx, entryCnt)
			}
		}
	}
	return nil
}

func validateV2Payload(d *Dict) error {
	entryCnt := uint32(len(d.v2Entries))
	if len(d.v2KeyDir) > 0 {
		for b := 0; b < 65536; b++ {
			if d.v2KeyDir[b] > d.v2KeyDir[b+1] {
				return fmt.Errorf("nativedict v2: SecByKey non-monotonic dir at bucket %d", b)
			}
		}
	}
	if len(d.v2WordDir) > 0 {
		for b := 0; b < 65536; b++ {
			if d.v2WordDir[b] > d.v2WordDir[b+1] {
				return fmt.Errorf("nativedict v2: SecByWordBest non-monotonic dir at bucket %d", b)
			}
		}
	}
	for i, cIdx := range d.v2WordBestIdx {
		if cIdx >= entryCnt {
			return fmt.Errorf("nativedict v2: SecByWordBest[%d]=%d >= entryCount %d", i, cIdx, entryCnt)
		}
	}
	for bid := 1; bid < len(d.v2BigramVocab); bid++ {
		cIdx := d.v2BigramVocab[bid]
		if cIdx != 0xFFFFFFFF && cIdx >= entryCnt {
			return fmt.Errorf("nativedict v2: SecBigramVocab[%d]=%d >= entryCount %d", bid, cIdx, entryCnt)
		}
	}
	maxSylID := len(d.sylTable)
	for i := range d.v2Entries {
		if _, ok := d.v2WordChecked(uint32(i)); !ok {
			return fmt.Errorf("nativedict v2: entry %d word offset/len out of WordBlob bounds", i)
		}
		e := &d.v2Entries[i]
		n := e.sylLen()
		if d.maxSyl > 0 && n > d.maxSyl {
			return fmt.Errorf("nativedict v2: entry %d sylLen %d > maxSyl %d", i, n, d.maxSyl)
		}
		if n == 1 {
			if int(e.sylOff()) >= maxSylID {
				return fmt.Errorf("nativedict v2: entry %d sylID %d >= %d", i, e.sylOff(), maxSylID)
			}
		} else {
			pos := int(e.sylOff())
			for j := 0; j < n; j++ {
				var ok bool
				_, pos, ok = decodeV2SylIDChecked(d.v2SylBytes, pos, maxSylID)
				if !ok {
					return fmt.Errorf("nativedict v2: entry %d packed sylID[%d] out of bounds", i, j)
				}
			}
		}
	}
	for _, item := range []struct {
		name string
		csr  *v2HashCSR
	}{
		{"SecByLastPrefix", &d.v2LastPrefix},
		{"SecBySylPrefix", &d.v2SylPrefix},
		{"SecByInitials", &d.v2Initials},
		{"SecByInitialsPref", &d.v2InitialsPref},
		{"SecTailInitials", &d.v2TailInitials},
		{"SecPhrasePrefix", &d.v2PhrasePrefix},
	} {
		if err := validateV2HashCSR(item.name, item.csr, entryCnt); err != nil {
			return err
		}
	}
	return nil
}

// overlayNativeDictV2 在已有主表的 Dict 上增量叠加第二份 IMCD v2 词典。
func overlayNativeDictV2(data []byte, d *Dict, bg *Bigram, finalize bool) (int, error) {
	var tmp Dict
	if _, err := parseNativeDictV2(data, false, &tmp, bg, false); err != nil {
		return 0, err
	}
	if finalize {
		defer d.Finalize()
	}
	for i := range tmp.v2Entries {
		ent, ok := tmp.materializeV2Checked(uint32(i), nil)
		if !ok {
			return i, fmt.Errorf("nativedict v2: corrupt overlay entry %d", i)
		}
		d.AddSysWord(ent.Word, ent.Syls, int(tmp.v2Entries[i].rawCost()), ent.BigramID)
	}
	return len(tmp.v2Entries), nil
}

func fnv64aSylIDs(sylTable []string, data []byte, nSyl int) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for j := 0; j < nSyl; j++ {
		if j > 0 {
			h ^= uint64(' ')
			h *= prime64
		}
		sid := int(binary.LittleEndian.Uint16(data[j*2:]))
		s := sylTable[sid]
		for k := 0; k < len(s); k++ {
			h ^= uint64(s[k])
			h *= prime64
		}
	}
	return h
}

func parseNativeDictV1(data []byte, d *Dict, bg *Bigram, finalize bool) (int, error) {
	sylCnt := int(binary.LittleEndian.Uint32(data[8:12]))
	entryCnt := int(binary.LittleEndian.Uint32(data[12:16]))
	if sylCnt <= 0 || sylCnt > 4096 || entryCnt < 0 {
		return 0, fmt.Errorf("nativedict: invalid header sylCount=%d entryCount=%d", sylCnt, entryCnt)
	}

	pos := nativeDictHeaderLen
	sylTable := make([]string, sylCnt)
	sylSingle := make([][1]string, sylCnt)
	sylFirst := make([]byte, sylCnt)
	sylValid := make([]bool, sylCnt)
	for i := 0; i < sylCnt; i++ {
		if pos >= len(data) {
			return 0, errors.New("nativedict: truncated syllable table")
		}
		slen := int(data[pos])
		pos++
		if slen == 0 || pos+slen > len(data) {
			return 0, errors.New("nativedict: invalid syllable entry")
		}
		sy := NormalizeSyllable(string(data[pos : pos+slen]))
		if ortho := orthographicUmlautOf(sy); ortho != "" && !sylSet[sy] {
			sy = ortho
		}
		sy = internSyl(sy)
		sylTable[i] = sy
		sylSingle[i][0] = sy
		if len(sy) > 0 {
			sylFirst[i] = sy[0]
		}
		sylValid[i] = sylSet[sy]
		pos += slen
	}
	entriesStart := pos
	bgStatic := bigramHasStaticVocab(bg)

	// 若同一 Dict 已经加载过一套主表，退回增量覆盖层插入以保持语义兼容。
	if d.hasBaseDict() {
		if finalize {
			defer d.Finalize()
		}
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
				if !sylValid[sid] {
					valid = false
				}
				sylBuf = append(sylBuf, sylTable[sid])
			}
			rawCost := int(binary.LittleEndian.Uint16(data[pos:]))
			pos += 2
			bid := int(binary.LittleEndian.Uint32(data[pos:]))
			pos += 4
			if bg != nil && !bgStatic && bid > 0 {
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

	// Pass 1: 完整校验并精确统计单块 Arena 尺寸
	var (
		validEntries   int
		totalWordBytes int
		totalSylIDs    int
		hotEntries     int
		hotSylSlots    int
		maxSyl         = d.maxSyl
	)
	for i := 0; i < entryCnt; i++ {
		if pos >= len(data) {
			return 0, fmt.Errorf("nativedict: truncated at entry %d", i)
		}
		wlen := int(data[pos])
		pos++
		if wlen == 0 || pos+wlen >= len(data) {
			return 0, fmt.Errorf("nativedict: invalid word length at entry %d", i)
		}
		wStart := pos
		pos += wlen

		nSyl := int(data[pos])
		pos++
		need := nSyl*2 + 6
		if nSyl == 0 || nSyl > 32 || pos+need > len(data) {
			return 0, fmt.Errorf("nativedict: invalid entry %d (nSyl=%d)", i, nSyl)
		}
		valid := true
		for j := 0; j < nSyl; j++ {
			sid := int(binary.LittleEndian.Uint16(data[pos+j*2:]))
			if sid >= sylCnt {
				return 0, fmt.Errorf("nativedict: entry %d bad sylID %d", i, sid)
			}
			if !sylValid[sid] {
				valid = false
			}
		}
		rawCost := int(binary.LittleEndian.Uint16(data[pos+nSyl*2:]))
		if rawCost <= 0 {
			rawCost = 2046
		}
		bid := int(binary.LittleEndian.Uint32(data[pos+nSyl*2+2:]))
		pos += need

		if !valid && bg != nil && !bgStatic && bid > 0 {
			word := string(data[wStart : wStart+wlen])
			if _, exists := bg.WordID(word); !exists {
				bg.SetWordID(word, bid)
			}
		}
		if valid {
			validEntries++
			totalWordBytes += wlen
			totalSylIDs += nSyl
			if rawCost <= maxIndexRawCost {
				hotEntries++
				hotSylSlots += nSyl
			}
			if nSyl > maxSyl {
				maxSyl = nSyl
			}
		}
	}

	if validEntries == 0 {
		if finalize {
			d.Finalize()
		}
		return 0, nil
	}

	// Pass 2: 一次性分配紧凑无指针主表与单块音节/词面池
	wordBuf := make([]byte, totalWordBytes)
	sylIDs := make([]uint16, totalSylIDs)
	hotSylArena := make([]string, hotSylSlots)
	raw := make([]keyedCompact, 0, validEntries)

	var (
		wCursor   uint32
		sCursor   uint32
		hotCursor int32
	)
	pos = entriesStart
	for i := 0; i < entryCnt; i++ {
		wlen := int(data[pos])
		pos++
		wBytes := data[pos : pos+wlen]
		pos += wlen

		nSyl := int(data[pos])
		pos++
		sBytes := data[pos : pos+nSyl*2]
		rawCost := int(binary.LittleEndian.Uint16(data[pos+nSyl*2:]))
		if rawCost <= 0 {
			rawCost = 2046
		}
		bid := binary.LittleEndian.Uint32(data[pos+nSyl*2+2:])
		pos += nSyl*2 + 6

		valid := true
		for j := 0; j < nSyl; j++ {
			sid := int(binary.LittleEndian.Uint16(sBytes[j*2:]))
			if !sylValid[sid] {
				valid = false
				break
			}
		}
		if !valid {
			continue
		}

		wOff := wCursor
		copy(wordBuf[wOff:], wBytes)
		wCursor += uint32(wlen)

		sOff := sCursor
		hOff := int32(-1)
		if rawCost <= maxIndexRawCost {
			hOff = hotCursor
			hotCursor += int32(nSyl)
		}
		for j := 0; j < nSyl; j++ {
			sid := binary.LittleEndian.Uint16(sBytes[j*2:])
			sylIDs[sCursor] = sid
			sCursor++
			if hOff >= 0 {
				hotSylArena[int(hOff)+j] = sylTable[sid]
			}
		}

		kh := fnv64aSylIDs(sylTable, sBytes, nSyl)
		raw = append(raw, keyedCompact{
			keyHash: kh,
			entry: compactEntry{
				wordOff:  wOff,
				sylOff:   sOff,
				hotOff:   hOff,
				bigramID: bid,
				rawCost:  uint16(rawCost),
				wordLen:  uint8(wlen),
				sylLen:   uint8(nSyl),
			},
		})
	}

	wordBlob := string(wordBuf)
	if bg != nil && !bgStatic {
		for i := range raw {
			bid := int(raw[i].entry.bigramID)
			if bid > 0 {
				c := &raw[i].entry
				w := wordBlob[c.wordOff : c.wordOff+uint32(c.wordLen)]
				if _, exists := bg.WordID(w); !exists {
					bg.SetWordID(w, bid)
				}
			}
		}
	}

	if len(raw) > 8192 {
		var bCounts [256]int
		for i := range raw {
			bCounts[raw[i].keyHash>>56]++
		}
		var bStarts [257]int
		for b := 0; b < 256; b++ {
			bStarts[b+1] = bStarts[b] + bCounts[b]
		}
		bWrite := bStarts
		part := make([]keyedCompact, len(raw))
		for i := range raw {
			b := raw[i].keyHash >> 56
			part[bWrite[b]] = raw[i]
			bWrite[b]++
		}
		raw = part

		workers := min(runtime.GOMAXPROCS(0), 16)
		if workers < 1 {
			workers = 1
		}
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(wid int) {
				defer wg.Done()
				for b := wid; b < 256; b += workers {
					sub := raw[bStarts[b]:bStarts[b+1]]
					if len(sub) > 1 {
						slices.SortFunc(sub, func(x, y keyedCompact) int {
							if x.keyHash != y.keyHash {
								return cmp.Compare(x.keyHash, y.keyHash)
							}
							if x.entry.rawCost != y.entry.rawCost {
								return cmp.Compare(x.entry.rawCost, y.entry.rawCost)
							}
							wa := wordBlob[x.entry.wordOff : x.entry.wordOff+uint32(x.entry.wordLen)]
							wb := wordBlob[y.entry.wordOff : y.entry.wordOff+uint32(y.entry.wordLen)]
							return cmp.Compare(wa, wb)
						})
					}
				}
			}(w)
		}
		wg.Wait()
	} else {
		slices.SortFunc(raw, func(a, b keyedCompact) int {
			if a.keyHash != b.keyHash {
				return cmp.Compare(a.keyHash, b.keyHash)
			}
			if a.entry.rawCost != b.entry.rawCost {
				return cmp.Compare(a.entry.rawCost, b.entry.rawCost)
			}
			wa := wordBlob[a.entry.wordOff : a.entry.wordOff+uint32(a.entry.wordLen)]
			wb := wordBlob[b.entry.wordOff : b.entry.wordOff+uint32(b.entry.wordLen)]
			return cmp.Compare(wa, wb)
		})
	}

	compact := make([]compactEntry, 0, len(raw))
	keySpans := make([]compactKeySpan, 0, len(raw)*3/4+16)

	sameCompactSyls := func(a, b *compactEntry) bool {
		if a.sylLen != b.sylLen {
			return false
		}
		for j := uint32(0); j < uint32(a.sylLen); j++ {
			if sylIDs[a.sylOff+j] != sylIDs[b.sylOff+j] {
				return false
			}
		}
		return true
	}

	for i := 0; i < len(raw); {
		kh := raw[i].keyHash
		j := i + 1
		for j < len(raw) && raw[j].keyHash == kh {
			j++
		}
		groupStart := len(compact)
		for p := i; p < j; p++ {
			cand := raw[p].entry
			cw := wordBlob[cand.wordOff : cand.wordOff+uint32(cand.wordLen)]
			dup := false
			for q := groupStart; q < len(compact); q++ {
				ew := wordBlob[compact[q].wordOff : compact[q].wordOff+uint32(compact[q].wordLen)]
				if ew == cw && sameCompactSyls(&compact[q], &cand) {
					if compact[q].bigramID == 0 && cand.bigramID > 0 {
						compact[q].bigramID = cand.bigramID
					}
					dup = true
					break
				}
			}
			if !dup {
				compact = append(compact, cand)
			}
		}
		cnt := len(compact) - groupStart
		if cnt > 0 {
			if cnt > 0xFFFF {
				cnt = 0xFFFF
			}
			keySpans = append(keySpans, compactKeySpan{
				hash: kh,
				span: (uint64(groupStart) << 16) | uint64(cnt),
			})
		}
		i = j
	}
	raw = nil

	keyDir := new([65537]uint32)
	for i := range keySpans {
		keyDir[(keySpans[i].hash>>48)+1]++
	}
	for b := 1; b <= 65536; b++ {
		keyDir[b] += keyDir[b-1]
	}

	rawWords := make([]wordHashIdx, len(compact))
	hotCompactIdx := make([]uint32, 0, hotEntries)
	tailInitials := make(map[uint64][]uint32, 65536)

	fnv64aInitialBytes := func(base int, n int) uint64 {
		const (
			offset64 = 14695981039346656037
			prime64  = 1099511628211
		)
		h := uint64(offset64)
		for j := 0; j < n; j++ {
			h ^= uint64(sylFirst[sylIDs[base+j]])
			h *= prime64
		}
		return h
	}

	for idx := range compact {
		c := &compact[idx]
		w := wordBlob[c.wordOff : c.wordOff+uint32(c.wordLen)]
		rawWords[idx] = wordHashIdx{hash: fnv64aStr(w), idx: uint32(idx)}
		if c.rawCost <= maxIndexRawCost {
			hotCompactIdx = append(hotCompactIdx, uint32(idx))
		} else if c.sylLen >= 2 && int(c.sylLen) <= maxInitialLen {
			ih := fnv64aInitialBytes(int(c.sylOff), int(c.sylLen))
			list := tailInitials[ih]
			if len(list) == maxInitialPrefKeep && c.rawCost >= compact[list[maxInitialPrefKeep-1]].rawCost {
				continue
			}
			list = append(list, uint32(idx))
			for k := len(list) - 1; k > 0 && compact[list[k]].rawCost < compact[list[k-1]].rawCost; k-- {
				list[k], list[k-1] = list[k-1], list[k]
			}
			if len(list) > maxInitialPrefKeep {
				list = list[:maxInitialPrefKeep]
			}
			tailInitials[ih] = list
		}
	}

	if len(rawWords) > 8192 {
		var wCounts [256]int
		for i := range rawWords {
			wCounts[rawWords[i].hash>>56]++
		}
		var wStarts [257]int
		for b := 0; b < 256; b++ {
			wStarts[b+1] = wStarts[b] + wCounts[b]
		}
		wWrite := wStarts
		wPart := make([]wordHashIdx, len(rawWords))
		for i := range rawWords {
			b := rawWords[i].hash >> 56
			wPart[wWrite[b]] = rawWords[i]
			wWrite[b]++
		}
		rawWords = wPart

		workers := min(runtime.GOMAXPROCS(0), 16)
		if workers < 1 {
			workers = 1
		}
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(wid int) {
				defer wg.Done()
				for b := wid; b < 256; b += workers {
					sub := rawWords[wStarts[b]:wStarts[b+1]]
					if len(sub) > 1 {
						slices.SortFunc(sub, func(x, y wordHashIdx) int {
							if x.hash != y.hash {
								return cmp.Compare(x.hash, y.hash)
							}
							cx, cy := &compact[x.idx], &compact[y.idx]
							if cx.rawCost != cy.rawCost {
								return cmp.Compare(cx.rawCost, cy.rawCost)
							}
							if cx.bigramID != cy.bigramID && (cx.bigramID == 0 || cy.bigramID == 0) {
								if cx.bigramID > 0 {
									return -1
								}
								return 1
							}
							return cmp.Compare(x.idx, y.idx)
						})
					}
				}
			}(w)
		}
		wg.Wait()
	} else {
		slices.SortFunc(rawWords, func(x, y wordHashIdx) int {
			if x.hash != y.hash {
				return cmp.Compare(x.hash, y.hash)
			}
			return cmp.Compare(compact[x.idx].rawCost, compact[y.idx].rawCost)
		})
	}

	outW := 0
	for i := 0; i < len(rawWords); {
		wh := rawWords[i].hash
		j := i + 1
		for j < len(rawWords) && rawWords[j].hash == wh {
			j++
		}
		if j == i+1 {
			rawWords[outW] = rawWords[i]
			outW++
		} else {
			groupStart := outW
			for p := i; p < j; p++ {
				cand := rawWords[p]
				cw := wordBlob[compact[cand.idx].wordOff : compact[cand.idx].wordOff+uint32(compact[cand.idx].wordLen)]
				dup := false
				for q := groupStart; q < outW; q++ {
					ew := wordBlob[compact[rawWords[q].idx].wordOff : compact[rawWords[q].idx].wordOff+uint32(compact[rawWords[q].idx].wordLen)]
					if ew == cw {
						dup = true
						break
					}
				}
				if !dup {
					rawWords[outW] = cand
					outW++
				}
			}
		}
		i = j
	}
	wordSpans := rawWords[:outW]
	wordDir := new([65537]uint32)
	for i := range wordSpans {
		wordDir[(wordSpans[i].hash>>48)+1]++
	}
	for b := 1; b <= 65536; b++ {
		wordDir[b] += wordDir[b-1]
	}

	d.wordBlob = wordBlob
	d.sylTable = sylTable
	d.sylSingle = sylSingle
	d.sylFirstByte = sylFirst
	d.sylIDs = sylIDs
	d.hotSylArena = hotSylArena
	d.compact = compact
	d.keySpans = keySpans
	d.keyDir = keyDir
	d.wordSpans = wordSpans
	d.wordDir = wordDir
	d.tailInitials = tailInitials
	d.hasSys = true
	d.maxSyl = maxSyl
	d.nEntry += len(compact)

	slices.SortFunc(hotCompactIdx, func(a, b uint32) int {
		ca, cb := &compact[a], &compact[b]
		if ca.rawCost != cb.rawCost {
			return cmp.Compare(ca.rawCost, cb.rawCost)
		}
		if ca.bigramID != cb.bigramID && ca.bigramID > 0 && cb.bigramID > 0 {
			return cmp.Compare(ca.bigramID, cb.bigramID)
		}
		return cmp.Compare(a, b)
	})

	compactLastPref := make(map[uint64][]uint32, len(hotCompactIdx)/2+16)
	compactSylPref := make(map[uint64][]uint32, len(hotCompactIdx)/4+16)
	for _, idx := range hotCompactIdx {
		c := &compact[idx]
		if c.hotOff < 0 {
			continue
		}
		n := int(c.sylLen)
		syls := hotSylArena[int(c.hotOff) : int(c.hotOff)+n]
		lead := syls[:n-1]
		last := syls[n-1]
		for p := 1; p <= len(last); p++ {
			ph := fnv64aPrefix(lead, last[:p])
			cur := compactLastPref[ph]
			if len(cur) < maxPrefixKeep {
				compactLastPref[ph] = append(cur, idx)
			}
		}
		startK := n - maxContExtra
		if startK < 1 {
			startK = 1
		}
		for k := startK; k < n; k++ {
			sh := fnv64aSyls(syls[:k])
			cur := compactSylPref[sh]
			if len(cur) < maxContKeep {
				compactSylPref[sh] = append(cur, idx)
			}
		}
	}
	d.compactLastPrefix = compactLastPref
	d.compactSylPrefix = compactSylPref
	d.hotCompactIdx = hotCompactIdx

	if finalize {
		d.Finalize()
	}
	return validEntries, nil
}

// CompileIMCDv2Stats 记录 IMCD v1 -> v2 离线编译各区段字节明细。
type CompileIMCDv2Stats struct {
	TotalBytes   int
	EntryCount   int
	UniqueWords  int
	SectionNames [imcdV2ActiveSecs]string
	SectionBytes [imcdV2ActiveSecs]uint32
	SectionCount [imcdV2ActiveSecs]uint32
}

// CompileIMCDv2 将 IMCD v1（或已编译的 IMCD v2）二进制词典离线编译为紧凑 64 字节对齐的零拷贝 IMCD v2 映像。
func CompileIMCDv2(src []byte) ([]byte, CompileIMCDv2Stats, error) {
	var stats CompileIMCDv2Stats
	if len(src) < nativeDictHeaderLen || string(src[:4]) != nativeDictMagic {
		return nil, stats, errors.New("imcd compile: bad magic or truncated header")
	}
	ver := binary.LittleEndian.Uint32(src[4:8])
	if ver != nativeDictVersionV1 {
		return nil, stats, fmt.Errorf("imcd compile: want IMCD v1 input, got version %d", ver)
	}
	sylCnt := int(binary.LittleEndian.Uint32(src[8:12]))
	entryCnt := int(binary.LittleEndian.Uint32(src[12:16]))
	if sylCnt <= 0 || sylCnt > 4096 || entryCnt < 0 {
		return nil, stats, fmt.Errorf("imcd compile: invalid header syl=%d entries=%d", sylCnt, entryCnt)
	}

	pos := nativeDictHeaderLen
	origSyls := make([]string, sylCnt)
	origValid := make([]bool, sylCnt)
	canonUsed := make(map[string]bool, sylCnt)
	for i := 0; i < sylCnt; i++ {
		if pos >= len(src) {
			return nil, stats, errors.New("imcd compile: truncated syllable table")
		}
		slen := int(src[pos])
		pos++
		if slen == 0 || pos+slen > len(src) {
			return nil, stats, errors.New("imcd compile: invalid syllable")
		}
		sy := NormalizeSyllable(string(src[pos : pos+slen]))
		if ortho := orthographicUmlautOf(sy); ortho != "" && !sylSet[sy] {
			sy = ortho
		}
		sy = internSyl(sy)
		origSyls[i] = sy
		origValid[i] = sylSet[sy]
		if origValid[i] {
			canonUsed[sy] = true
		}
		pos += slen
	}

	// 第一遍扫描统计各音节频次并按频次降序排列音节表，使 >96% 的音节 ID < 254（单字节紧凑编码）
	entriesStart := pos
	sylFreq := make(map[string]int, len(canonUsed))
	for i := 0; i < entryCnt; i++ {
		if pos >= len(src) {
			return nil, stats, fmt.Errorf("imcd compile: truncated at entry %d", i)
		}
		wlen := int(src[pos])
		pos++
		if wlen == 0 || pos+wlen >= len(src) {
			return nil, stats, fmt.Errorf("imcd compile: invalid wordLen at entry %d", i)
		}
		pos += wlen
		nSyl := int(src[pos])
		pos++
		need := nSyl*2 + 6
		if nSyl == 0 || nSyl > 32 || pos+need > len(src) {
			return nil, stats, fmt.Errorf("imcd compile: invalid nSyl=%d at entry %d", nSyl, i)
		}
		valid := true
		for j := 0; j < nSyl; j++ {
			origID := int(binary.LittleEndian.Uint16(src[pos+j*2:]))
			if origID >= sylCnt || !origValid[origID] {
				valid = false
				break
			}
		}
		if valid && nSyl >= 2 {
			for j := 0; j < nSyl; j++ {
				origID := int(binary.LittleEndian.Uint16(src[pos+j*2:]))
				sylFreq[origSyls[origID]]++
			}
		}
		pos += need
	}

	outSylTable := make([]string, 0, len(canonUsed))
	for sy := range canonUsed {
		outSylTable = append(outSylTable, sy)
	}
	slices.SortFunc(outSylTable, func(a, b string) int {
		fa, fb := sylFreq[a], sylFreq[b]
		if fa != fb {
			return cmp.Compare(fb, fa)
		}
		return cmp.Compare(a, b)
	})
	if len(outSylTable) == 0 {
		outSylTable = []string{"a"}
	}
	sylMap := make(map[string]uint16, len(outSylTable))
	sylFirst := make([]byte, len(outSylTable))
	sylRawBuf := make([]byte, 0, 2048)
	for i, sy := range outSylTable {
		sylMap[sy] = uint16(i)
		sylFirst[i] = sy[0]
		sylRawBuf = append(sylRawBuf, byte(len(sy)))
		sylRawBuf = append(sylRawBuf, sy...)
	}
	sylIDRemap := make([]uint16, sylCnt)
	for i, sy := range origSyls {
		if origValid[i] {
			sylIDRemap[i] = sylMap[sy]
		}
	}

	type compileRawEnt struct {
		word      string
		sids      []uint16
		keyBucket uint16
		rawCost   uint16
		bigramID  uint32
	}
	raw := make([]compileRawEnt, 0, entryCnt)
	maxSyl := 0
	maxBid := uint32(0)
	pos = entriesStart

	for i := 0; i < entryCnt; i++ {
		wlen := int(src[pos])
		pos++
		word := string(src[pos : pos+wlen])
		pos += wlen
		nSyl := int(src[pos])
		pos++
		need := nSyl*2 + 6
		valid := true
		sids := make([]uint16, nSyl)
		const (
			offset64 = 14695981039346656037
			prime64  = 1099511628211
		)
		h := uint64(offset64)
		for j := 0; j < nSyl; j++ {
			origID := int(binary.LittleEndian.Uint16(src[pos+j*2:]))
			if origID >= sylCnt || !origValid[origID] {
				valid = false
				break
			}
			nid := sylIDRemap[origID]
			sids[j] = nid
			if j > 0 {
				h ^= uint64(' ')
				h *= prime64
			}
			s := outSylTable[nid]
			for k := 0; k < len(s); k++ {
				h ^= uint64(s[k])
				h *= prime64
			}
		}
		rc := binary.LittleEndian.Uint16(src[pos+nSyl*2:])
		if rc == 0 {
			rc = 2046
		}
		bid := binary.LittleEndian.Uint32(src[pos+nSyl*2+2:])
		pos += need
		if !valid {
			continue
		}
		if rc > 4095 {
			rc = 4095
		}
		if bid > 0x000FFFFF {
			return nil, stats, fmt.Errorf("imcd compile: bigramID %d exceeds 20-bit limit", bid)
		}
		if nSyl > maxSyl {
			maxSyl = nSyl
		}
		if bid > maxBid {
			maxBid = bid
		}
		raw = append(raw, compileRawEnt{
			word:      word,
			sids:      sids,
			keyBucket: uint16(h >> 48),
			rawCost:   rc,
			bigramID:  bid,
		})
	}

	cmpSylSlice := func(a, b []uint16) int {
		if len(a) != len(b) {
			return cmp.Compare(len(a), len(b))
		}
		for k := range a {
			if a[k] != b[k] {
				return cmp.Compare(a[k], b[k])
			}
		}
		return 0
	}

	// 256 桶并行基数排序 (keyBucket, (sylLen, sids...), rawCost, word)
	if len(raw) > 8192 {
		var bCounts [256]int
		for i := range raw {
			bCounts[raw[i].keyBucket>>8]++
		}
		var bStarts [257]int
		for b := 0; b < 256; b++ {
			bStarts[b+1] = bStarts[b] + bCounts[b]
		}
		bWrite := bStarts
		part := make([]compileRawEnt, len(raw))
		for i := range raw {
			b := raw[i].keyBucket >> 8
			part[bWrite[b]] = raw[i]
			bWrite[b]++
		}
		raw = part
		workers := min(runtime.GOMAXPROCS(0), 16)
		if workers < 1 {
			workers = 1
		}
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(wid int) {
				defer wg.Done()
				for b := wid; b < 256; b += workers {
					sub := raw[bStarts[b]:bStarts[b+1]]
					if len(sub) > 1 {
						slices.SortFunc(sub, func(a, b compileRawEnt) int {
							if a.keyBucket != b.keyBucket {
								return cmp.Compare(a.keyBucket, b.keyBucket)
							}
							if c := cmpSylSlice(a.sids, b.sids); c != 0 {
								return c
							}
							if a.rawCost != b.rawCost {
								return cmp.Compare(a.rawCost, b.rawCost)
							}
							return cmp.Compare(a.word, b.word)
						})
					}
				}
			}(w)
		}
		wg.Wait()
	} else {
		slices.SortFunc(raw, func(a, b compileRawEnt) int {
			if a.keyBucket != b.keyBucket {
				return cmp.Compare(a.keyBucket, b.keyBucket)
			}
			if c := cmpSylSlice(a.sids, b.sids); c != 0 {
				return c
			}
			if a.rawCost != b.rawCost {
				return cmp.Compare(a.rawCost, b.rawCost)
			}
			return cmp.Compare(a.word, b.word)
		})
	}

	// 去重相同 (word, sids)
	dedup := raw[:0]
	for i := range raw {
		cur := raw[i]
		dup := false
		for q := len(dedup) - 1; q >= 0; q-- {
			if dedup[q].keyBucket != cur.keyBucket || cmpSylSlice(dedup[q].sids, cur.sids) != 0 {
				break
			}
			if dedup[q].word == cur.word {
				if dedup[q].bigramID == 0 && cur.bigramID > 0 {
					dedup[q].bigramID = cur.bigramID
				}
				dup = true
				break
			}
		}
		if !dup {
			dedup = append(dedup, cur)
		}
	}
	raw = dedup

	// 1. 构建最长优先子串共享 + 2 字首尾重叠拼接的 SecWordBlob（运行期零开销纯 UTF-8 切片！）
	uniqueWordSet := make(map[string]struct{}, len(raw))
	for i := range raw {
		uniqueWordSet[raw[i].word] = struct{}{}
	}
	uniqueWords := make([]string, 0, len(uniqueWordSet))
	for w := range uniqueWordSet {
		uniqueWords = append(uniqueWords, w)
	}
	slices.SortFunc(uniqueWords, func(a, b string) int {
		if len(a) != len(b) {
			return cmp.Compare(len(b), len(a))
		}
		ba, bb := uint16(fnv64aStr(a)>>48), uint16(fnv64aStr(b)>>48)
		if ba != bb {
			return cmp.Compare(ba, bb)
		}
		return cmp.Compare(a, b)
	})

	head2Buckets := make(map[string][]int, len(uniqueWords)/4+16)
	head2Cursor := make(map[string]int, len(uniqueWords)/4+16)
	splitRuneBounds := func(s string, dst *[64]int) int {
		n := 0
		for idx := range s {
			if n < len(dst)-1 {
				dst[n] = idx
				n++
			}
		}
		dst[n] = len(s)
		return n
	}
	var rbTmp [64]int
	for idx, w := range uniqueWords {
		nr := splitRuneBounds(w, &rbTmp)
		if nr >= 3 {
			h2 := w[:rbTmp[2]]
			head2Buckets[h2] = append(head2Buckets[h2], idx)
		}
	}

	wordOffMap := make(map[string]uint32, len(uniqueWords))
	wordBlob := make([]byte, 0, len(uniqueWords)*7)
	indexWordSubstrings := func(w string, baseOff uint32) string {
		wordOffMap[w] = baseOff
		nr := splitRuneBounds(w, &rbTmp)
		for a := 0; a < nr; a++ {
			maxB := min(nr, a+6)
			for b := a + 1; b <= maxB; b++ {
				if a == 0 && b == nr {
					continue
				}
				sub := w[rbTmp[a]:rbTmp[b]]
				if _, needed := uniqueWordSet[sub]; needed {
					if _, exists := wordOffMap[sub]; !exists {
						wordOffMap[sub] = baseOff + uint32(rbTmp[a])
					}
				}
			}
		}
		if nr >= 3 {
			return w[rbTmp[nr-2]:]
		}
		return ""
	}

	for _, w := range uniqueWords {
		if _, exists := wordOffMap[w]; exists {
			continue
		}
		baseOff := uint32(len(wordBlob))
		wordBlob = append(wordBlob, w...)
		tail2 := indexWordSubstrings(w, baseOff)
		// 贪心拼接 2 字首尾重叠链（如 "人工智能" + "智能家居" -> "人工智能家居"，每跳省 6 字节，运行期 0 成本）
		for tail2 != "" {
			cands := head2Buckets[tail2]
			cur := head2Cursor[tail2]
			nextWord := ""
			for cur < len(cands) {
				candW := uniqueWords[cands[cur]]
				cur++
				if _, exists := wordOffMap[candW]; !exists {
					nextWord = candW
					break
				}
			}
			head2Cursor[tail2] = cur
			if nextWord == "" {
				break
			}
			nxtOff := uint32(len(wordBlob) - len(tail2))
			wordBlob = append(wordBlob, nextWord[len(tail2):]...)
			tail2 = indexWordSubstrings(nextWord, nxtOff)
		}
	}
	if len(wordBlob) > 0x07FFFFFF {
		return nil, stats, fmt.Errorf("imcd compile: wordBlob %d B exceeds 128 MiB limit", len(wordBlob))
	}

	// 2. 构建频次排序单/双字节紧凑编码 + 子元组共享的 SecSylIDs（单音节直接内联于 v2Entry.w1）
	encodeOneSylID := func(dst []byte, sid uint16) []byte {
		if sid < 254 {
			return append(dst, byte(sid))
		}
		if sid < 509 {
			return append(dst, 254, byte(sid-254))
		}
		return append(dst, 255, byte(sid), byte(sid>>8))
	}
	encodeTupleKey := func(buf []byte, sids []uint16) []byte {
		b := buf[:len(sids)*2]
		for i, v := range sids {
			binary.LittleEndian.PutUint16(b[i*2:], v)
		}
		return b
	}
	var tkBuf [64]byte
	neededTuples := make(map[string][]uint16, len(raw)/2+16)
	for i := range raw {
		if len(raw[i].sids) >= 2 {
			k := string(encodeTupleKey(tkBuf[:], raw[i].sids))
			if _, ok := neededTuples[k]; !ok {
				neededTuples[k] = raw[i].sids
			}
		}
	}
	tupleList := make([][]uint16, 0, len(neededTuples))
	for _, sids := range neededTuples {
		tupleList = append(tupleList, sids)
	}
	slices.SortFunc(tupleList, func(a, b []uint16) int {
		if len(a) != len(b) {
			return cmp.Compare(len(b), len(a))
		}
		return cmpSylSlice(a, b)
	})
	tupleOffMap := make(map[string]uint32, len(tupleList))
	sylBytes := make([]byte, 0, len(tupleList)*3)
	var sylByteStarts [33]uint32
	for _, sids := range tupleList {
		k := string(encodeTupleKey(tkBuf[:], sids))
		if _, exists := tupleOffMap[k]; exists {
			continue
		}
		baseOff := uint32(len(sylBytes))
		for idx, sid := range sids {
			sylByteStarts[idx] = uint32(len(sylBytes)) - baseOff
			sylBytes = encodeOneSylID(sylBytes, sid)
		}
		tupleOffMap[k] = baseOff
		// 仅在真实音节边界 a 处登记子元组偏移，彻底杜绝双字节编码尾字节歧义
		for a := 0; a < len(sids); a++ {
			for b := a + 2; b <= len(sids); b++ {
				if a == 0 && b == len(sids) {
					continue
				}
				subKey := string(encodeTupleKey(tkBuf[:], sids[a:b]))
				if _, needed := neededTuples[subKey]; needed {
					if _, exists := tupleOffMap[subKey]; !exists {
						tupleOffMap[subKey] = baseOff + sylByteStarts[a]
					}
				}
			}
		}
	}
	if len(sylBytes) > 0x00FFFFFF {
		return nil, stats, fmt.Errorf("imcd compile: sylBytes %d B exceeds 24-bit limit", len(sylBytes))
	}

	// 3. 构建 SecEntries & SecByKey (keyDir [65537]uint32)
	entries := make([]v2Entry, len(raw))
	var keyDir [65537]uint32
	for i := range raw {
		r := &raw[i]
		wOff := wordOffMap[r.word]
		var sOff uint32
		if len(r.sids) == 1 {
			sOff = uint32(r.sids[0])
		} else {
			sOff = tupleOffMap[string(encodeTupleKey(tkBuf[:], r.sids))]
		}
		entries[i] = packV2Entry(wOff, sOff, r.bigramID, r.rawCost, uint8(len(r.word)), uint8(len(r.sids)))
		keyDir[uint32(r.keyBucket)+1]++
	}
	for b := 1; b <= 65536; b++ {
		keyDir[b] += keyDir[b-1]
	}

	// 4. 构建每词最优 entryIdx -> SecByWordBest & SecBigramVocab
	bestForWord := make(map[string]uint32, len(uniqueWords))
	var hotIdx []uint32
	hotExactByInit := make(map[string]int, len(raw)/8+16)

	var iniBuf [maxInitialLen]byte
	entryInitials := func(sids []uint16) (string, bool) {
		if len(sids) < 2 || len(sids) > maxInitialLen {
			return "", false
		}
		for j, sid := range sids {
			ch := sylFirst[sid]
			if ch < 'a' || ch > 'z' {
				return "", false
			}
			iniBuf[j] = ch
		}
		return string(iniBuf[:len(sids)]), true
	}

	for i := range raw {
		idx := uint32(i)
		r := &raw[i]
		if prevIdx, ok := bestForWord[r.word]; !ok {
			bestForWord[r.word] = idx
		} else {
			prev := &raw[prevIdx]
			better := false
			if r.rawCost != prev.rawCost {
				better = r.rawCost < prev.rawCost
			} else if r.bigramID != prev.bigramID && (r.bigramID == 0 || prev.bigramID == 0) {
				better = r.bigramID > 0
			}
			if better {
				bestForWord[r.word] = idx
			}
		}
		if r.rawCost <= maxIndexRawCost {
			hotIdx = append(hotIdx, idx)
			if ini, ok := entryInitials(r.sids); ok {
				hotExactByInit[ini]++
			}
		}
	}

	wordBestIdx := make([]uint32, 0, len(bestForWord))
	var bigramVocab []uint32
	if maxBid > 0 {
		bigramVocab = make([]uint32, maxBid+1)
		for i := range bigramVocab {
			bigramVocab[i] = 0xFFFFFFFF
		}
	}
	for _, cIdx := range bestForWord {
		wordBestIdx = append(wordBestIdx, cIdx)
		bid := raw[cIdx].bigramID
		if bid > 0 && int(bid) < len(bigramVocab) {
			bigramVocab[bid] = cIdx
		}
	}
	if maxBid > 0 {
		for i := range raw {
			bid := raw[i].bigramID
			if bid > 0 && bigramVocab[bid] == 0xFFFFFFFF {
				bigramVocab[bid] = uint32(i)
			}
		}
	}

	slices.SortFunc(wordBestIdx, func(a, b uint32) int {
		wa, wb := raw[a].word, raw[b].word
		ba, bb := uint16(fnv64aStr(wa)>>48), uint16(fnv64aStr(wb)>>48)
		if ba != bb {
			return cmp.Compare(ba, bb)
		}
		return cmp.Compare(wa, wb)
	})
	var wordDir [65537]uint32
	for _, cIdx := range wordBestIdx {
		b := uint16(fnv64aStr(raw[cIdx].word) >> 48)
		wordDir[uint32(b)+1]++
	}
	for b := 1; b <= 65536; b++ {
		wordDir[b] += wordDir[b-1]
	}

	// 5. 构建冷词声母索引 SecTailInitials（对热词精确声母数 < 8 的声母串按精确 64-bit 键保留完整 Top-16 冷词）
	const maxTailColdKeep = maxInitialPrefKeep
	tailMap64 := make(map[uint64][]uint32, 65536)
	for i := range raw {
		r := &raw[i]
		if r.rawCost <= maxIndexRawCost {
			continue
		}
		ini, ok := entryInitials(r.sids)
		if !ok || hotExactByInit[ini] >= 8 {
			continue
		}
		ih64 := fnv64aStr(ini)
		list := tailMap64[ih64]
		if len(list) == maxTailColdKeep && r.rawCost >= raw[list[maxTailColdKeep-1]].rawCost {
			continue
		}
		list = append(list, uint32(i))
		for k := len(list) - 1; k > 0 && raw[list[k]].rawCost < raw[list[k-1]].rawCost; k-- {
			list[k], list[k-1] = list[k-1], list[k]
		}
		if len(list) > maxTailColdKeep {
			list = list[:maxTailColdKeep]
		}
		tailMap64[ih64] = list
	}

	// 6. 先按精确 64-bit 哈希构建各热词索引（彻底零碰撞截断），随后无损投影归并到 32-bit CSR 桶！
	slices.SortFunc(hotIdx, func(a, b uint32) int {
		ra, rb := &raw[a], &raw[b]
		if ra.rawCost != rb.rawCost {
			return cmp.Compare(ra.rawCost, rb.rawCost)
		}
		if ra.bigramID != rb.bigramID && ra.bigramID > 0 && rb.bigramID > 0 {
			return cmp.Compare(ra.bigramID, rb.bigramID)
		}
		return cmp.Compare(a, b)
	})

	lastPref64 := make(map[uint64][]uint32, len(hotIdx)/3+16)
	sylPref64 := make(map[uint64][]uint32, len(hotIdx)/4+16)
	initExact64 := make(map[uint64][]uint32, len(hotIdx)/4+16)
	initPref64 := make(map[uint64][]uint32, len(hotIdx)/4+16)

	var sylScratch [32]string
	for _, cIdx := range hotIdx {
		r := &raw[cIdx]
		n := len(r.sids)
		syls := sylScratch[:n]
		for j, sid := range r.sids {
			syls[j] = outSylTable[sid]
		}
		lead := syls[:n-1]
		last := syls[n-1]
		for p := 1; p < len(last); p++ {
			ph := fnv64aPrefix(lead, last[:p])
			cur := lastPref64[ph]
			if len(cur) < maxPrefixKeep {
				lastPref64[ph] = append(cur, cIdx)
			}
		}
		startK := n - maxContExtra
		if startK < 1 {
			startK = 1
		}
		for k := startK; k < n; k++ {
			sh := fnv64aSyls(syls[:k])
			cur := sylPref64[sh]
			if len(cur) < maxContKeep {
				sylPref64[sh] = append(cur, cIdx)
			}
		}
		if n >= 2 && n <= maxInitialLen {
			const (
				offset64 = 14695981039346656037
				prime64  = 1099511628211
			)
			h := uint64(offset64)
			valid := true
			for j := 0; j < n; j++ {
				ch := sylFirst[r.sids[j]]
				if ch < 'a' || ch > 'z' {
					valid = false
					break
				}
				h ^= uint64(ch)
				h *= prime64
				if j >= 1 && j+1 < n {
					cur := initPref64[h]
					if len(cur) < maxInitialPrefKeep {
						initPref64[h] = append(cur, cIdx)
					}
				}
			}
			if valid {
				initExact64[h] = append(initExact64[h], cIdx)
			}
		}
	}

	// 7. 构建 SecPhrasePrefix (64-bit 键精确裁剪后再无损投影)
	seenPhraseWord := make(map[string]bool, len(hotIdx))
	ppRaw := make(map[string][]uint32, len(hotIdx)/4+16)
	for _, cIdx := range hotIdx {
		w := raw[cIdx].word
		if seenPhraseWord[w] {
			continue
		}
		seenPhraseWord[w] = true
		bestIdx := bestForWord[w]
		if raw[bestIdx].rawCost > maxIndexRawCost {
			continue
		}
		rs := []rune(w)
		if len(rs) < 2 || len(rs) > 8 {
			continue
		}
		maxPref := 4
		if len(rs)-1 < maxPref {
			maxPref = len(rs) - 1
		}
		for n := 1; n <= maxPref; n++ {
			p := string(rs[:n])
			ppRaw[p] = append(ppRaw[p], bestIdx)
		}
	}
	phrasePref64 := make(map[uint64][]uint32, len(ppRaw))
	for p, idxs := range ppRaw {
		sort.Slice(idxs, func(i, j int) bool {
			ci, cj := raw[idxs[i]].rawCost, raw[idxs[j]].rawCost
			if ci != cj {
				return ci < cj
			}
			return raw[idxs[i]].word < raw[idxs[j]].word
		})
		prefLen := utf8.RuneCountInString(p)
		kept := make([]uint32, 0, min(len(idxs), maxPhrasePrefKeep+maxPhraseShortKeep))
		seen := make(map[uint32]bool, min(len(idxs), maxPhrasePrefKeep+maxPhraseShortKeep))
		shortN := 0
		for _, cIdx := range idxs {
			sufLen := utf8.RuneCountInString(raw[cIdx].word) - prefLen
			if sufLen < 1 || sufLen > 2 || shortN >= maxPhraseShortKeep {
				continue
			}
			kept = append(kept, cIdx)
			seen[cIdx] = true
			shortN++
		}
		cheapN := 0
		for _, cIdx := range idxs {
			if cheapN >= maxPhrasePrefKeep {
				break
			}
			if seen[cIdx] {
				continue
			}
			kept = append(kept, cIdx)
			seen[cIdx] = true
			cheapN++
		}
		h64 := fnv64aStr(p)
		phrasePref64[h64] = append(phrasePref64[h64], kept...)
	}

	// 序列化无损 32-bit (dir[65537]u32 + spans[K]u32 + values[M]u32 + hashLo[K]u16) 的 v2HashCSR 区段
	encodeInlineHashCSR := func(m64 map[uint64][]uint32) ([]byte, uint32, error) {
		if len(m64) == 0 {
			return nil, 0, nil
		}
		// 按完整 64-bit 键确定性排序后再折叠到高 32-bit 桶，确保输出字节 100% 确定性可复现！
		keys64 := make([]uint64, 0, len(m64))
		for k, lst := range m64 {
			if len(lst) > 0 {
				keys64 = append(keys64, k)
			}
		}
		slices.Sort(keys64)
		type kv32 struct {
			h32  uint32
			list []uint32
		}
		pairs := make([]kv32, 0, len(keys64))
		for _, k64 := range keys64 {
			h32 := uint32(k64 >> 32)
			lst := m64[k64]
			if len(pairs) > 0 && pairs[len(pairs)-1].h32 == h32 {
				combined := make([]uint32, 0, len(pairs[len(pairs)-1].list)+len(lst))
				combined = append(combined, pairs[len(pairs)-1].list...)
				combined = append(combined, lst...)
				pairs[len(pairs)-1].list = combined
			} else {
				pairs = append(pairs, kv32{h32: h32, list: lst})
			}
		}

		K := len(pairs)
		var dir [65537]uint32
		spans := make([]uint32, K)
		values := make([]uint32, 0, K)
		for i, p := range pairs {
			dir[(p.h32>>16)+1]++
			if len(p.list) == 1 {
				if p.list[0] > 0x7FFFFFFF {
					return nil, 0, errors.New("imcd compile: entryIdx exceeds 31-bit inline limit")
				}
				spans[i] = 0x80000000 | p.list[0]
			} else {
				start := uint32(len(values))
				if start > 0x003FFFFF {
					return nil, 0, fmt.Errorf("imcd compile: HashCSR values offset %d exceeds 22-bit limit", start)
				}
				if len(p.list) <= 511 {
					spans[i] = start | (uint32(len(p.list)) << 22)
					values = append(values, p.list...)
				} else {
					spans[i] = start // cnt==0 => escape length at values[start]
					values = append(values, uint32(len(p.list)))
					values = append(values, p.list...)
				}
			}
		}
		for b := 1; b <= 65536; b++ {
			dir[b] += dir[b-1]
		}
		u32Count := 65537 + K + len(values)
		buf := make([]byte, u32Count*4+K*2)
		off := 0
		for i := 0; i < 65537; i++ {
			binary.LittleEndian.PutUint32(buf[off:], dir[i])
			off += 4
		}
		for _, sp := range spans {
			binary.LittleEndian.PutUint32(buf[off:], sp)
			off += 4
		}
		for _, v := range values {
			binary.LittleEndian.PutUint32(buf[off:], v)
			off += 4
		}
		for _, p := range pairs {
			binary.LittleEndian.PutUint16(buf[off:], uint16(p.h32))
			off += 2
		}
		return buf, uint32(K), nil
	}

	var secs [imcdV2MaxSecs]imcdV2SectionDesc
	out := make([]byte, imcdV2HeaderSize)
	pad64 := func(b []byte) []byte {
		if rem := len(b) & 63; rem != 0 {
			var z [64]byte
			b = append(b, z[:64-rem]...)
		}
		return b
	}
	appendSec := func(id int, name string, payload []byte, cnt uint32) {
		stats.SectionNames[id] = name
		stats.SectionBytes[id] = uint32(len(payload))
		stats.SectionCount[id] = cnt
		if len(payload) == 0 {
			return
		}
		out = pad64(out)
		secs[id] = imcdV2SectionDesc{
			offset: uint64(len(out)),
			length: uint32(len(payload)),
			count:  cnt,
		}
		out = append(out, payload...)
	}

	appendSec(secV2SylTable, "SylTable", sylRawBuf, uint32(len(outSylTable)))
	appendSec(secV2WordBlob, "WordBlob", wordBlob, uint32(len(wordBlob)))
	appendSec(secV2SylIDs, "SylIDs", sylBytes, uint32(len(sylBytes)))

	entBytes := make([]byte, len(entries)*12)
	for i, e := range entries {
		b := entBytes[i*12:]
		binary.LittleEndian.PutUint32(b[0:4], e.w0)
		binary.LittleEndian.PutUint32(b[4:8], e.w1)
		binary.LittleEndian.PutUint32(b[8:12], e.w2)
	}
	appendSec(secV2Entries, "Entries", entBytes, uint32(len(entries)))

	biBytes := make([]byte, len(bigramVocab)*4)
	for i, v := range bigramVocab {
		binary.LittleEndian.PutUint32(biBytes[i*4:], v)
	}
	appendSec(secV2BigramVocab, "BigramVocab", biBytes, uint32(len(bigramVocab)))

	if len(entries) > 0 {
		kdBytes := make([]byte, 65537*4)
		for i := 0; i < 65537; i++ {
			binary.LittleEndian.PutUint32(kdBytes[i*4:], keyDir[i])
		}
		appendSec(secV2ByKey, "ByKeyDir", kdBytes, 65537)
	} else {
		appendSec(secV2ByKey, "ByKeyDir", nil, 0)
	}

	if len(wordBestIdx) > 0 {
		wbBytes := make([]byte, (65537+len(wordBestIdx))*4)
		p := 0
		for i := 0; i < 65537; i++ {
			binary.LittleEndian.PutUint32(wbBytes[p:], wordDir[i])
			p += 4
		}
		for _, idx := range wordBestIdx {
			binary.LittleEndian.PutUint32(wbBytes[p:], idx)
			p += 4
		}
		appendSec(secV2ByWordBest, "ByWordBest", wbBytes, uint32(len(wordBestIdx)))
	} else {
		appendSec(secV2ByWordBest, "ByWordBest", nil, 0)
	}

	csrSpecs := []struct {
		id   int
		name string
		m    map[uint64][]uint32
	}{
		{secV2ByLastPrefix, "ByLastPrefix", lastPref64},
		{secV2BySylPrefix, "BySylPrefix", sylPref64},
		{secV2ByInitials, "ByInitials", initExact64},
		{secV2ByInitialsPref, "ByInitialsPref", initPref64},
		{secV2TailInitials, "TailInitials", tailMap64},
		{secV2PhrasePrefix, "PhrasePrefix", phrasePref64},
	}
	for _, sp := range csrSpecs {
		b, cnt, err := encodeInlineHashCSR(sp.m)
		if err != nil {
			return nil, stats, err
		}
		appendSec(sp.id, sp.name, b, cnt)
	}

	out = pad64(out)
	fileSize := uint64(len(out))
	copy(out[0:4], nativeDictMagic)
	binary.LittleEndian.PutUint32(out[4:8], nativeDictVersionV2)
	binary.LittleEndian.PutUint32(out[8:12], 0)
	binary.LittleEndian.PutUint32(out[12:16], imcdV2HeaderSize)
	binary.LittleEndian.PutUint64(out[16:24], fileSize)
	binary.LittleEndian.PutUint32(out[24:28], uint32(len(outSylTable)))
	binary.LittleEndian.PutUint32(out[28:32], uint32(len(entries)))
	binary.LittleEndian.PutUint32(out[32:36], uint32(len(wordBestIdx)))
	binary.LittleEndian.PutUint32(out[36:40], uint32(maxSyl))
	binary.LittleEndian.PutUint32(out[40:44], maxBid)
	binary.LittleEndian.PutUint32(out[44:48], imcdV2ActiveSecs)
	for i := 0; i < imcdV2MaxSecs; i++ {
		off := 64 + i*16
		binary.LittleEndian.PutUint64(out[off:off+8], secs[i].offset)
		binary.LittleEndian.PutUint32(out[off+8:off+12], secs[i].length)
		binary.LittleEndian.PutUint32(out[off+12:off+16], secs[i].count)
	}
	binary.LittleEndian.PutUint64(out[48:56], imcdV2HeaderChecksum(out[:imcdV2HeaderSize]))

	stats.TotalBytes = len(out)
	stats.EntryCount = len(entries)
	stats.UniqueWords = len(wordBestIdx)
	return out, stats, nil
}

// yamlWeightToRawCost 将 Rime .dict.yaml 频次权重折算到 IMCD 统一的 rawCost 量纲 [454..2046]。
func yamlWeightToRawCost(freq int, runeLen int) int {
	const (
		maxCharFreq = 77000000.0
		maxWordFreq = 5000000.0
	)
	if freq <= 0 {
		freq = 150000
	}
	f := float64(freq)
	var cost float64
	switch {
	case runeLen <= 1:
		ratio := math.Log(f+1.0) / math.Log(maxCharFreq+1.0)
		cost = 475.0 + (1.0-ratio)*(2040.0-475.0)
	case freq >= 400000:
		ratio := math.Log(f+1.0) / math.Log(maxWordFreq+1.0)
		cost = 454.0 + (1.0-min(ratio, 1.0))*80.0
	case freq >= 80000:
		ratio := math.Log(f+1.0) / math.Log(400000.0)
		cost = 700.0 + (1.0-min(ratio, 1.0))*140.0
		if runeLen >= 2 && runeLen <= 4 {
			cost -= 12.0
		}
	default:
		ratio := math.Log(f+1.0) / math.Log(maxWordFreq+1.0)
		cost = 860.0 + (1.0-min(ratio, 1.0))*(1980.0-860.0)
		if runeLen >= 2 && runeLen <= 4 {
			cost -= 16.0
		} else if runeLen <= 6 {
			cost -= 8.0
		}
	}
	rc := int(math.Round(cost))
	if rc < 454 {
		return 454
	}
	if rc > 2046 {
		return 2046
	}
	return rc
}

// LoadCustomDictYAML 从 Rime 兼容的 .dict.yaml 文件叠加自定义词条到 d 并完成索引重建。
func LoadCustomDictYAML(path string, d *Dict) (int, error) {
	return loadCustomDictYAMLOpts(path, d, true)
}

func loadCustomDictYAMLOpts(path string, d *Dict, finalize bool) (int, error) {
	if d == nil {
		return 0, errors.New("nativedict: nil Dict")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return parseCustomDictYAMLOpts(data, d, finalize)
}

// ParseCustomDictYAML 解析 Rime 兼容的 `word<TAB>pinyin[<TAB>weight]` YAML 词表并叠加到 d。
func ParseCustomDictYAML(data []byte, d *Dict) (int, error) {
	return parseCustomDictYAMLOpts(data, d, true)
}

// splitCustomDictTSVRow 解析单行自定义词典 TSV（词条<TAB>拼音[<TAB>权重]）。
// 第 0 列（词面）完整保留 '#'（支持 "#热搜"、"Issue #1"、"C#编程" 等词条无损往返）；
// 仅在第 1 列（拼音）或第 2 列（权重）及之后剥离行内 '#' 注释。
func splitCustomDictTSVRow(rawLine string) (word, pyStr, weightStr string, hasWeight bool, ok bool) {
	trimmedRight := strings.TrimRight(rawLine, "\r\n")
	parts := strings.Split(trimmedRight, "\t")
	if len(parts) < 2 {
		return "", "", "", false, false
	}
	word = strings.TrimSpace(parts[0])
	if word == "" || !utf8.ValidString(word) {
		return "", "", "", false, false
	}

	pyRaw := parts[1]
	commentInPinyin := false
	if idx := strings.IndexByte(pyRaw, '#'); idx >= 0 {
		pyRaw = pyRaw[:idx]
		commentInPinyin = true
	}
	pyStr = strings.TrimSpace(pyRaw)
	if pyStr == "" {
		return "", "", "", false, false
	}

	if !commentInPinyin && len(parts) >= 3 {
		wRaw := parts[2]
		if idx := strings.IndexByte(wRaw, '#'); idx >= 0 {
			wRaw = wRaw[:idx]
		}
		wRaw = strings.TrimSpace(wRaw)
		if wRaw != "" {
			weightStr = wRaw
			hasWeight = true
		}
	}
	return word, pyStr, weightStr, hasWeight, true
}

func parseYAMLWeight(raw string) int {
	const (
		defaultYAMLWeight = 150000
		maxYAMLWeight     = 1_000_000_000
	)
	wField := strings.TrimSpace(raw)
	if idx := strings.IndexByte(wField, '#'); idx >= 0 {
		wField = strings.TrimSpace(wField[:idx])
	}
	isPct := strings.HasSuffix(wField, "%")
	if isPct {
		wField = strings.TrimSpace(strings.TrimSuffix(wField, "%"))
	}
	if wField == "" {
		return defaultYAMLWeight
	}
	v, err := strconv.ParseFloat(wField, 64)
	if err != nil || math.IsNaN(v) {
		return defaultYAMLWeight
	}
	if math.IsInf(v, 1) {
		return maxYAMLWeight
	}
	if v <= 0 || math.IsInf(v, -1) {
		return defaultYAMLWeight
	}
	if isPct {
		scaled := v * 5000.0
		if scaled < 10000.0 {
			scaled = 10000.0
		}
		if scaled >= float64(maxYAMLWeight) {
			return maxYAMLWeight
		}
		return int(math.Round(scaled))
	}
	if v >= float64(maxYAMLWeight) {
		return maxYAMLWeight
	}
	w := int(math.Round(v))
	if w <= 0 {
		return 1
	}
	return w
}

func parseCustomDictYAMLOpts(data []byte, d *Dict, finalize bool) (int, error) {
	if d == nil {
		return 0, errors.New("nativedict: nil Dict")
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	lines := strings.Split(string(data), "\n")
	inHeader := false
	loaded := 0
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if line == "---" {
			inHeader = true
			continue
		}
		if line == "..." {
			inHeader = false
			continue
		}
		if inHeader {
			if strings.HasPrefix(line, "#") || !strings.Contains(rawLine, "\t") {
				continue
			}
		} else if strings.HasPrefix(line, "#") && !strings.Contains(rawLine, "\t") {
			continue
		}
		word, pyStr, weightStr, hasWeight, ok := splitCustomDictTSVRow(rawLine)
		if !ok {
			continue
		}
		syls := strings.Fields(pyStr)
		if len(syls) == 0 || len(syls) > 32 {
			continue
		}
		valid := true
		for i, sy := range syls {
			ns := NormalizeSyllable(sy)
			if ortho := orthographicUmlautOf(ns); ortho != "" && !sylSet[ns] {
				ns = ortho
			}
			if !sylSet[ns] {
				valid = false
				break
			}
			syls[i] = ns
		}
		if !valid {
			continue
		}
		weight := 150000
		if hasWeight {
			weight = parseYAMLWeight(weightStr)
		}
		rc := yamlWeightToRawCost(weight, utf8.RuneCountInString(word))
		bid := 0
		if d.bigram != nil {
			bid, _ = d.bigram.WordID(word)
		}
		if bid == 0 {
			bid, _ = d.LookupWordBigramID(word)
		}
		d.AddSysWord(word, syls, rc, bid)
		loaded++
	}
	if finalize && loaded > 0 {
		d.Finalize()
	}
	return loaded, nil
}

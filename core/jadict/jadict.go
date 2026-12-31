// Package jadict reads and writes Sora's front-coded Japanese dictionary
// format JDCT v1. The format is shared with the private reference data so an
// authorized package can be inspected offline and so public azooKey/NAIST
// builds can use the same validated container.
package jadict

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	Magic              = "JDCT"
	Version            = 1
	HeaderSize         = 128
	KeyRestartStride   = 64
	ValueRestartStride = 256
	MaxCost            = 0x7FFF
	maxFileSize        = 45 << 20

	kindValueRef  = 0
	kindHiragana  = 1
	kindKatakana  = 2
	maxKeyCount   = 4_000_000
	maxValueCount = 4_000_000
	maxTokenCount = 12_000_000
	maxPOSIDs     = 65536
	maxPOSPairs   = 65536
)

// Options select the profile transformation applied to stored token costs.
// The offset is removed before a cost reaches the decoder; v1 itself stores
// only 15-bit non-negative values.
type Options struct {
	WordCostOffset int64
}

// Entry is one validated token of one reading.
type Entry struct {
	Surface            string
	Cost               int64
	Lid                int
	Rid                int
	POS                string
	POSRight           string
	Reading            string
	SpellingCorrection bool
	Kind               uint8
}

// Stats reports the header counts and section sizes of a loaded dictionary.
type Stats struct {
	EntryCount          int
	KeyCount            int
	ValueCount          int
	POSStringCount      int
	POSPairCount        int
	KeyRestartCount     int
	ValueRestartCount   int
	KeyBlockBytes       uint64
	ValueBlockBytes     uint64
	TokenBlockBytes     uint64
	POSStringBlockBytes uint64
	POSPairBlockBytes   uint64
	FileSize            int
	WordCostOffset      int64
	MaxLid              int
	MaxRid              int
}

type tokenSpan struct {
	start, end uint32
}

type posPair struct {
	lid, rid int
}

type Dict struct {
	keys       []string
	values     []string
	tokens     []byte
	tokenSpans []tokenSpan
	posStrings []string
	posPairs   []posPair
	wordOffset int64
	stats      Stats
	path       string
}

type header struct {
	entryCount     uint32
	keyCount       uint32
	valueCount     uint32
	posStringCount uint32
	posPairCount   uint32
	keyOff         uint64
	keySize        uint64
	valueOff       uint64
	valueSize      uint64
	tokenOff       uint64
	tokenSize      uint64
	posStrOff      uint64
	posStrSize     uint64
	posPairOff     uint64
	posPairSize    uint64
}

func readFileLimited(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.Size() < HeaderSize || st.Size() > maxFileSize {
		return nil, fmt.Errorf("jadict: %s: file size %d outside [%d,%d]", path, st.Size(), HeaderSize, maxFileSize)
	}
	b := make([]byte, int(st.Size()))
	if _, err := io.ReadFull(f, b); err != nil {
		return nil, err
	}
	return b, nil
}

func u32(b []byte, off int) uint32 { return binary.LittleEndian.Uint32(b[off : off+4]) }
func u64(b []byte, off int) uint64 { return binary.LittleEndian.Uint64(b[off : off+8]) }

func parseHeader(b []byte) (header, error) {
	var h header
	if len(b) < HeaderSize {
		return h, fmt.Errorf("file smaller than %d-byte header", HeaderSize)
	}
	if string(b[0:4]) != Magic {
		return h, fmt.Errorf("bad magic %q", b[0:4])
	}
	if v := binary.LittleEndian.Uint16(b[4:6]); v != Version {
		return h, fmt.Errorf("unsupported format version %d", v)
	}
	if v := binary.LittleEndian.Uint16(b[6:8]); v != HeaderSize {
		return h, fmt.Errorf("unexpected header size %d", v)
	}
	if v := u32(b, 8); v != 0 {
		return h, fmt.Errorf("header flags %#x are not zero", v)
	}
	h.entryCount = u32(b, 0x0C)
	h.keyCount = u32(b, 0x10)
	h.valueCount = u32(b, 0x14)
	h.posStringCount = u32(b, 0x18)
	h.posPairCount = u32(b, 0x1C)
	if h.entryCount == 0 || h.keyCount == 0 || h.valueCount == 0 || h.posStringCount == 0 || h.posPairCount == 0 {
		return h, fmt.Errorf("header counts must be non-zero")
	}
	if h.entryCount < h.keyCount {
		return h, fmt.Errorf("entry count %d smaller than key count %d", h.entryCount, h.keyCount)
	}
	if uint64(h.entryCount) > maxTokenCount || h.keyCount > maxKeyCount || h.valueCount > maxValueCount ||
		h.posStringCount > maxPOSIDs || h.posPairCount > maxPOSPairs {
		return h, fmt.Errorf("header counts exceed implementation limits")
	}
	if v := u32(b, 0x20); v != KeyRestartStride {
		return h, fmt.Errorf("key restart stride %d", v)
	}
	if v := u32(b, 0x24); v != ValueRestartStride {
		return h, fmt.Errorf("value restart stride %d", v)
	}
	h.keyOff, h.keySize = u64(b, 0x28), u64(b, 0x30)
	h.valueOff, h.valueSize = u64(b, 0x38), u64(b, 0x40)
	h.tokenOff, h.tokenSize = u64(b, 0x48), u64(b, 0x50)
	h.posStrOff, h.posStrSize = u64(b, 0x58), u64(b, 0x60)
	h.posPairOff, h.posPairSize = u64(b, 0x68), u64(b, 0x70)
	if u64(b, 0x78) != 0 {
		return h, fmt.Errorf("reserved header word is not zero")
	}
	fileSize := uint64(len(b))
	if h.keyOff != HeaderSize {
		return h, fmt.Errorf("first section offset %d != %d", h.keyOff, HeaderSize)
	}
	secs := []struct {
		name string
		off  uint64
		size uint64
	}{
		{"key", h.keyOff, h.keySize},
		{"value", h.valueOff, h.valueSize},
		{"token", h.tokenOff, h.tokenSize},
		{"pos_string", h.posStrOff, h.posStrSize},
		{"pos_pair", h.posPairOff, h.posPairSize},
	}
	cursor := uint64(HeaderSize)
	for _, s := range secs {
		if s.off != cursor {
			return h, fmt.Errorf("%s section offset %d, want %d", s.name, s.off, cursor)
		}
		if s.size == 0 || s.off > fileSize || s.size > fileSize-s.off {
			return h, fmt.Errorf("%s section out of bounds", s.name)
		}
		cursor = s.off + s.size
	}
	if cursor != fileSize {
		return h, fmt.Errorf("sections end at %d, file is %d bytes", cursor, fileSize)
	}
	return h, nil
}

func decodeUTF16(units []uint16) (string, error) {
	for i := 0; i < len(units); i++ {
		u := units[i]
		if u >= 0xD800 && u <= 0xDBFF {
			if i+1 >= len(units) || units[i+1] < 0xDC00 || units[i+1] > 0xDFFF {
				return "", fmt.Errorf("unpaired high surrogate")
			}
			i++
		} else if u >= 0xDC00 && u <= 0xDFFF {
			return "", fmt.Errorf("unpaired low surrogate")
		}
	}
	return string(utf16.Decode(units)), nil
}

func frontCodedStrings(stream []byte, count uint32, stride uint32, restartOffsets []uint32, strict bool) ([]string, error) {
	wantRestarts := (uint64(count) + uint64(stride) - 1) / uint64(stride)
	if uint64(len(restartOffsets)) != wantRestarts {
		return nil, fmt.Errorf("restart count %d != expected %d", len(restartOffsets), wantRestarts)
	}
	if len(restartOffsets) > 0 && restartOffsets[0] != 0 {
		return nil, fmt.Errorf("first record restart is %d", restartOffsets[0])
	}
	out := make([]string, 0, count)
	var prevUnits []uint16
	var prevString string
	p := 0
	for i := uint32(0); i < count; i++ {
		if p >= len(stream) {
			return nil, fmt.Errorf("record %d truncated", i)
		}
		shared := int(stream[p])
		p++
		if p >= len(stream) {
			return nil, fmt.Errorf("record %d suffix length missing", i)
		}
		suffix := int(stream[p])
		p++
		if suffix == 0 {
			return nil, fmt.Errorf("record %d has empty suffix", i)
		}
		if i%stride == 0 {
			if restartOffsets[i/stride] != uint32(p-2) {
				return nil, fmt.Errorf("restart %d points at %d, want %d", i/stride, restartOffsets[i/stride], p-2)
			}
			if shared != 0 {
				return nil, fmt.Errorf("restart record %d has shared=%d", i, shared)
			}
		}
		if shared > len(prevUnits) {
			return nil, fmt.Errorf("record %d shared=%d exceeds previous length %d", i, shared, len(prevUnits))
		}
		if shared+suffix > 0xFFFF {
			return nil, fmt.Errorf("record %d length overflow", i)
		}
		need := 2 * suffix
		if need > len(stream)-p {
			return nil, fmt.Errorf("record %d suffix truncated", i)
		}
		units := make([]uint16, shared+suffix)
		copy(units, prevUnits[:shared])
		for j := 0; j < suffix; j++ {
			units[shared+j] = binary.LittleEndian.Uint16(stream[p+2*j : p+2*j+2])
		}
		p += need
		s, err := decodeUTF16(units)
		if err != nil {
			return nil, fmt.Errorf("record %d: %w", i, err)
		}
		if strings.IndexByte(s, 0) >= 0 {
			return nil, fmt.Errorf("record %d contains NUL", i)
		}
		if strict && i > 0 && !(s > prevString) {
			return nil, fmt.Errorf("records are not strictly ascending at %d", i)
		}
		out = append(out, s)
		prevUnits = units
		prevString = s
	}
	if p != len(stream) {
		return nil, fmt.Errorf("trailing %d bytes in front-coded stream", len(stream)-p)
	}
	return out, nil
}

func parseKeyBlock(block []byte, count uint32) (keys []string, tokenRestarts []uint32, err error) {
	if len(block) < 4 {
		return nil, nil, fmt.Errorf("key block too short")
	}
	restartCount := u32(block, 0)
	want := (uint64(count) + KeyRestartStride - 1) / KeyRestartStride
	if uint64(restartCount) != want {
		return nil, nil, fmt.Errorf("key restart count %d != want %d", restartCount, want)
	}
	tableEnd := 4 + 8*int(restartCount)
	if tableEnd > len(block) {
		return nil, nil, fmt.Errorf("key restart table truncated")
	}
	recOffsets := make([]uint32, restartCount)
	tokenRestarts = make([]uint32, restartCount)
	for i := 0; i < int(restartCount); i++ {
		recOffsets[i] = u32(block, 4+8*i)
		tokenRestarts[i] = u32(block, 4+8*i+4)
	}
	if restartCount > 0 {
		if recOffsets[0] != 0 || tokenRestarts[0] != 0 {
			return nil, nil, fmt.Errorf("first key restart is not (0,0)")
		}
		for i := 1; i < int(restartCount); i++ {
			if recOffsets[i] < recOffsets[i-1] || tokenRestarts[i] < tokenRestarts[i-1] {
				return nil, nil, fmt.Errorf("key restart offsets decrease at %d", i)
			}
		}
	}
	keys, err = frontCodedStrings(block[tableEnd:], count, KeyRestartStride, recOffsets, true)
	if err != nil {
		return nil, nil, fmt.Errorf("key block: %w", err)
	}
	return keys, tokenRestarts, nil
}

func parseValueBlock(block []byte, count uint32) ([]string, error) {
	if len(block) < 4 {
		return nil, fmt.Errorf("value block too short")
	}
	restartCount := u32(block, 0)
	want := (uint64(count) + ValueRestartStride - 1) / ValueRestartStride
	if uint64(restartCount) != want {
		return nil, fmt.Errorf("value restart count %d != want %d", restartCount, want)
	}
	tableEnd := 4 + 4*int(restartCount)
	if tableEnd > len(block) {
		return nil, fmt.Errorf("value restart table truncated")
	}
	offsets := make([]uint32, restartCount)
	for i := range offsets {
		offsets[i] = u32(block, 4+4*i)
	}
	values, err := frontCodedStrings(block[tableEnd:], count, ValueRestartStride, offsets, false)
	if err != nil {
		return nil, fmt.Errorf("value block: %w", err)
	}
	return values, nil
}

func parsePOSStrings(block []byte, want uint32) ([]string, error) {
	if len(block) < 4 {
		return nil, fmt.Errorf("POS string block too short")
	}
	count := u32(block, 0)
	if count != want {
		return nil, fmt.Errorf("POS string count %d != header %d", count, want)
	}
	p := 4
	out := make([]string, 0, count)
	for i := uint32(0); i < count; i++ {
		end := bytes.IndexByte(block[p:], 0)
		if end < 0 {
			return nil, fmt.Errorf("POS string %d is not NUL terminated", i)
		}
		s := string(block[p : p+end])
		if !utf8.ValidString(s) {
			return nil, fmt.Errorf("POS string %d is invalid UTF-8", i)
		}
		out = append(out, s)
		p += end + 1
	}
	if p != len(block) {
		return nil, fmt.Errorf("POS string block has %d trailing bytes", len(block)-p)
	}
	return out, nil
}

func parsePOSPairs(block []byte, want uint32, posStringCount int) ([]posPair, error) {
	if len(block) < 4 {
		return nil, fmt.Errorf("POS pair block too short")
	}
	count := u32(block, 0)
	if count != want {
		return nil, fmt.Errorf("POS pair count %d != header %d", count, want)
	}
	if uint64(len(block)) != 4+4*uint64(count) {
		return nil, fmt.Errorf("POS pair block size %d != %d", len(block), 4+4*uint64(count))
	}
	out := make([]posPair, count)
	for i := uint32(0); i < count; i++ {
		lid := int(binary.LittleEndian.Uint16(block[4+4*i : 4+4*i+2]))
		rid := int(binary.LittleEndian.Uint16(block[4+4*i+2 : 4+4*i+4]))
		if lid >= posStringCount || rid >= posStringCount {
			return nil, fmt.Errorf("POS pair %d references out-of-range id (%d,%d)", i, lid, rid)
		}
		out[i] = posPair{lid: lid, rid: rid}
	}
	return out, nil
}

func subInt64(a, b int64) (int64, bool) {
	if b > 0 && a < -1<<63+b {
		return 0, false
	}
	if b < 0 && a > 1<<63-1+b {
		return 0, false
	}
	return a - b, true
}

type tokenInfo struct {
	entry      Entry
	storedCost uint32
	kind       uint8
	valueRef   uint32
	hasValue   bool
	pairIdx    int
	spell      bool
	isLast     bool
}

type tokenDecoder struct {
	values     []string
	posPairs   []posPair
	posStrings []string
	wordOffset int64
}

func (d *tokenDecoder) decode(block []byte, p int, reading string) (tokenInfo, int, error) {
	var info tokenInfo
	if p < 0 || p >= len(block) {
		return info, p, fmt.Errorf("token record missing")
	}
	flags := block[p]
	p++
	if flags&0xF0 != 0 {
		return info, p, fmt.Errorf("reserved token flag bits %#x", flags&0xF0)
	}
	info.isLast = flags&0x01 != 0
	info.spell = flags&0x02 != 0
	kind := (flags >> 2) & 0x03
	if kind == 3 {
		return info, p, fmt.Errorf("reserved token kind 3")
	}
	info.kind = kind
	if p >= len(block) {
		return info, p, fmt.Errorf("token POS index missing")
	}
	posIdx := int(block[p])
	p++
	if posIdx == 255 {
		if len(block)-p < 2 {
			return info, p, fmt.Errorf("token POS escape truncated")
		}
		posIdx = int(binary.LittleEndian.Uint16(block[p : p+2]))
		p += 2
	}
	if posIdx >= len(d.posPairs) {
		return info, p, fmt.Errorf("token POS pair %d out of range", posIdx)
	}
	info.pairIdx = posIdx
	cost, n := binary.Uvarint(block[p:])
	if n <= 0 || cost > MaxCost {
		return info, p, fmt.Errorf("token cost invalid")
	}
	p += n
	info.storedCost = uint32(cost)
	var surface string
	switch kind {
	case kindValueRef:
		ref, n := binary.Uvarint(block[p:])
		if n <= 0 || ref >= uint64(len(d.values)) {
			return info, p, fmt.Errorf("token value reference invalid")
		}
		p += n
		info.hasValue = true
		info.valueRef = uint32(ref)
		surface = d.values[ref]
	case kindHiragana:
		surface = reading
	case kindKatakana:
		surface = hiraganaToKatakana(reading)
	}
	costDecoded, ok := subInt64(int64(info.storedCost), d.wordOffset)
	if !ok {
		return info, p, fmt.Errorf("word cost offset overflow")
	}
	pair := d.posPairs[posIdx]
	info.entry = Entry{
		Surface:            surface,
		Cost:               costDecoded,
		Lid:                pair.lid,
		Rid:                pair.rid,
		POS:                d.posStrings[pair.lid],
		POSRight:           d.posStrings[pair.rid],
		Reading:            reading,
		SpellingCorrection: info.spell,
		Kind:               kind,
	}
	return info, p, nil
}

func hiraganaToKatakana(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r >= 0x3041 && r <= 0x3096 {
			r += 0x60
		}
		out = append(out, r)
	}
	return string(out)
}

func compareTokenInfo(a, b tokenInfo) int {
	if a.storedCost != b.storedCost {
		if a.storedCost < b.storedCost {
			return -1
		}
		return 1
	}
	if a.entry.Lid != b.entry.Lid {
		if a.entry.Lid < b.entry.Lid {
			return -1
		}
		return 1
	}
	if a.entry.Rid != b.entry.Rid {
		if a.entry.Rid < b.entry.Rid {
			return -1
		}
		return 1
	}
	if a.kind != b.kind {
		if a.kind < b.kind {
			return -1
		}
		return 1
	}
	if a.entry.Surface != b.entry.Surface {
		return strings.Compare(a.entry.Surface, b.entry.Surface)
	}
	if a.spell != b.spell {
		if !a.spell {
			return -1
		}
		return 1
	}
	return 0
}

// sectionSlice returns a checked byte slice for a header section.
func sectionSlice(b []byte, off, size uint64) ([]byte, error) {
	if off > uint64(len(b)) || size > uint64(len(b))-off {
		return nil, fmt.Errorf("section out of bounds")
	}
	return b[int(off):int(off+size)], nil
}

// Load reads a jadict with stored costs unchanged. Use LoadWithOptions with
// WordCostOffset when the build stored offset-encoded costs (for example
// NAIST-jdic's negative word costs shifted by +4381).
func Load(path string) (*Dict, error) {
	return LoadWithOptions(path, Options{})
}

func LoadWithOptions(path string, opts Options) (*Dict, error) {
	b, err := readFileLimited(path)
	if err != nil {
		return nil, err
	}
	h, err := parseHeader(b)
	if err != nil {
		return nil, fmt.Errorf("jadict: %s: %w", path, err)
	}
	keyBlock, err := sectionSlice(b, h.keyOff, h.keySize)
	if err != nil {
		return nil, fmt.Errorf("jadict: key section: %w", err)
	}
	valueBlock, err := sectionSlice(b, h.valueOff, h.valueSize)
	if err != nil {
		return nil, fmt.Errorf("jadict: value section: %w", err)
	}
	tokenBlock, err := sectionSlice(b, h.tokenOff, h.tokenSize)
	if err != nil {
		return nil, fmt.Errorf("jadict: token section: %w", err)
	}
	posStrBlock, err := sectionSlice(b, h.posStrOff, h.posStrSize)
	if err != nil {
		return nil, fmt.Errorf("jadict: POS string section: %w", err)
	}
	posPairBlock, err := sectionSlice(b, h.posPairOff, h.posPairSize)
	if err != nil {
		return nil, fmt.Errorf("jadict: POS pair section: %w", err)
	}
	keys, tokenRestarts, err := parseKeyBlock(keyBlock, h.keyCount)
	if err != nil {
		return nil, fmt.Errorf("jadict: %s: %w", path, err)
	}
	values, err := parseValueBlock(valueBlock, h.valueCount)
	if err != nil {
		return nil, fmt.Errorf("jadict: %s: %w", path, err)
	}
	posStrings, err := parsePOSStrings(posStrBlock, h.posStringCount)
	if err != nil {
		return nil, fmt.Errorf("jadict: %s: %w", path, err)
	}
	posPairs, err := parsePOSPairs(posPairBlock, h.posPairCount, len(posStrings))
	if err != nil {
		return nil, fmt.Errorf("jadict: %s: %w", path, err)
	}
	dec := &tokenDecoder{values: values, posPairs: posPairs, posStrings: posStrings, wordOffset: opts.WordCostOffset}
	spans := make([]tokenSpan, h.keyCount)
	valueRefs := make([]uint32, h.valueCount)
	pairRefs := make([]uint32, h.posPairCount)
	tokenCount := 0
	maxLid, maxRid := -1, -1
	p := 0
	for keyIdx, key := range keys {
		start := p
		var prev tokenInfo
		havePrev := false
		for {
			if p >= len(tokenBlock) {
				return nil, fmt.Errorf("jadict: %s: token group %d is not terminated", path, keyIdx)
			}
			info, next, err := dec.decode(tokenBlock, p, key)
			if err != nil {
				return nil, fmt.Errorf("jadict: %s: token group %d: %w", path, keyIdx, err)
			}
			p = next
			if havePrev && compareTokenInfo(prev, info) > 0 {
				return nil, fmt.Errorf("jadict: %s: tokens out of order in key %d", path, keyIdx)
			}
			prev = info
			havePrev = true
			tokenCount++
			if info.entry.Lid > maxLid {
				maxLid = info.entry.Lid
			}
			if info.entry.Rid > maxRid {
				maxRid = info.entry.Rid
			}
			if tokenCount > int(h.entryCount) {
				return nil, fmt.Errorf("jadict: %s: token count exceeds header", path)
			}
			pairRefs[info.pairIdx]++
			if info.hasValue {
				valueRefs[info.valueRef]++
			}
			if info.isLast {
				break
			}
		}
		spans[keyIdx] = tokenSpan{start: uint32(start), end: uint32(p)}
		if keyIdx%KeyRestartStride == 0 && tokenRestarts[keyIdx/KeyRestartStride] != uint32(start) {
			return nil, fmt.Errorf("jadict: %s: key restart token offset mismatch at key %d", path, keyIdx)
		}
	}
	if tokenCount != int(h.entryCount) {
		return nil, fmt.Errorf("jadict: %s: token count %d != header %d", path, tokenCount, h.entryCount)
	}
	if p != len(tokenBlock) {
		return nil, fmt.Errorf("jadict: %s: token section has trailing bytes", path)
	}
	for i := 1; i < len(valueRefs); i++ {
		if valueRefs[i-1] < valueRefs[i] || valueRefs[i-1] == valueRefs[i] && !(values[i-1] < values[i]) {
			return nil, fmt.Errorf("jadict: %s: value block order invalid at %d", path, i)
		}
	}
	for i := 1; i < len(pairRefs); i++ {
		if pairRefs[i-1] < pairRefs[i] {
			return nil, fmt.Errorf("jadict: %s: POS pair order invalid at %d", path, i)
		}
		if pairRefs[i-1] == pairRefs[i] {
			a, b := posPairs[i-1], posPairs[i]
			if a.lid > b.lid || a.lid == b.lid && a.rid >= b.rid {
				return nil, fmt.Errorf("jadict: %s: POS pair tie order invalid at %d", path, i)
			}
		}
	}
	if tokenRestarts[0] != 0 {
		return nil, fmt.Errorf("jadict: %s: first token restart is not zero", path)
	}
	tokenCopy := append([]byte(nil), tokenBlock...)
	d := &Dict{
		keys:       keys,
		values:     values,
		tokens:     tokenCopy,
		tokenSpans: spans,
		posStrings: posStrings,
		posPairs:   posPairs,
		wordOffset: opts.WordCostOffset,
		path:       path,
		stats: Stats{
			EntryCount:          int(h.entryCount),
			KeyCount:            int(h.keyCount),
			ValueCount:          int(h.valueCount),
			POSStringCount:      int(h.posStringCount),
			POSPairCount:        int(h.posPairCount),
			KeyRestartCount:     len(tokenRestarts),
			ValueRestartCount:   int((uint64(h.valueCount) + ValueRestartStride - 1) / ValueRestartStride),
			KeyBlockBytes:       h.keySize,
			ValueBlockBytes:     h.valueSize,
			TokenBlockBytes:     h.tokenSize,
			POSStringBlockBytes: h.posStrSize,
			POSPairBlockBytes:   h.posPairSize,
			FileSize:            len(b),
			WordCostOffset:      opts.WordCostOffset,
			MaxLid:              maxLid,
			MaxRid:              maxRid,
		},
	}
	return d, nil
}

// Lookup returns all tokens of an exact reading in stored token order. The
// returned slice and entries are freshly allocated and safe to mutate.
func (d *Dict) Lookup(reading string) []Entry {
	if d == nil || len(d.keys) == 0 || d.tokens == nil {
		return nil
	}
	i := sort.Search(len(d.keys), func(i int) bool { return d.keys[i] >= reading })
	if i >= len(d.keys) || d.keys[i] != reading {
		return nil
	}
	span := d.tokenSpans[i]
	dec := &tokenDecoder{values: d.values, posPairs: d.posPairs, posStrings: d.posStrings, wordOffset: d.wordOffset}
	p := int(span.start)
	end := int(span.end)
	var out []Entry
	for p < end {
		info, next, err := dec.decode(d.tokens, p, reading)
		if err != nil {
			return nil
		}
		p = next
		out = append(out, info.entry)
		if info.isLast {
			break
		}
	}
	return out
}

// Path returns the path the dictionary was loaded from.
func (d *Dict) Path() string {
	if d == nil {
		return ""
	}
	return d.path
}

// Stats returns header counts and section sizes captured at load time.
func (d *Dict) Stats() Stats {
	if d == nil {
		return Stats{}
	}
	return d.stats
}

// FileSize returns the encoded file size in bytes.
func (d *Dict) FileSize() int {
	if d == nil {
		return 0
	}
	return d.stats.FileSize
}

// Close releases dictionary memory. Lookup returns nil afterwards.
func (d *Dict) Close() error {
	if d == nil {
		return nil
	}
	d.keys = nil
	d.values = nil
	d.tokens = nil
	d.tokenSpans = nil
	d.posStrings = nil
	d.posPairs = nil
	return nil
}

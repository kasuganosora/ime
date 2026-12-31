// Package jadict reads and writes Sora's front-coded Japanese dictionary
// format JDCT v1. Loaded dictionaries map the binary container read-only via
// internal/mmap and serve exact and prefix lookups directly from the restart
// indexes without inflating all keys or values onto the Go heap.
package jadict

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/kasuganosora/ime/internal/kana"
	"github.com/kasuganosora/ime/internal/mmap"
	"github.com/kasuganosora/ime/internal/safeint"
)

const (
	Magic              = "JDCT"
	Version            = 1
	HeaderSize         = 128
	KeyRestartStride   = 64
	ValueRestartStride = 256
	MaxCost            = 0x7FFF
	maxFileSize        = 128 << 20

	kindValueRef  = 0
	kindHiragana  = 1
	kindKatakana  = 2
	maxKeyCount   = 4_000_000
	maxValueCount = 4_000_000
	maxTokenCount = 12_000_000
	maxPOSIDs     = 65536
	maxPOSPairs   = 65536

	hotValueCacheLimit = 4096
	coldValCacheSize   = 4096
	coldValCacheMask   = coldValCacheSize - 1
)

// Options select the profile transformation applied to stored token costs.
// The offset is removed before a cost reaches the decoder; v1 itself stores
// only 15-bit non-negative values.
type Options struct {
	WordCostOffset int64
	// FastVerify skips the upfront full-stream key/value/token scan when the
	// caller has already authenticated the dictionary bytes (for example via
	// manifest SHA-256). Header, section bounds, restart table monotonicity,
	// restart keys, top frequent values, POS tables, and word cost bounds are
	// still verified at load time.
	FastVerify bool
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

// PrefixHit holds one reading matching a prefix search and its decoded tokens.
type PrefixHit struct {
	Reading string
	Entries []Entry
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

type posPair struct {
	lid, rid int
}

type cachedValue struct {
	ref uint32
	s   string
}

// Dict is a read-only, mmap-backed JDCT v1 dictionary. All query methods and
// Close are safe for concurrent use; RWMutex guarantees mapped pages are never
// unmapped while a lookup is in flight.
type Dict struct {
	mu           sync.RWMutex
	closed       bool
	raw          []byte
	mapped       bool
	keyRecs      []byte
	valRecs      []byte
	tokBlock     []byte
	keyCount     uint32
	valCount     uint32
	keyRestarts  []uint32
	tokRestarts  []uint32
	valRestarts  []uint32
	restartKeys  []string
	hotValues    []string
	coldValCache [coldValCacheSize]atomic.Pointer[cachedValue]
	posStrings   []string
	posPairs     []posPair
	wordOffset   int64
	stats        Stats
	path         string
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

// decodeUTF16Into decodes validated UTF-16 code units into dst without heap
// allocations when dst has capacity >= 3*len(units).
func decodeUTF16Into(dst []byte, units []uint16) ([]byte, error) {
	dst = dst[:0]
	for i := 0; i < len(units); i++ {
		u := units[i]
		var r rune
		if u >= 0xD800 && u <= 0xDBFF {
			if i+1 >= len(units) || units[i+1] < 0xDC00 || units[i+1] > 0xDFFF {
				return nil, fmt.Errorf("unpaired high surrogate")
			}
			r = utf16.DecodeRune(rune(u), rune(units[i+1]))
			i++
		} else if u >= 0xDC00 && u <= 0xDFFF {
			return nil, fmt.Errorf("unpaired low surrogate")
		} else {
			r = rune(u)
		}
		if r == 0 {
			return nil, fmt.Errorf("contains NUL")
		}
		dst = utf8.AppendRune(dst, r)
	}
	return dst, nil
}

// decodeFrontRecord reads one front-coded record from stream at p into unitsBuf,
// keeping unitsBuf[:shared] from the previous record.
func decodeFrontRecord(stream []byte, p int, unitsBuf []uint16, prevLen int) (newLen int, shared int, nextP int, err error) {
	if p >= len(stream) {
		return 0, 0, p, fmt.Errorf("record truncated")
	}
	shared = int(stream[p])
	p++
	if p >= len(stream) {
		return 0, 0, p, fmt.Errorf("suffix length missing")
	}
	suffix := int(stream[p])
	p++
	if suffix == 0 {
		return 0, 0, p, fmt.Errorf("empty suffix")
	}
	if shared > prevLen {
		return 0, 0, p, fmt.Errorf("shared=%d exceeds previous length %d", shared, prevLen)
	}
	total := shared + suffix
	if total > 0xFFFF || total > len(unitsBuf) {
		return 0, 0, p, fmt.Errorf("length %d overflow", total)
	}
	need := 2 * suffix
	if need > len(stream)-p {
		return 0, 0, p, fmt.Errorf("suffix truncated")
	}
	for j := 0; j < suffix; j++ {
		unitsBuf[shared+j] = binary.LittleEndian.Uint16(stream[p+2*j : p+2*j+2])
	}
	return total, shared, p + need, nil
}

// frontCodedStrings decodes a front-coded stream into a slice of strings (used
// by tests and callers requiring materialized strings).
func frontCodedStrings(stream []byte, count uint32, stride uint32, restartOffsets []uint32, strict bool) ([]string, error) {
	wantRestarts := (uint64(count) + uint64(stride) - 1) / uint64(stride)
	if uint64(len(restartOffsets)) != wantRestarts {
		return nil, fmt.Errorf("restart count %d != expected %d", len(restartOffsets), wantRestarts)
	}
	if len(restartOffsets) > 0 && restartOffsets[0] != 0 {
		return nil, fmt.Errorf("first record restart is %d", restartOffsets[0])
	}
	if uint64(len(stream)) < 4*uint64(count) {
		return nil, fmt.Errorf("front-coded stream too short (%d bytes) for %d records", len(stream), count)
	}
	out := make([]string, 0, count)
	var unitsBuf [512]uint16
	var utf8Buf [1536]byte
	prevLen := 0
	var prevString string
	p := 0
	for i := uint32(0); i < count; i++ {
		recStart := p
		newLen, shared, nextP, err := decodeFrontRecord(stream, p, unitsBuf[:], prevLen)
		if err != nil {
			return nil, fmt.Errorf("record %d: %w", i, err)
		}
		if i%stride == 0 {
			if restartOffsets[i/stride] != uint32(recStart) {
				return nil, fmt.Errorf("restart %d points at %d, want %d", i/stride, restartOffsets[i/stride], recStart)
			}
			if shared != 0 {
				return nil, fmt.Errorf("restart record %d has shared=%d", i, shared)
			}
		}
		decoded, err := decodeUTF16Into(utf8Buf[:0], unitsBuf[:newLen])
		if err != nil {
			return nil, fmt.Errorf("record %d: %w", i, err)
		}
		s := string(decoded)
		if strict && i > 0 && !(s > prevString) {
			return nil, fmt.Errorf("records are not strictly ascending at %d", i)
		}
		out = append(out, s)
		prevLen = newLen
		prevString = s
		p = nextP
	}
	if p != len(stream) {
		return nil, fmt.Errorf("trailing %d bytes in front-coded stream", len(stream)-p)
	}
	return out, nil
}

// validateFrontCodedStream validates an entire front-coded stream with zero
// per-entry heap allocations.
func validateFrontCodedStream(stream []byte, count uint32, stride uint32, restartOffsets []uint32, strict bool) error {
	wantRestarts := (uint64(count) + uint64(stride) - 1) / uint64(stride)
	if uint64(len(restartOffsets)) != wantRestarts {
		return fmt.Errorf("restart count %d != expected %d", len(restartOffsets), wantRestarts)
	}
	if len(restartOffsets) > 0 && restartOffsets[0] != 0 {
		return fmt.Errorf("first record restart is %d", restartOffsets[0])
	}
	if uint64(len(stream)) < 4*uint64(count) {
		return fmt.Errorf("front-coded stream too short (%d bytes) for %d records", len(stream), count)
	}
	var unitsBuf [512]uint16
	var curUTF8, prevUTF8 [1536]byte
	prevLen := 0
	prevUTF8Len := 0
	p := 0
	for i := uint32(0); i < count; i++ {
		recStart := p
		newLen, shared, nextP, err := decodeFrontRecord(stream, p, unitsBuf[:], prevLen)
		if err != nil {
			return fmt.Errorf("record %d: %w", i, err)
		}
		if i%stride == 0 {
			if restartOffsets[i/stride] != uint32(recStart) {
				return fmt.Errorf("restart %d points at %d, want %d", i/stride, restartOffsets[i/stride], recStart)
			}
			if shared != 0 {
				return fmt.Errorf("restart record %d has shared=%d", i, shared)
			}
		}
		decoded, err := decodeUTF16Into(curUTF8[:0], unitsBuf[:newLen])
		if err != nil {
			return fmt.Errorf("record %d: %w", i, err)
		}
		if strict && i > 0 && bytes.Compare(decoded, prevUTF8[:prevUTF8Len]) <= 0 {
			return fmt.Errorf("records are not strictly ascending at %d", i)
		}
		prevUTF8Len = copy(prevUTF8[:], decoded)
		prevLen = newLen
		p = nextP
	}
	if p != len(stream) {
		return fmt.Errorf("trailing %d bytes in front-coded stream", len(stream)-p)
	}
	return nil
}

func parseKeyBlockIndex(block []byte, count uint32, fastVerify bool) (recOffsets []uint32, tokenRestarts []uint32, recStream []byte, err error) {
	if len(block) < 4 {
		return nil, nil, nil, fmt.Errorf("key block too short")
	}
	restartCount := u32(block, 0)
	want := (uint64(count) + KeyRestartStride - 1) / KeyRestartStride
	if uint64(restartCount) != want {
		return nil, nil, nil, fmt.Errorf("key restart count %d != want %d", restartCount, want)
	}
	tableEnd := 4 + 8*uint64(restartCount)
	if tableEnd > uint64(len(block)) {
		return nil, nil, nil, fmt.Errorf("key restart table truncated")
	}
	recOffsets = make([]uint32, restartCount)
	tokenRestarts = make([]uint32, restartCount)
	for i := 0; i < int(restartCount); i++ {
		recOffsets[i] = u32(block, 4+8*i)
		tokenRestarts[i] = u32(block, 4+8*i+4)
	}
	recStream = block[int(tableEnd):]
	if uint64(len(recStream)) < 4*uint64(count) {
		return nil, nil, nil, fmt.Errorf("key block: front-coded stream too short (%d bytes) for %d records", len(recStream), count)
	}
	if restartCount > 0 {
		if recOffsets[0] != 0 || tokenRestarts[0] != 0 {
			return nil, nil, nil, fmt.Errorf("first key restart is not (0,0)")
		}
		for i := 1; i < int(restartCount); i++ {
			if recOffsets[i] < recOffsets[i-1] || tokenRestarts[i] < tokenRestarts[i-1] {
				return nil, nil, nil, fmt.Errorf("key restart offsets decrease at %d", i)
			}
		}
		if int(recOffsets[restartCount-1]) >= len(recStream) {
			return nil, nil, nil, fmt.Errorf("key restart offset out of bounds")
		}
	}
	if !fastVerify {
		if err := validateFrontCodedStream(recStream, count, KeyRestartStride, recOffsets, true); err != nil {
			return nil, nil, nil, fmt.Errorf("key block: %w", err)
		}
	}
	return recOffsets, tokenRestarts, recStream, nil
}

func parseValueBlockIndex(block []byte, count uint32, fastVerify bool) (offsets []uint32, recStream []byte, err error) {
	if len(block) < 4 {
		return nil, nil, fmt.Errorf("value block too short")
	}
	restartCount := u32(block, 0)
	want := (uint64(count) + ValueRestartStride - 1) / ValueRestartStride
	if uint64(restartCount) != want {
		return nil, nil, fmt.Errorf("value restart count %d != want %d", restartCount, want)
	}
	tableEnd := 4 + 4*uint64(restartCount)
	if tableEnd > uint64(len(block)) {
		return nil, nil, fmt.Errorf("value restart table truncated")
	}
	offsets = make([]uint32, restartCount)
	for i := range offsets {
		offsets[i] = u32(block, 4+4*i)
	}
	recStream = block[int(tableEnd):]
	if uint64(len(recStream)) < 4*uint64(count) {
		return nil, nil, fmt.Errorf("value block: front-coded stream too short (%d bytes) for %d records", len(recStream), count)
	}
	if restartCount > 0 {
		if offsets[0] != 0 {
			return nil, nil, fmt.Errorf("value block: first record restart is %d", offsets[0])
		}
		for i := 1; i < int(restartCount); i++ {
			if offsets[i] < offsets[i-1] {
				return nil, nil, fmt.Errorf("value restart offsets decrease at %d", i)
			}
		}
		if int(offsets[restartCount-1]) >= len(recStream) {
			return nil, nil, fmt.Errorf("value restart offset out of bounds")
		}
	}
	if !fastVerify {
		if err := validateFrontCodedStream(recStream, count, ValueRestartStride, offsets, false); err != nil {
			return nil, nil, fmt.Errorf("value block: %w", err)
		}
	}
	return offsets, recStream, nil
}

func decodeRestartKeys(keyRecs []byte, keyRestarts []uint32) ([]string, error) {
	out := make([]string, len(keyRestarts))
	var unitsBuf [512]uint16
	var utf8Buf [1536]byte
	for i, off := range keyRestarts {
		n, shared, _, err := decodeFrontRecord(keyRecs, int(off), unitsBuf[:], 0)
		if err != nil {
			return nil, fmt.Errorf("key restart %d: %w", i, err)
		}
		if shared != 0 {
			return nil, fmt.Errorf("key restart %d has shared=%d", i, shared)
		}
		decoded, err := decodeUTF16Into(utf8Buf[:0], unitsBuf[:n])
		if err != nil {
			return nil, fmt.Errorf("key restart %d: %w", i, err)
		}
		s := string(decoded)
		if i > 0 && !(s > out[i-1]) {
			return nil, fmt.Errorf("key restarts not strictly ascending at %d", i)
		}
		out[i] = s
	}
	return out, nil
}

func decodeHotValues(valRecs []byte, valRestarts []uint32, valCount uint32) ([]string, error) {
	limit := int(valCount)
	if limit > hotValueCacheLimit {
		limit = hotValueCacheLimit
	}
	out := make([]string, limit)
	var unitsBuf [512]uint16
	var utf8Buf [1536]byte
	p := 0
	prevLen := 0
	for i := 0; i < limit; i++ {
		recStart := p
		newLen, shared, nextP, err := decodeFrontRecord(valRecs, p, unitsBuf[:], prevLen)
		if err != nil {
			return nil, fmt.Errorf("hot value %d: %w", i, err)
		}
		if i%ValueRestartStride == 0 {
			if valRestarts[i/ValueRestartStride] != uint32(recStart) {
				return nil, fmt.Errorf("value restart %d points at %d, want %d", i/ValueRestartStride, valRestarts[i/ValueRestartStride], recStart)
			}
			if shared != 0 {
				return nil, fmt.Errorf("value restart %d has shared=%d", i, shared)
			}
		}
		decoded, err := decodeUTF16Into(utf8Buf[:0], unitsBuf[:newLen])
		if err != nil {
			return nil, fmt.Errorf("hot value %d: %w", i, err)
		}
		out[i] = string(decoded)
		prevLen = newLen
		p = nextP
	}
	return out, nil
}

// encodeUTF16Fast encodes s into dst as BMP UTF-16 code units when every rune
// is below 0xD800. Under that precondition, lexicographical comparison against
// any valid UTF-16 sequence has identical ordering to UTF-8 comparison.
func encodeUTF16Fast(s string, dst []uint16) (int, bool) {
	n := 0
	for _, r := range s {
		if r >= 0xD800 || n >= len(dst) {
			return 0, false
		}
		dst[n] = uint16(r)
		n++
	}
	return n, true
}

func compareUTF16Slices(a, b []uint16) int {
	minLen := len(a)
	if len(b) < minLen {
		minLen = len(b)
	}
	for i := 0; i < minLen; i++ {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}

func hasUTF16Prefix(s, prefix []uint16) bool {
	if len(s) < len(prefix) {
		return false
	}
	for i := range prefix {
		if s[i] != prefix[i] {
			return false
		}
	}
	return true
}

func parsePOSStrings(block []byte, want uint32) ([]string, error) {
	if len(block) < 4 {
		return nil, fmt.Errorf("POS string block too short")
	}
	count := u32(block, 0)
	if count != want {
		return nil, fmt.Errorf("POS string count %d != header %d", count, want)
	}
	if uint64(len(block)-4) < uint64(count) {
		return nil, fmt.Errorf("POS string block too short (%d bytes) for %d strings", len(block)-4, count)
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

type rawToken struct {
	storedCost uint32
	kind       uint8
	valueRef   uint32
	hasValue   bool
	pairIdx    int
	lid, rid   int
	spell      bool
	isLast     bool
}

func decodeRawToken(block []byte, p int, posPairs []posPair, valCount uint32) (rawToken, int, error) {
	var info rawToken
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
	if posIdx >= len(posPairs) {
		return info, p, fmt.Errorf("token POS pair %d out of range", posIdx)
	}
	info.pairIdx = posIdx
	info.lid = posPairs[posIdx].lid
	info.rid = posPairs[posIdx].rid
	cost, n := binary.Uvarint(block[p:])
	if n <= 0 || cost > MaxCost {
		return info, p, fmt.Errorf("token cost invalid")
	}
	p += n
	info.storedCost = uint32(cost)
	if kind == kindValueRef {
		ref, n := binary.Uvarint(block[p:])
		if n <= 0 || ref >= uint64(valCount) {
			return info, p, fmt.Errorf("token value reference invalid")
		}
		p += n
		info.hasValue = true
		info.valueRef = uint32(ref)
	}
	return info, p, nil
}

// skipTokenGroup advances p past one complete token group (ending at isLast).
func skipTokenGroup(block []byte, p int) (int, bool) {
	for p < len(block) {
		flags := block[p]
		p++
		if p >= len(block) {
			return p, false
		}
		posIdx := block[p]
		p++
		if posIdx == 255 {
			p += 2
			if p > len(block) {
				return p, false
			}
		}
		_, n := binary.Uvarint(block[p:])
		if n <= 0 {
			return p, false
		}
		p += n
		if ((flags >> 2) & 0x03) == kindValueRef {
			_, n2 := binary.Uvarint(block[p:])
			if n2 <= 0 {
				return p, false
			}
			p += n2
		}
		if flags&0x01 != 0 {
			return p, true
		}
	}
	return p, false
}

// decodeValueAt decodes value ordinal idx from the front-coded value stream
// into a newly allocated UTF-8 string using stack buffers during the block scan.
func decodeValueAt(valRecs []byte, valRestarts []uint32, idx uint32) (string, error) {
	block := idx / ValueRestartStride
	off := idx % ValueRestartStride
	p := int(valRestarts[block])
	var unitsBuf [512]uint16
	prevLen := 0
	for i := uint32(0); i <= off; i++ {
		var err error
		prevLen, _, p, err = decodeFrontRecord(valRecs, p, unitsBuf[:], prevLen)
		if err != nil {
			return "", err
		}
	}
	var utf8Buf [1536]byte
	decoded, err := decodeUTF16Into(utf8Buf[:0], unitsBuf[:prevLen])
	if err != nil {
		return "", err
	}
	return string(decoded), nil
}

func compareRawTokenWithSurface(a rawToken, aSurf string, b rawToken, bSurf string) int {
	if a.storedCost != b.storedCost {
		if a.storedCost < b.storedCost {
			return -1
		}
		return 1
	}
	if a.lid != b.lid {
		if a.lid < b.lid {
			return -1
		}
		return 1
	}
	if a.rid != b.rid {
		if a.rid < b.rid {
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
	if aSurf != bSurf {
		return strings.Compare(aSurf, bSurf)
	}
	if a.spell != b.spell {
		if !a.spell {
			return -1
		}
		return 1
	}
	return 0
}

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
	b, mapped, err := mmap.ReadOnly(path)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = mmap.Unmap(b, mapped)
		}
	}()
	if len(b) < HeaderSize || len(b) > maxFileSize {
		return nil, fmt.Errorf("jadict: %s: file size %d outside [%d,%d]", path, len(b), HeaderSize, maxFileSize)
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
	keyRestarts, tokRestarts, keyRecs, err := parseKeyBlockIndex(keyBlock, h.keyCount, opts.FastVerify)
	if err != nil {
		return nil, fmt.Errorf("jadict: %s: %w", path, err)
	}
	valRestarts, valRecs, err := parseValueBlockIndex(valueBlock, h.valueCount, opts.FastVerify)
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
	if tokRestarts[0] != 0 || int(tokRestarts[len(tokRestarts)-1]) >= len(tokenBlock) {
		return nil, fmt.Errorf("jadict: %s: token restart table out of bounds", path)
	}

	maxLid, maxRid := -1, -1
	if opts.FastVerify {
		if _, ok := safeint.Sub64(0, opts.WordCostOffset); !ok {
			return nil, fmt.Errorf("jadict: %s: word cost offset overflow", path)
		}
		if _, ok := safeint.Sub64(MaxCost, opts.WordCostOffset); !ok {
			return nil, fmt.Errorf("jadict: %s: word cost offset overflow", path)
		}
		for _, pp := range posPairs {
			if pp.lid > maxLid {
				maxLid = pp.lid
			}
			if pp.rid > maxRid {
				maxRid = pp.rid
			}
		}
	} else {
		// Validate token stream, restart offsets, cost offsets, and frequency ordering
		// using streaming buffers (zero per-key/per-value resident heap inflation).
		valueRefs := make([]uint32, h.valueCount)
		pairRefs := make([]uint32, h.posPairCount)
		tokenCount := 0
		p := 0
		for keyIdx := uint32(0); keyIdx < h.keyCount; keyIdx++ {
			start := p
			if keyIdx%KeyRestartStride == 0 && tokRestarts[keyIdx/KeyRestartStride] != uint32(start) {
				return nil, fmt.Errorf("jadict: %s: key restart token offset mismatch at key %d", path, keyIdx)
			}
			var prev rawToken
			havePrev := false
			for {
				if p >= len(tokenBlock) {
					return nil, fmt.Errorf("jadict: %s: token group %d is not terminated", path, keyIdx)
				}
				info, next, err := decodeRawToken(tokenBlock, p, posPairs, h.valueCount)
				if err != nil {
					return nil, fmt.Errorf("jadict: %s: token group %d: %w", path, keyIdx, err)
				}
				if _, ok := safeint.Sub64(int64(info.storedCost), opts.WordCostOffset); !ok {
					return nil, fmt.Errorf("jadict: %s: token group %d: word cost offset overflow", path, keyIdx)
				}
				p = next
				if havePrev {
					cmp := 0
					if prev.storedCost != info.storedCost {
						if prev.storedCost < info.storedCost {
							cmp = -1
						} else {
							cmp = 1
						}
					} else if prev.lid != info.lid {
						if prev.lid < info.lid {
							cmp = -1
						} else {
							cmp = 1
						}
					} else if prev.rid != info.rid {
						if prev.rid < info.rid {
							cmp = -1
						} else {
							cmp = 1
						}
					} else if prev.kind != info.kind {
						if prev.kind < info.kind {
							cmp = -1
						} else {
							cmp = 1
						}
					} else {
						// Surface tie-break only needed when cost, lid, rid, and kind are all equal.
						var prevSurf, curSurf string
						if prev.hasValue {
							prevSurf, _ = decodeValueAt(valRecs, valRestarts, prev.valueRef)
						}
						if info.hasValue {
							curSurf, _ = decodeValueAt(valRecs, valRestarts, info.valueRef)
						}
						cmp = compareRawTokenWithSurface(prev, prevSurf, info, curSurf)
					}
					if cmp > 0 {
						return nil, fmt.Errorf("jadict: %s: tokens out of order in key %d", path, keyIdx)
					}
				}
				prev = info
				havePrev = true
				tokenCount++
				if info.lid > maxLid {
					maxLid = info.lid
				}
				if info.rid > maxRid {
					maxRid = info.rid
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
		}
		if tokenCount != int(h.entryCount) {
			return nil, fmt.Errorf("jadict: %s: token count %d != header %d", path, tokenCount, h.entryCount)
		}
		if p != len(tokenBlock) {
			return nil, fmt.Errorf("jadict: %s: token section has trailing bytes", path)
		}

		// Verify value block descending reference-count order (and ascending UTF-8 on ties)
		// in a single streaming pass with zero heap allocations.
		var vUnits [512]uint16
		var vCur, vPrev [1536]byte
		vPrevUnitsLen := 0
		vPrevUTF8Len := 0
		vp := 0
		for i := uint32(0); i < h.valueCount; i++ {
			var err error
			vPrevUnitsLen, _, vp, err = decodeFrontRecord(valRecs, vp, vUnits[:], vPrevUnitsLen)
			if err != nil {
				return nil, fmt.Errorf("jadict: %s: value %d: %w", path, i, err)
			}
			decoded, err := decodeUTF16Into(vCur[:0], vUnits[:vPrevUnitsLen])
			if err != nil {
				return nil, fmt.Errorf("jadict: %s: value %d: %w", path, i, err)
			}
			if i > 0 {
				if valueRefs[i-1] < valueRefs[i] || (valueRefs[i-1] == valueRefs[i] && bytes.Compare(vPrev[:vPrevUTF8Len], decoded) >= 0) {
					return nil, fmt.Errorf("jadict: %s: value block order invalid at %d", path, i)
				}
			}
			vPrevUTF8Len = copy(vPrev[:], decoded)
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
	}

	restartKeys, err := decodeRestartKeys(keyRecs, keyRestarts)
	if err != nil {
		return nil, fmt.Errorf("jadict: %s: %w", path, err)
	}
	hotValues, err := decodeHotValues(valRecs, valRestarts, h.valueCount)
	if err != nil {
		return nil, fmt.Errorf("jadict: %s: %w", path, err)
	}

	keep = true
	return &Dict{
		raw:         b,
		mapped:      mapped,
		keyRecs:     keyRecs,
		valRecs:     valRecs,
		tokBlock:    tokenBlock,
		keyCount:    h.keyCount,
		valCount:    h.valueCount,
		keyRestarts: keyRestarts,
		tokRestarts: tokRestarts,
		valRestarts: valRestarts,
		restartKeys: restartKeys,
		hotValues:   hotValues,
		posStrings:  posStrings,
		posPairs:    posPairs,
		wordOffset:  opts.WordCostOffset,
		path:        path,
		stats: Stats{
			EntryCount:          int(h.entryCount),
			KeyCount:            int(h.keyCount),
			ValueCount:          int(h.valueCount),
			POSStringCount:      int(h.posStringCount),
			POSPairCount:        int(h.posPairCount),
			KeyRestartCount:     len(tokRestarts),
			ValueRestartCount:   len(valRestarts),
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
	}, nil
}

func (d *Dict) lookupValueLocked(ref uint32) (string, error) {
	if ref < uint32(len(d.hotValues)) {
		return d.hotValues[ref], nil
	}
	slot := ref & coldValCacheMask
	if cv := d.coldValCache[slot].Load(); cv != nil && cv.ref == ref {
		return cv.s, nil
	}
	s, err := decodeValueAt(d.valRecs, d.valRestarts, ref)
	if err != nil {
		return "", err
	}
	d.coldValCache[slot].Store(&cachedValue{ref: ref, s: s})
	return s, nil
}

func (d *Dict) appendTokenGroupLocked(dst []Entry, tokOff int, reading string, includePOS bool) ([]Entry, int, bool) {
	p := tokOff
	for p < len(d.tokBlock) {
		info, next, err := decodeRawToken(d.tokBlock, p, d.posPairs, d.valCount)
		if err != nil {
			return dst, p, false
		}
		p = next
		var surface string
		switch info.kind {
		case kindValueRef:
			s, err := d.lookupValueLocked(info.valueRef)
			if err != nil {
				return dst, p, false
			}
			surface = s
		case kindHiragana:
			surface = reading
		case kindKatakana:
			surface = kana.HiraganaToKatakana(reading)
		}
		costDecoded, ok := safeint.Sub64(int64(info.storedCost), d.wordOffset)
		if !ok {
			return dst, p, false
		}
		e := Entry{
			Surface:            surface,
			Cost:               costDecoded,
			Lid:                info.lid,
			Rid:                info.rid,
			Reading:            reading,
			SpellingCorrection: info.spell,
			Kind:               info.kind,
		}
		if includePOS {
			e.POS = d.posStrings[info.lid]
			e.POSRight = d.posStrings[info.rid]
		}
		dst = append(dst, e)
		if info.isLast {
			return dst, p, true
		}
	}
	return dst, p, false
}

// Lookup returns all tokens of an exact reading in stored token order. The
// returned slice and entries are freshly allocated and safe to mutate.
func (d *Dict) Lookup(reading string) []Entry {
	return d.AppendLookup(nil, reading, true)
}

// AppendLookup appends all tokens of an exact reading to dst without allocating
// intermediate key/value tables. When includePOS is false, POS strings are left
// empty for faster lattice edge collection.
func (d *Dict) AppendLookup(dst []Entry, reading string, includePOS bool) []Entry {
	if d == nil || reading == "" {
		return dst
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.closed || d.keyCount == 0 || len(d.restartKeys) == 0 {
		return dst
	}

	// Binary search pre-decoded restart keys for the last block whose first key <= reading.
	nBlocks := len(d.restartKeys)
	block := sort.Search(nBlocks, func(i int) bool {
		return d.restartKeys[i] > reading
	}) - 1
	if block < 0 {
		return dst
	}

	foundOffset := -1
	if d.restartKeys[block] == reading {
		foundOffset = 0
	} else {
		// Scan linearly within the selected restart block (at most KeyRestartStride keys).
		var unitsBuf [512]uint16
		var targetU16 [256]uint16
		tLen, useFastU16 := encodeUTF16Fast(reading, targetU16[:])
		var utf8Buf [1536]byte

		keyIdxStart := uint32(block) * KeyRestartStride
		keyIdxEnd := keyIdxStart + KeyRestartStride
		if keyIdxEnd > d.keyCount {
			keyIdxEnd = d.keyCount
		}
		p := int(d.keyRestarts[block])
		prevLen := 0
		for idx := keyIdxStart; idx < keyIdxEnd; idx++ {
			var err error
			prevLen, _, p, err = decodeFrontRecord(d.keyRecs, p, unitsBuf[:], prevLen)
			if err != nil {
				return dst
			}
			var cmp int
			if useFastU16 {
				cmp = compareUTF16Slices(unitsBuf[:prevLen], targetU16[:tLen])
			} else {
				decoded, err := decodeUTF16Into(utf8Buf[:0], unitsBuf[:prevLen])
				if err != nil {
					return dst
				}
				cmp = strings.Compare(string(decoded), reading)
			}
			if cmp == 0 {
				foundOffset = int(idx - keyIdxStart)
				break
			}
			if cmp > 0 {
				return dst
			}
		}
	}
	if foundOffset < 0 {
		return dst
	}

	tokOff := int(d.tokRestarts[block])
	for skip := 0; skip < foundOffset; skip++ {
		var ok bool
		tokOff, ok = skipTokenGroup(d.tokBlock, tokOff)
		if !ok {
			return dst
		}
	}
	out, _, ok := d.appendTokenGroupLocked(dst, tokOff, reading, includePOS)
	if !ok {
		return dst
	}
	return out
}

// appendTokenGroupLimitLocked decodes up to maxEntries tokens from a token
// group (or all tokens when maxEntries <= 0) and always advances past the end
// of the group so the caller can continue scanning subsequent keys.
func (d *Dict) appendTokenGroupLimitLocked(dst []Entry, tokOff int, reading string, maxEntries int, includePOS bool) ([]Entry, int, bool) {
	p := tokOff
	count := 0
	for p < len(d.tokBlock) {
		info, next, err := decodeRawToken(d.tokBlock, p, d.posPairs, d.valCount)
		if err != nil {
			return dst, p, false
		}
		p = next
		if maxEntries <= 0 || count < maxEntries {
			var surface string
			switch info.kind {
			case kindValueRef:
				s, err := d.lookupValueLocked(info.valueRef)
				if err != nil {
					return dst, p, false
				}
				surface = s
			case kindHiragana:
				surface = reading
			case kindKatakana:
				surface = kana.HiraganaToKatakana(reading)
			}
			costDecoded, ok := safeint.Sub64(int64(info.storedCost), d.wordOffset)
			if !ok {
				return dst, p, false
			}
			e := Entry{
				Surface:            surface,
				Cost:               costDecoded,
				Lid:                info.lid,
				Rid:                info.rid,
				Reading:            reading,
				SpellingCorrection: info.spell,
				Kind:               info.kind,
			}
			if includePOS {
				e.POS = d.posStrings[info.lid]
				e.POSRight = d.posStrings[info.rid]
			}
			dst = append(dst, e)
			count++
		}
		if info.isLast {
			return dst, p, true
		}
		if maxEntries > 0 && count >= maxEntries {
			nextP, ok := skipTokenGroup(d.tokBlock, p)
			return dst, nextP, ok
		}
	}
	return dst, p, false
}

// SearchPrefix returns up to limit dictionary readings starting with prefix
// (in ascending UTF-8 order), along with their decoded tokens. This supports
// predictive completion and zero-query/prefix diagnostics directly over the
// front-coded key stream.
func (d *Dict) SearchPrefix(prefix string, limit int) []PrefixHit {
	return d.searchPrefix(prefix, limit, 0, true)
}

// SearchPrefixTop is a fast prefix search for real-time predictive completion
// that decodes at most maxEntriesPerKey lowest-cost tokens per matching reading
// without resolving POS strings.
func (d *Dict) SearchPrefixTop(prefix string, limit, maxEntriesPerKey int) []PrefixHit {
	if maxEntriesPerKey <= 0 {
		maxEntriesPerKey = 1
	}
	return d.searchPrefix(prefix, limit, maxEntriesPerKey, false)
}

func (d *Dict) searchPrefix(prefix string, limit, maxEntriesPerKey int, includePOS bool) []PrefixHit {
	if d == nil || prefix == "" || limit <= 0 {
		return nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.closed || d.keyCount == 0 || len(d.restartKeys) == 0 {
		return nil
	}

	// Find first block whose first key >= prefix; the match may start inside the
	// preceding block.
	nBlocks := len(d.restartKeys)
	block := sort.Search(nBlocks, func(i int) bool {
		return d.restartKeys[i] >= prefix
	})
	if block > 0 {
		block--
	}

	var unitsBuf [512]uint16
	var targetU16 [256]uint16
	tLen, useFastU16 := encodeUTF16Fast(prefix, targetU16[:])
	var utf8Buf [1536]byte

	var hits []PrefixHit
	for b := block; b < nBlocks && len(hits) < limit; b++ {
		keyIdxStart := uint32(b) * KeyRestartStride
		keyIdxEnd := keyIdxStart + KeyRestartStride
		if keyIdxEnd > d.keyCount {
			keyIdxEnd = d.keyCount
		}
		kp := int(d.keyRestarts[b])
		tp := int(d.tokRestarts[b])
		prevLen := 0
		for idx := keyIdxStart; idx < keyIdxEnd && len(hits) < limit; idx++ {
			var err error
			prevLen, _, kp, err = decodeFrontRecord(d.keyRecs, kp, unitsBuf[:], prevLen)
			if err != nil {
				return hits
			}
			var ks string
			if useFastU16 {
				u := unitsBuf[:prevLen]
				if !hasUTF16Prefix(u, targetU16[:tLen]) {
					if compareUTF16Slices(u, targetU16[:tLen]) < 0 {
						var ok bool
						tp, ok = skipTokenGroup(d.tokBlock, tp)
						if !ok {
							return hits
						}
						continue
					}
					return hits
				}
				decoded, err := decodeUTF16Into(utf8Buf[:0], u)
				if err != nil {
					return hits
				}
				ks = string(decoded)
			} else {
				decoded, err := decodeUTF16Into(utf8Buf[:0], unitsBuf[:prevLen])
				if err != nil {
					return hits
				}
				ks = string(decoded)
				if ks < prefix {
					var ok bool
					tp, ok = skipTokenGroup(d.tokBlock, tp)
					if !ok {
						return hits
					}
					continue
				}
				if !strings.HasPrefix(ks, prefix) {
					return hits
				}
			}
			entries, nextTP, ok := d.appendTokenGroupLimitLocked(nil, tp, ks, maxEntriesPerKey, includePOS)
			if !ok {
				return hits
			}
			tp = nextTP
			hits = append(hits, PrefixHit{Reading: ks, Entries: entries})
		}
	}
	return hits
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

// POSString returns the POS label for id, or "" if out of range or closed.
func (d *Dict) POSString(id int) string {
	if d == nil || id < 0 {
		return ""
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.closed || id >= len(d.posStrings) {
		return ""
	}
	return d.posStrings[id]
}

// Close releases dictionary memory and unmaps the underlying file mapping.
// Lookup and SearchPrefix return nil afterwards.
func (d *Dict) Close() error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	err := mmap.Unmap(d.raw, d.mapped)
	d.raw = nil
	d.mapped = false
	d.keyRecs = nil
	d.valRecs = nil
	d.tokBlock = nil
	d.keyRestarts = nil
	d.tokRestarts = nil
	d.valRestarts = nil
	d.restartKeys = nil
	d.hotValues = nil
	for i := range d.coldValCache {
		d.coldValCache[i].Store(nil)
	}
	d.posStrings = nil
	d.posPairs = nil
	return err
}

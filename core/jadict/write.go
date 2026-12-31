package jadict

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Token is the writer-side token record. Cost is the stored 15-bit value;
// profile offsets must be applied by the compiler before setting it here.
// Kind 0 uses Surface via a value reference, kind 1 derives the surface from
// Reading, and kind 2 derives the katakana form (the same semantics as JDCT
// v1). The real source compilers use kind 0 so every surface is explicit.
type Token struct {
	Reading            string
	Surface            string
	Cost               uint32
	Lid                int
	Rid                int
	SpellingCorrection bool
	Kind               uint8
}

func validText(s string) bool {
	if s == "" || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validPOSString(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func stringUnits(s string) ([]uint16, error) {
	units := utf16.Encode([]rune(s))
	if len(units) == 0 || len(units) > 255 {
		return nil, fmt.Errorf("UTF-16 length %d outside 1..255", len(units))
	}
	return units, nil
}

func commonUnits(a, b []uint16) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	return i
}

// frontEncode returns the records stream and the u32 record offset for each
// restart position. Every string must fit in 1..255 UTF-16 code units.
func frontEncode(entries []string, stride int) ([]byte, []uint32, error) {
	if len(entries) == 0 {
		return nil, nil, fmt.Errorf("empty front-coded list")
	}
	restartCount := (len(entries) + stride - 1) / stride
	offsets := make([]uint32, restartCount)
	records := make([]byte, 0, len(entries)*8)
	var prev []uint16
	for i, s := range entries {
		units, err := stringUnits(s)
		if err != nil {
			return nil, nil, fmt.Errorf("entry %d: %w", i, err)
		}
		shared := 0
		if i%stride != 0 {
			shared = commonUnits(prev, units)
		} else {
			offsets[i/stride] = uint32(len(records))
		}
		suffix := units[shared:]
		if len(suffix) == 0 || len(suffix) > 255 || shared > 255 {
			return nil, nil, fmt.Errorf("entry %d: front-code fields exceed u8", i)
		}
		records = append(records, byte(shared), byte(len(suffix)))
		for _, u := range suffix {
			records = append(records, byte(u), byte(u>>8))
		}
		prev = units
	}
	return records, offsets, nil
}

func appendU32(dst []byte, v uint32) []byte {
	return append(dst, byte(v), byte(v>>8), byte(v>>16), byte(v>>24))
}

func appendUvarint(dst []byte, v uint64) []byte {
	var buf [10]byte
	n := binary.PutUvarint(buf[:], v)
	return append(dst, buf[:n]...)
}

type writeToken struct {
	Token
	surface string
}

func buildTokens(tokens []Token, posStrings []string) ([]byte, error) {
	if len(tokens) == 0 {
		return nil, fmt.Errorf("no tokens")
	}
	if len(posStrings) == 0 || len(posStrings) > 65536 {
		return nil, fmt.Errorf("POS string count %d outside 1..65536", len(posStrings))
	}
	for i, s := range posStrings {
		if !validPOSString(s) {
			return nil, fmt.Errorf("POS string %d is invalid UTF-8 or contains control characters", i)
		}
	}
	wt := make([]writeToken, len(tokens))
	for i, t := range tokens {
		if !validText(t.Reading) {
			return nil, fmt.Errorf("token %d: invalid reading", i)
		}
		if t.Cost > MaxCost {
			return nil, fmt.Errorf("token %d: cost %d above 15-bit limit", i, t.Cost)
		}
		if t.Lid < 0 || t.Lid >= len(posStrings) || t.Rid < 0 || t.Rid >= len(posStrings) {
			return nil, fmt.Errorf("token %d: POS ids (%d,%d) out of range", i, t.Lid, t.Rid)
		}
		var surface string
		switch t.Kind {
		case kindValueRef:
			if !validText(t.Surface) {
				return nil, fmt.Errorf("token %d: invalid surface", i)
			}
			surface = t.Surface
		case kindHiragana:
			surface = t.Reading
		case kindKatakana:
			surface = hiraganaToKatakana(t.Reading)
		default:
			return nil, fmt.Errorf("token %d: invalid kind %d", i, t.Kind)
		}
		if !validText(surface) {
			return nil, fmt.Errorf("token %d: invalid derived surface", i)
		}
		if _, err := stringUnits(t.Reading); err != nil {
			return nil, fmt.Errorf("token %d reading: %w", i, err)
		}
		if _, err := stringUnits(surface); err != nil {
			return nil, fmt.Errorf("token %d surface: %w", i, err)
		}
		wt[i] = writeToken{Token: t, surface: surface}
	}
	sort.SliceStable(wt, func(i, j int) bool {
		a, b := wt[i], wt[j]
		if a.Reading != b.Reading {
			return a.Reading < b.Reading
		}
		if a.Cost != b.Cost {
			return a.Cost < b.Cost
		}
		if a.Lid != b.Lid {
			return a.Lid < b.Lid
		}
		if a.Rid != b.Rid {
			return a.Rid < b.Rid
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.surface != b.surface {
			return a.surface < b.surface
		}
		return !a.SpellingCorrection && b.SpellingCorrection
	})
	// Value strings in descending reference count, then ascending UTF-8 bytes.
	valueCounts := make(map[string]int)
	for _, t := range wt {
		if t.Kind == kindValueRef {
			valueCounts[t.surface]++
		}
	}
	if len(valueCounts) == 0 {
		return nil, fmt.Errorf("no value strings (header value_count must be non-zero)")
	}
	values := make([]string, 0, len(valueCounts))
	for s := range valueCounts {
		values = append(values, s)
	}
	sort.Slice(values, func(i, j int) bool {
		ci, cj := valueCounts[values[i]], valueCounts[values[j]]
		if ci != cj {
			return ci > cj
		}
		return values[i] < values[j]
	})
	valueRef := make(map[string]uint32, len(values))
	for i, s := range values {
		valueRef[s] = uint32(i)
	}
	// POS pairs in descending reference count, then (lid,rid) ascending.
	type pair struct{ lid, rid int }
	pairCounts := make(map[pair]int)
	for _, t := range wt {
		pairCounts[pair{t.Lid, t.Rid}]++
	}
	pairs := make([]pair, 0, len(pairCounts))
	for p := range pairCounts {
		pairs = append(pairs, p)
	}
	if len(pairs) > 65536 {
		return nil, fmt.Errorf("POS pair count %d exceeds u16 reference limit", len(pairs))
	}
	sort.Slice(pairs, func(i, j int) bool {
		ci, cj := pairCounts[pairs[i]], pairCounts[pairs[j]]
		if ci != cj {
			return ci > cj
		}
		if pairs[i].lid != pairs[j].lid {
			return pairs[i].lid < pairs[j].lid
		}
		return pairs[i].rid < pairs[j].rid
	})
	pairRef := make(map[pair]uint32, len(pairs))
	for i, p := range pairs {
		pairRef[p] = uint32(i)
	}

	// Build token groups and remember each group's first-token offset.
	keys := make([]string, 0, len(wt))
	tokenStarts := make([]uint32, 0, len(wt))
	tokenBlock := make([]byte, 0, len(wt)*6)
	for i := 0; i < len(wt); {
		j := i + 1
		for j < len(wt) && wt[j].Reading == wt[i].Reading {
			j++
		}
		keys = append(keys, wt[i].Reading)
		tokenStarts = append(tokenStarts, uint32(len(tokenBlock)))
		for k := i; k < j; k++ {
			t := wt[k]
			flags := t.Kind << 2
			if t.SpellingCorrection {
				flags |= 0x02
			}
			if k == j-1 {
				flags |= 0x01
			}
			tokenBlock = append(tokenBlock, flags)
			pi := pairRef[pair{t.Lid, t.Rid}]
			if pi < 255 {
				tokenBlock = append(tokenBlock, byte(pi))
			} else {
				tokenBlock = append(tokenBlock, 255, byte(pi), byte(pi>>8))
			}
			tokenBlock = appendUvarint(tokenBlock, uint64(t.Cost))
			if t.Kind == kindValueRef {
				tokenBlock = appendUvarint(tokenBlock, uint64(valueRef[t.surface]))
			}
		}
		i = j
	}
	// Key block.
	keyRecords, keyRecOffsets, err := frontEncode(keys, KeyRestartStride)
	if err != nil {
		return nil, fmt.Errorf("key block: %w", err)
	}
	keyBlock := make([]byte, 0, 4+8*len(keyRecOffsets)+len(keyRecords))
	keyBlock = appendU32(keyBlock, uint32(len(keyRecOffsets)))
	for i := range keyRecOffsets {
		keyBlock = appendU32(keyBlock, keyRecOffsets[i])
		keyBlock = appendU32(keyBlock, tokenStarts[i*KeyRestartStride])
	}
	keyBlock = append(keyBlock, keyRecords...)
	// Value block.
	valueRecords, valueRecOffsets, err := frontEncode(values, ValueRestartStride)
	if err != nil {
		return nil, fmt.Errorf("value block: %w", err)
	}
	valueBlock := make([]byte, 0, 4+4*len(valueRecOffsets)+len(valueRecords))
	valueBlock = appendU32(valueBlock, uint32(len(valueRecOffsets)))
	for _, off := range valueRecOffsets {
		valueBlock = appendU32(valueBlock, off)
	}
	valueBlock = append(valueBlock, valueRecords...)
	// POS string block.
	posStrBlock := make([]byte, 0, len(posStrings)*8+4)
	posStrBlock = appendU32(posStrBlock, uint32(len(posStrings)))
	for _, s := range posStrings {
		posStrBlock = append(posStrBlock, s...)
		posStrBlock = append(posStrBlock, 0)
	}
	// POS pair block.
	posPairBlock := make([]byte, 0, 4+4*len(pairs))
	posPairBlock = appendU32(posPairBlock, uint32(len(pairs)))
	for _, p := range pairs {
		posPairBlock = append(posPairBlock, byte(p.lid), byte(p.lid>>8), byte(p.rid), byte(p.rid>>8))
	}
	// Header and section layout.
	header := make([]byte, HeaderSize)
	copy(header[0:4], Magic)
	binary.LittleEndian.PutUint16(header[4:6], Version)
	binary.LittleEndian.PutUint16(header[6:8], HeaderSize)
	binary.LittleEndian.PutUint32(header[0x0C:], uint32(len(wt)))
	binary.LittleEndian.PutUint32(header[0x10:], uint32(len(keys)))
	binary.LittleEndian.PutUint32(header[0x14:], uint32(len(values)))
	binary.LittleEndian.PutUint32(header[0x18:], uint32(len(posStrings)))
	binary.LittleEndian.PutUint32(header[0x1C:], uint32(len(pairs)))
	binary.LittleEndian.PutUint32(header[0x20:], KeyRestartStride)
	binary.LittleEndian.PutUint32(header[0x24:], ValueRestartStride)
	keyOff := uint64(HeaderSize)
	valueOff := keyOff + uint64(len(keyBlock))
	tokenOff := valueOff + uint64(len(valueBlock))
	posStrOff := tokenOff + uint64(len(tokenBlock))
	posPairOff := posStrOff + uint64(len(posStrBlock))
	end := posPairOff + uint64(len(posPairBlock))
	if end > math.MaxUint32 {
		return nil, fmt.Errorf("dictionary exceeds 4 GiB")
	}
	binary.LittleEndian.PutUint64(header[0x28:], keyOff)
	binary.LittleEndian.PutUint64(header[0x30:], uint64(len(keyBlock)))
	binary.LittleEndian.PutUint64(header[0x38:], valueOff)
	binary.LittleEndian.PutUint64(header[0x40:], uint64(len(valueBlock)))
	binary.LittleEndian.PutUint64(header[0x48:], tokenOff)
	binary.LittleEndian.PutUint64(header[0x50:], uint64(len(tokenBlock)))
	binary.LittleEndian.PutUint64(header[0x58:], posStrOff)
	binary.LittleEndian.PutUint64(header[0x60:], uint64(len(posStrBlock)))
	binary.LittleEndian.PutUint64(header[0x68:], posPairOff)
	binary.LittleEndian.PutUint64(header[0x70:], uint64(len(posPairBlock)))
	out := make([]byte, 0, end)
	out = append(out, header...)
	out = append(out, keyBlock...)
	out = append(out, valueBlock...)
	out = append(out, tokenBlock...)
	out = append(out, posStrBlock...)
	out = append(out, posPairBlock...)
	if uint64(len(out)) != end {
		return nil, fmt.Errorf("internal: assembled size %d != %d", len(out), end)
	}
	return out, nil
}

// Build encodes tokens into a complete JDCT v1 file image. Tokens are sorted
// stably; input order is the final tie-breaker. POS ids index posStrings.
// Costs must already be the stored 15-bit values.
func Build(tokens []Token, posStrings []string) ([]byte, error) {
	return buildTokens(tokens, posStrings)
}

// WriteFile writes a built dictionary atomically.
func WriteFile(path string, tokens []Token, posStrings []string) error {
	data, err := buildTokens(tokens, posStrings)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

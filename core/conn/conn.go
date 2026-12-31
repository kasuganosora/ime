// Package conn reads and writes Sora's compact connection matrix format
// (IMCN v1). Rows are indexed by the previous token's right class (rid), and
// columns by the current token's left class (lid), matching the
// previous.rid -> current.lid direction used by the Japanese decoder.
//
// Loaded matrices map the file read-only via internal/mmap and decode rows
// lazily into atomic per-row slices after full load-time validation, keeping
// resident Go heap minimal while serving hot-path lookups lock-free.
package conn

import (
	"encoding/binary"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/kasuganosora/ime/internal/mmap"
	"github.com/kasuganosora/ime/internal/safeint"
)

const (
	Magic        = "IMCN"
	Version      = 1
	HeaderSize   = 32
	Invalid      = 30000
	maxDimension = 8192
	maxCells     = 16 << 20
	maxFileSize  = 96 << 20
)

// Options select the profile transformation applied to stored cells. A stored
// cell equal to Invalid is always forbidden before any arithmetic. ConnScale
// must be positive when the matrix is actually used.
type Options struct {
	ConnOffset int64
	ConnScale  int64
	// FastVerify skips the upfront full-matrix row decode scan when the caller
	// has already authenticated the file bytes (for example via manifest
	// SHA-256). Header, dimensions, row offset monotonicity, and minimum data
	// bounds are still verified at load time, and every row is strictly
	// validated on first lazy decode.
	FastVerify bool
}

// Stats summarizes a loaded matrix.
type Stats struct {
	Rows           int
	Cols           int
	Invalid        int
	FileSize       int
	SourceChecksum uint32
	ConnOffset     int64
	ConnScale      int64
}

// Matrix is a read-only, mmap-backed connection table with lazy per-row
// decoding. All methods and Close are safe for concurrent use.
type Matrix struct {
	mu             sync.RWMutex
	closed         atomic.Bool
	raw            []byte
	mapped         bool
	dataStart      int
	rowOff         []uint32
	rows           []atomic.Pointer[[]uint16]
	rsize          int
	lsize          int
	invalid        int
	fileSize       int
	sourceChecksum uint32
	connOffset     int64
	connScale      int64
	identity       bool
}

// Load reads a matrix with the default identity cost transformation
// (ConnOffset=0, ConnScale=1). This is suitable for an already-quantized
// non-negative matrix such as azooKey's negative-score connection costs.
func Load(path string) (*Matrix, error) {
	return LoadWithOptions(path, Options{ConnScale: 1})
}

func decodeRowInto(dst []uint16, row []byte, lsize int) (invalidCount int, err error) {
	if len(row) < 2 {
		return 0, fmt.Errorf("row too short")
	}
	mode := int(binary.LittleEndian.Uint16(row[0:2]))
	p := 2
	prev := mode
	for c := 0; c < lsize; c++ {
		if p >= len(row) {
			return 0, fmt.Errorf("column %d missing", c)
		}
		z, n := binary.Uvarint(row[p:])
		if n <= 0 || z > 0xFFFF {
			return 0, fmt.Errorf("column %d bad delta", c)
		}
		p += n
		delta := unzigzag16(uint16(z))
		v := prev + int(delta)
		if v < 0 || v > Invalid {
			return 0, fmt.Errorf("column %d out of range %d", c, v)
		}
		dst[c] = uint16(v)
		if v == Invalid {
			invalidCount++
		}
		prev = v
	}
	if p != len(row) {
		return 0, fmt.Errorf("trailing bytes at %d of %d", p, len(row))
	}
	return invalidCount, nil
}

// LoadWithOptions maps and fully validates a matrix. Every row is decoded and
// verified using a single reusable row scratch buffer before returning, so a
// malformed or out-of-range cell is always an error without expanding the full
// matrix onto the Go heap upfront.
func LoadWithOptions(path string, opts Options) (*Matrix, error) {
	if opts.ConnScale <= 0 {
		return nil, fmt.Errorf("conn: invalid ConnScale %d", opts.ConnScale)
	}
	b, mapped, err := mmap.ReadOnly(path)
	if err != nil {
		return nil, fmt.Errorf("conn: read %s: %w", path, err)
	}
	keep := false
	defer func() {
		if !keep {
			_ = mmap.Unmap(b, mapped)
		}
	}()
	if len(b) < HeaderSize || len(b) > maxFileSize {
		return nil, fmt.Errorf("conn: %s: file size %d outside [%d,%d]", path, len(b), HeaderSize, maxFileSize)
	}
	if string(b[0:4]) != Magic {
		return nil, fmt.Errorf("conn: %s: bad magic %q", path, string(b[0:4]))
	}
	if v := binary.LittleEndian.Uint16(b[4:6]); v != Version {
		return nil, fmt.Errorf("conn: %s: unsupported version %d", path, v)
	}
	rsize := int(binary.LittleEndian.Uint16(b[6:8]))
	lsize := int(binary.LittleEndian.Uint16(b[8:10]))
	if rsize <= 0 || lsize <= 0 || rsize > maxDimension || lsize > maxDimension {
		return nil, fmt.Errorf("conn: %s: invalid dimensions %dx%d", path, rsize, lsize)
	}
	if rsize*lsize > maxCells {
		return nil, fmt.Errorf("conn: matrix %dx%d exceeds cell limit", rsize, lsize)
	}
	if v := binary.LittleEndian.Uint16(b[10:12]); v != 0 {
		return nil, fmt.Errorf("conn: reserved header field 0x0A is %d", v)
	}
	invalidU32 := binary.LittleEndian.Uint32(b[12:16])
	modeBytes := binary.LittleEndian.Uint32(b[16:20])
	dataBytes := binary.LittleEndian.Uint32(b[20:24])
	checksum := binary.LittleEndian.Uint32(b[24:28])
	if v := binary.LittleEndian.Uint32(b[28:32]); v != 0 {
		return nil, fmt.Errorf("conn: reserved header field 0x1C is %d", v)
	}
	if modeBytes != uint32(4*rsize) {
		return nil, fmt.Errorf("conn: mode table bytes %d, want %d", modeBytes, 4*rsize)
	}
	offTableStart := uint64(HeaderSize)
	dataStart := offTableStart + 4*uint64(rsize+1)
	if dataStart+uint64(dataBytes) != uint64(len(b)) {
		return nil, fmt.Errorf("conn: layout header+offsets+data (%d+%d+%d) != file %d",
			HeaderSize, 4*(rsize+1), dataBytes, len(b))
	}
	rowOff := make([]uint32, rsize+1)
	for i := 0; i <= rsize; i++ {
		p := HeaderSize + 4*i
		rowOff[i] = binary.LittleEndian.Uint32(b[p : p+4])
	}
	if rowOff[0] != 0 {
		return nil, fmt.Errorf("conn: row offset 0 is %d", rowOff[0])
	}
	if rowOff[rsize] != dataBytes {
		return nil, fmt.Errorf("conn: last row offset %d != data bytes %d", rowOff[rsize], dataBytes)
	}
	for i := 1; i <= rsize; i++ {
		if rowOff[i] < rowOff[i-1] {
			return nil, fmt.Errorf("conn: row offsets decrease at %d", i)
		}
	}
	if uint64(invalidU32) > uint64(rsize)*uint64(lsize) {
		return nil, fmt.Errorf("conn: invalid count %d exceeds cells %d", invalidU32, rsize*lsize)
	}
	minDataBytes := uint64(rsize) * (2 + uint64(lsize))
	if uint64(dataBytes) < minDataBytes {
		return nil, fmt.Errorf("conn: data bytes %d too small for %dx%d matrix (need >= %d)", dataBytes, rsize, lsize, minDataBytes)
	}
	invalid := int(invalidU32)
	if !opts.FastVerify {
		scratchRow := make([]uint16, lsize)
		actualInvalid := 0
		for r := 0; r < rsize; r++ {
			start := int(dataStart) + int(rowOff[r])
			end := int(dataStart) + int(rowOff[r+1])
			inv, err := decodeRowInto(scratchRow, b[start:end], lsize)
			if err != nil {
				return nil, fmt.Errorf("conn: row %d: %w", r, err)
			}
			actualInvalid += inv
		}
		if actualInvalid != invalid {
			return nil, fmt.Errorf("conn: invalid cell count header %d != actual %d", invalid, actualInvalid)
		}
	}
	keep = true
	return &Matrix{
		raw:            b,
		mapped:         mapped,
		dataStart:      int(dataStart),
		rowOff:         rowOff,
		rows:           make([]atomic.Pointer[[]uint16], rsize),
		rsize:          rsize,
		lsize:          lsize,
		invalid:        invalid,
		fileSize:       len(b),
		sourceChecksum: checksum,
		connOffset:     opts.ConnOffset,
		connScale:      opts.ConnScale,
		identity:       opts.ConnOffset == 0 && opts.ConnScale == 1,
	}, nil
}

func (m *Matrix) rowSlice(prevRid int) ([]uint16, bool) {
	if m == nil || prevRid < 0 || prevRid >= m.rsize || m.closed.Load() {
		return nil, false
	}
	// Fast path: cached row lives in GC-managed heap slice (lock-free & unmap-safe).
	if rp := m.rows[prevRid].Load(); rp != nil {
		return *rp, true
	}
	// Slow path: decode row under RLock so Close cannot unmap m.raw concurrently.
	m.mu.RLock()
	if m.closed.Load() || m.raw == nil {
		m.mu.RUnlock()
		return nil, false
	}
	if rp := m.rows[prevRid].Load(); rp != nil {
		m.mu.RUnlock()
		return *rp, true
	}
	start := m.dataStart + int(m.rowOff[prevRid])
	end := m.dataStart + int(m.rowOff[prevRid+1])
	row := make([]uint16, m.lsize)
	if _, err := decodeRowInto(row, m.raw[start:end], m.lsize); err != nil {
		m.mu.RUnlock()
		return nil, false
	}
	m.rows[prevRid].Store(&row)
	m.mu.RUnlock()
	return row, true
}

// EncodedCell returns a stored cell before offset removal and scaling.
// Invalid cells return ok=false.
func (m *Matrix) EncodedCell(prevRid, curLid int) (cell uint16, ok bool) {
	if m == nil || prevRid < 0 || prevRid >= m.rsize || curLid < 0 || curLid >= m.lsize {
		return 0, false
	}
	row, ok := m.rowSlice(prevRid)
	if !ok {
		return 0, false
	}
	cell = row[curLid]
	if cell == Invalid {
		return cell, false
	}
	return cell, true
}

// Cost returns the profile cost for previous token right class rid to current
// token left class lid. The INVALID sentinel is checked before any offset or
// scale arithmetic. ok=false means the transition is forbidden or the ids are
// out of range.
func (m *Matrix) Cost(prevRid, curLid int) (int64, bool) {
	if m != nil && m.identity && uint(prevRid) < uint(m.rsize) && uint(curLid) < uint(m.lsize) && !m.closed.Load() {
		if rp := m.rows[prevRid].Load(); rp != nil {
			cell := (*rp)[curLid]
			if cell == Invalid {
				return 0, false
			}
			return int64(cell), true
		}
	}
	cell, ok := m.EncodedCell(prevRid, curLid)
	if !ok {
		return 0, false
	}
	raw, ok := safeint.Sub64(int64(cell), m.connOffset)
	if !ok {
		return 0, false
	}
	scaled, ok := safeint.Mul64(raw, m.connScale)
	if !ok {
		return 0, false
	}
	return scaled, true
}

func unzigzag16(z uint16) int16 {
	return int16(z>>1) ^ -int16(z&1)
}

func zigzag16(v int16) uint16 {
	return uint16(v<<1) ^ uint16(v>>15)
}

// Size returns (rsize, lsize).
func (m *Matrix) Size() (rsize, lsize int) {
	if m == nil {
		return 0, 0
	}
	return m.rsize, m.lsize
}

// InvalidCount returns the number of forbidden cells.
func (m *Matrix) InvalidCount() int {
	if m == nil {
		return 0
	}
	return m.invalid
}

// FileSize returns the loaded file's size in bytes.
func (m *Matrix) FileSize() int {
	if m == nil {
		return 0
	}
	return m.fileSize
}

// Stats returns a snapshot of matrix metadata.
func (m *Matrix) Stats() Stats {
	if m == nil {
		return Stats{}
	}
	return Stats{
		Rows: m.rsize, Cols: m.lsize, Invalid: m.invalid, FileSize: m.fileSize,
		SourceChecksum: m.sourceChecksum, ConnOffset: m.connOffset, ConnScale: m.connScale,
	}
}

// Close releases cached rows and unmaps the underlying file mapping.
func (m *Matrix) Close() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed.Swap(true) {
		return nil
	}
	for i := range m.rows {
		m.rows[i].Store(nil)
	}
	err := mmap.Unmap(m.raw, m.mapped)
	m.raw = nil
	m.mapped = false
	m.rowOff = nil
	return err
}

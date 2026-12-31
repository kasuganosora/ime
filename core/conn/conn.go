// Package conn reads and writes Sora's compact connection matrix format
// (IMCN v1). Rows are indexed by the previous token's right class (rid), and
// columns by the current token's left class (lid), matching the
// previous.rid -> current.lid direction used by the Japanese decoder.
package conn

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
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

// Matrix is an immutable, fully expanded connection table. Methods are safe
// for concurrent use after Load returns.
type Matrix struct {
	rsize          int
	lsize          int
	cells          []uint16 // row-major encoded cells (including Invalid)
	invalid        int
	fileSize       int
	sourceChecksum uint32
	connOffset     int64
	connScale      int64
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
		return nil, fmt.Errorf("conn: %s: file size %d outside [%d,%d]", path, st.Size(), HeaderSize, maxFileSize)
	}
	b := make([]byte, int(st.Size()))
	if _, err := io.ReadFull(f, b); err != nil {
		return nil, err
	}
	return b, nil
}

// Load reads a matrix with the default identity cost transformation
// (ConnOffset=0, ConnScale=1). This is suitable for an already-quantized
// non-negative matrix such as azooKey's negative-score connection costs.
func Load(path string) (*Matrix, error) {
	return LoadWithOptions(path, Options{ConnScale: 1})
}

// LoadWithOptions reads and fully validates a matrix. Every row is decoded
// before returning, so a malformed or out-of-range cell is an error rather
// than a silent zero cost.
func LoadWithOptions(path string, opts Options) (*Matrix, error) {
	if opts.ConnScale <= 0 {
		return nil, fmt.Errorf("conn: invalid ConnScale %d", opts.ConnScale)
	}
	b, err := readFileLimited(path)
	if err != nil {
		return nil, fmt.Errorf("conn: read %s: %w", path, err)
	}
	if len(b) < HeaderSize {
		return nil, fmt.Errorf("conn: %s: smaller than header", path)
	}
	if string(b[0:4]) != Magic {
		return nil, fmt.Errorf("conn: %s: bad magic %q", path, b[0:4])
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
	invalid := int(binary.LittleEndian.Uint32(b[12:16]))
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
	if invalid > rsize*lsize {
		return nil, fmt.Errorf("conn: invalid count %d exceeds cells %d", invalid, rsize*lsize)
	}
	cells := make([]uint16, rsize*lsize)
	actualInvalid := 0
	for r := 0; r < rsize; r++ {
		start := int(dataStart) + int(rowOff[r])
		end := int(dataStart) + int(rowOff[r+1])
		row := b[start:end]
		if len(row) < 2 {
			return nil, fmt.Errorf("conn: row %d too short", r)
		}
		mode := int(binary.LittleEndian.Uint16(row[0:2]))
		p := 2
		prev := mode
		for c := 0; c < lsize; c++ {
			if p >= len(row) {
				return nil, fmt.Errorf("conn: row %d column %d missing", r, c)
			}
			z, n := binary.Uvarint(row[p:])
			if n <= 0 || z > 0xFFFF {
				return nil, fmt.Errorf("conn: row %d column %d bad delta", r, c)
			}
			p += n
			delta := unzigzag16(uint16(z))
			v := prev + int(delta)
			if v < 0 || v > Invalid {
				return nil, fmt.Errorf("conn: row %d column %d out of range %d", r, c, v)
			}
			cells[r*lsize+c] = uint16(v)
			if v == Invalid {
				actualInvalid++
			}
			prev = v
		}
		if p != len(row) {
			return nil, fmt.Errorf("conn: row %d trailing bytes at %d of %d", r, p, len(row))
		}
	}
	if actualInvalid != invalid {
		return nil, fmt.Errorf("conn: invalid cell count header %d != actual %d", invalid, actualInvalid)
	}
	return &Matrix{
		rsize:          rsize,
		lsize:          lsize,
		cells:          cells,
		invalid:        invalid,
		fileSize:       len(b),
		sourceChecksum: checksum,
		connOffset:     opts.ConnOffset,
		connScale:      opts.ConnScale,
	}, nil
}

// EncodedCell returns a stored cell before offset removal and scaling.
// Invalid cells return ok=false.
func (m *Matrix) EncodedCell(prevRid, curLid int) (cell uint16, ok bool) {
	if m == nil || m.cells == nil || prevRid < 0 || prevRid >= m.rsize || curLid < 0 || curLid >= m.lsize {
		return 0, false
	}
	cell = m.cells[prevRid*m.lsize+curLid]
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
	cell, ok := m.EncodedCell(prevRid, curLid)
	if !ok {
		return 0, false
	}
	raw, ok := sub64(int64(cell), m.connOffset)
	if !ok {
		return 0, false
	}
	scaled, ok := mul64(raw, m.connScale)
	if !ok {
		return 0, false
	}
	return scaled, true
}

func sub64(a, b int64) (int64, bool) {
	if b > 0 && a < math.MinInt64+b {
		return 0, false
	}
	if b < 0 && a > math.MaxInt64+b {
		return 0, false
	}
	return a - b, true
}

func mul64(a, b int64) (int64, bool) {
	if a == 0 || b == 0 {
		return 0, true
	}
	if a > 0 {
		if b > 0 {
			if a > math.MaxInt64/b {
				return 0, false
			}
		} else if b < math.MinInt64/a {
			return 0, false
		}
	} else {
		if b > 0 {
			if a < math.MinInt64/b {
				return 0, false
			}
		} else if a < math.MaxInt64/b {
			return 0, false
		}
	}
	return a * b, true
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

// Close releases the expanded cells. The Matrix must not be used afterwards.
func (m *Matrix) Close() error {
	if m == nil {
		return nil
	}
	m.cells = nil
	return nil
}

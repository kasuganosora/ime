package conn

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
)

// WriteOptions carries header metadata for a compiled matrix. SourceChecksum
// is provenance only; package integrity comes from the manifest's SHA-256.
type WriteOptions struct {
	SourceChecksum uint32
}

func encodeMatrix(rsize, lsize int, cells []uint16, opts WriteOptions) ([]byte, error) {
	if rsize <= 0 || lsize <= 0 || rsize > maxDimension || lsize > maxDimension {
		return nil, fmt.Errorf("conn: invalid dimensions %dx%d", rsize, lsize)
	}
	if rsize*lsize > maxCells {
		return nil, fmt.Errorf("conn: matrix %dx%d exceeds cell limit", rsize, lsize)
	}
	if len(cells) != rsize*lsize {
		return nil, fmt.Errorf("conn: cells length %d != %d", len(cells), rsize*lsize)
	}
	rowOff := make([]uint32, rsize+1)
	data := make([]byte, 0, rsize*(2+lsize))
	invalidCount := 0
	for r := 0; r < rsize; r++ {
		row := cells[r*lsize : (r+1)*lsize]
		counts := make(map[uint16]int, 64)
		for _, cell := range row {
			if cell > Invalid {
				return nil, fmt.Errorf("conn: row %d contains cell %d above INVALID bound", r, cell)
			}
			counts[cell]++
			if cell == Invalid {
				invalidCount++
			}
		}
		mode := uint16(0)
		best := -1
		for value, count := range counts {
			if count > best || count == best && value < mode {
				mode = value
				best = count
			}
		}
		rowOff[r] = uint32(len(data))
		data = append(data, byte(mode), byte(mode>>8))
		prev := int(mode)
		for _, cell := range row {
			delta := int(cell) - prev
			if delta < math.MinInt16 || delta > math.MaxInt16 {
				return nil, fmt.Errorf("conn: row %d delta %d does not fit int16", r, delta)
			}
			var buf [10]byte
			n := binary.PutUvarint(buf[:], uint64(zigzag16(int16(delta))))
			data = append(data, buf[:n]...)
			prev = int(cell)
		}
	}
	rowOff[rsize] = uint32(len(data))
	if uint64(len(data)) > math.MaxUint32 {
		return nil, fmt.Errorf("conn: data too large")
	}
	modeBytes := uint32(4 * rsize)
	out := make([]byte, HeaderSize+4*(rsize+1)+len(data))
	copy(out[0:4], Magic)
	binary.LittleEndian.PutUint16(out[4:6], Version)
	binary.LittleEndian.PutUint16(out[6:8], uint16(rsize))
	binary.LittleEndian.PutUint16(out[8:10], uint16(lsize))
	binary.LittleEndian.PutUint16(out[10:12], 0)
	binary.LittleEndian.PutUint32(out[12:16], uint32(invalidCount))
	binary.LittleEndian.PutUint32(out[16:20], modeBytes)
	binary.LittleEndian.PutUint32(out[20:24], uint32(len(data)))
	binary.LittleEndian.PutUint32(out[24:28], opts.SourceChecksum)
	binary.LittleEndian.PutUint32(out[28:32], 0)
	for i := 0; i <= rsize; i++ {
		binary.LittleEndian.PutUint32(out[HeaderSize+4*i:], rowOff[i])
	}
	copy(out[HeaderSize+4*(rsize+1):], data)
	return out, nil
}

func writeFileAtomic(path string, data []byte) error {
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

// WriteFile encodes a fully populated matrix and writes it atomically. Cells
// use the v1 encoded domain 0..29999 with 30000 exclusively as the
// forbidden-transition sentinel. Profile offsets/scales are applied by the
// compiler before calling this writer and are reversed by LoadWithOptions.
func WriteFile(path string, rsize, lsize int, cells []uint16, opts WriteOptions) error {
	data, err := encodeMatrix(rsize, lsize, cells, opts)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(path, data); err != nil {
		return fmt.Errorf("conn: write %s: %w", path, err)
	}
	return nil
}

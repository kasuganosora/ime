package conn

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func sampleCells() ([]uint16, int, int) {
	return []uint16{
		8456, 8330, 7404, Invalid,
		0, 126, 100, Invalid,
		Invalid, Invalid, 0, 5,
	}, 3, 4
}

func TestWriteLoadRoundTripWithProfileCodec(t *testing.T) {
	cells, rows, cols := sampleCells()
	dir := t.TempDir()
	path := filepath.Join(dir, "conn.bin")
	if err := WriteFile(path, rows, cols, cells, WriteOptions{SourceChecksum: 0x12345678}); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != int(HeaderSize+4*(rows+1))+int(binary.LittleEndian.Uint32(raw[20:24])) {
		t.Fatalf("unexpected encoded layout len=%d", len(raw))
	}
	m, err := LoadWithOptions(path, Options{ConnOffset: 8456, ConnScale: 2})
	if err != nil {
		t.Fatalf("LoadWithOptions: %v", err)
	}
	if r, c := m.Size(); r != rows || c != cols {
		t.Fatalf("size = %dx%d", r, c)
	}
	if m.InvalidCount() != 4 {
		t.Fatalf("invalid count = %d, want 4", m.InvalidCount())
	}
	st := m.Stats()
	if st.Rows != rows || st.Cols != cols || st.Invalid != 4 || st.FileSize != len(raw) ||
		st.SourceChecksum != 0x12345678 || st.ConnOffset != 8456 || st.ConnScale != 2 {
		t.Fatalf("stats = %+v", st)
	}
	// Profile transformation: remove offset, then multiply.
	for _, tc := range []struct {
		row, col int
		want     int64
		ok       bool
	}{
		{0, 0, 0, true},
		{0, 1, -252, true},
		{0, 2, (-1052) * 2, true},
		{0, 3, 0, false},
		{1, 0, (-8456) * 2, true},
		{1, 1, (-8330) * 2, true},
		{2, 2, (-8456) * 2, true},
		{2, 3, (-8451) * 2, true},
		{3, 0, 0, false},
		{-1, 0, 0, false},
		{0, -1, 0, false},
	} {
		got, ok := m.Cost(tc.row, tc.col)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("Cost(%d,%d)=%d,%v want %d,%v", tc.row, tc.col, got, ok, tc.want, tc.ok)
		}
	}
	// EncodedCell never returns the INVALID sentinel as usable.
	if cell, ok := m.EncodedCell(0, 0); !ok || cell != 8456 {
		t.Fatalf("EncodedCell(0,0)=%d,%v", cell, ok)
	}
	if cell, ok := m.EncodedCell(0, 3); ok || cell != Invalid {
		t.Fatalf("EncodedCell(invalid)=%d,%v", cell, ok)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Cost(0, 0); ok {
		t.Fatal("closed matrix returned a cost")
	}
	if _, ok := m.EncodedCell(0, 0); ok {
		t.Fatal("closed matrix returned a cell")
	}
}

func TestConnectionDirectionIsRowRidColumnLid(t *testing.T) {
	cells, rows, cols := sampleCells()
	path := filepath.Join(t.TempDir(), "conn.bin")
	if err := WriteFile(path, rows, cols, cells, WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	m, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	// row 0 col 1 must equal the stored value at cells[1], not cells[cols].
	if got, ok := m.Cost(0, 1); !ok || got != int64(cells[1]) {
		t.Fatalf("Cost(0,1)=%d,%v want %d", got, ok, cells[1])
	}
	if got, ok := m.Cost(1, 0); !ok || got != int64(cells[cols]) {
		t.Fatalf("Cost(1,0)=%d,%v want %d", got, ok, cells[cols])
	}
}

func TestWriteIsDeterministicAndRejectsBadInput(t *testing.T) {
	cells, rows, cols := sampleCells()
	dir := t.TempDir()
	p1, p2 := filepath.Join(dir, "a.bin"), filepath.Join(dir, "b.bin")
	if err := WriteFile(p1, rows, cols, cells, WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(p2, rows, cols, cells, WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	a, _ := os.ReadFile(p1)
	b, _ := os.ReadFile(p2)
	if !bytes.Equal(a, b) {
		t.Fatal("same cells produced different bytes")
	}
	if err := WriteFile(filepath.Join(dir, "bad1.bin"), rows, cols, cells[:len(cells)-1], WriteOptions{}); err == nil {
		t.Fatal("wrong cell length accepted")
	}
	bad := append([]uint16(nil), cells...)
	bad[0] = 30001
	if err := WriteFile(filepath.Join(dir, "bad2.bin"), rows, cols, bad, WriteOptions{}); err == nil {
		t.Fatal("cell above INVALID bound accepted")
	}
	if _, err := encodeMatrix(0, cols, cells, WriteOptions{}); err == nil {
		t.Fatal("zero rows accepted")
	}
	if _, err := encodeMatrix(rows, cols, cells, WriteOptions{SourceChecksum: 1}); err != nil {
		t.Fatalf("encodeMatrix rejected sample: %v", err)
	}
}

func TestLoadRejectsMalformedFiles(t *testing.T) {
	cells, rows, cols := sampleCells()
	base, err := encodeMatrix(rows, cols, cells, WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) string {
		p := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if _, err := LoadWithOptions(write("ok.bin", base), Options{ConnScale: 1}); err != nil {
		t.Fatalf("valid bytes rejected: %v", err)
	}
	cases := []struct {
		name string
		mut  func([]byte) []byte
	}{
		{"short header", func(b []byte) []byte { return b[:10] }},
		{"magic", func(b []byte) []byte { c := append([]byte(nil), b...); c[0] = 'X'; return c }},
		{"version", func(b []byte) []byte { c := append([]byte(nil), b...); c[4] = 2; return c }},
		{"dimensions", func(b []byte) []byte {
			c := append([]byte(nil), b...)
			binary.LittleEndian.PutUint16(c[6:8], 0)
			return c
		}},
		{"reserved 0x0A", func(b []byte) []byte { c := append([]byte(nil), b...); c[10] = 1; return c }},
		{"mode bytes", func(b []byte) []byte {
			c := append([]byte(nil), b...)
			binary.LittleEndian.PutUint32(c[16:20], 0)
			return c
		}},
		{"data bytes", func(b []byte) []byte {
			c := append([]byte(nil), b...)
			binary.LittleEndian.PutUint32(c[20:24], 0)
			return c
		}},
		{"reserved 0x1C", func(b []byte) []byte { c := append([]byte(nil), b...); c[28] = 1; return c }},
		{"invalid header count", func(b []byte) []byte {
			c := append([]byte(nil), b...)
			binary.LittleEndian.PutUint32(c[12:16], 0)
			return c
		}},
		{"truncated", func(b []byte) []byte { return append([]byte(nil), b[:len(b)-1]...) }},
		{"trailing byte", func(b []byte) []byte { return append(append([]byte(nil), b...), 0) }},
		{"row offset 0", func(b []byte) []byte {
			c := append([]byte(nil), b...)
			binary.LittleEndian.PutUint32(c[HeaderSize:], 1)
			return c
		}},
		{"row offsets decrease", func(b []byte) []byte {
			c := append([]byte(nil), b...)
			binary.LittleEndian.PutUint32(c[HeaderSize+8:], 0)
			return c
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := tc.mut(base)
			if _, err := LoadWithOptions(write("bad-"+tc.name+".bin", c), Options{ConnScale: 1}); err == nil {
				t.Fatalf("malformed file accepted: %s", tc.name)
			}
		})
	}
	if _, err := LoadWithOptions(write("scale0.bin", base), Options{ConnScale: 0}); err == nil {
		t.Fatal("zero ConnScale accepted")
	}
	if _, err := LoadWithOptions(write("scaleneg.bin", base), Options{ConnScale: -1}); err == nil {
		t.Fatal("negative ConnScale accepted")
	}
}

func TestOverflowAndExtremeOffsets(t *testing.T) {
	cells, rows, cols := sampleCells()
	path := filepath.Join(t.TempDir(), "conn.bin")
	if err := WriteFile(path, rows, cols, cells, WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	m, err := LoadWithOptions(path, Options{ConnOffset: math.MinInt64, ConnScale: math.MaxInt64})
	if err != nil {
		t.Fatalf("load with extreme options: %v", err)
	}
	if _, ok := m.Cost(0, 0); ok {
		t.Fatal("overflowing offset/scale returned a cost")
	}
	// Ensure INVALID remains forbidden even when the offset would otherwise
	// map it to a normal-looking number.
	m2, err := LoadWithOptions(path, Options{ConnOffset: -21544, ConnScale: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := m2.Cost(0, 3); ok {
		t.Fatalf("INVALID decoded to ordinary cost %d", got)
	}
}

func TestRowRoundTripAllCells(t *testing.T) {
	// Exercise row modes, deltas and the full allowed value range.
	rows, cols := 4, 33
	cells := make([]uint16, rows*cols)
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			switch (r + c) % 5 {
			case 0:
				cells[r*cols+c] = 30000
			case 1:
				cells[r*cols+c] = 29999
			case 2:
				cells[r*cols+c] = 0
			case 3:
				cells[r*cols+c] = uint16((r*cols + c) % 32768)
			default:
				cells[r*cols+c] = 127
			}
		}
	}
	path := filepath.Join(t.TempDir(), "conn.bin")
	if err := WriteFile(path, rows, cols, cells, WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	m, err := LoadWithOptions(path, Options{ConnOffset: -7, ConnScale: 3})
	if err != nil {
		t.Fatal(err)
	}
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			cell := cells[r*cols+c]
			got, ok := m.Cost(r, c)
			if cell == Invalid {
				if ok {
					t.Fatalf("invalid cell (%d,%d) returned cost %d", r, c, got)
				}
				continue
			}
			want := (int64(cell) + 7) * 3
			if !ok || got != want {
				t.Fatalf("Cost(%d,%d)=%d,%v want %d", r, c, got, ok, want)
			}
		}
	}
}

func TestConcurrentCostAndClose(t *testing.T) {
	cells, rows, cols := sampleCells()
	path := filepath.Join(t.TempDir(), "conn.bin")
	if err := WriteFile(path, rows, cols, cells, WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	m, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				_, _ = m.Cost(0, 1)
				_, _ = m.EncodedCell(1, 1)
			}
		}()
	}
	_ = m.Close()
	wg.Wait()
	if _, ok := m.Cost(0, 1); ok {
		t.Fatal("Cost after Close returned ok")
	}
}

func TestLoadRejectsSmallDataAndHighInvalidCount(t *testing.T) {
	// Construct a tiny header claiming 1000x1000 cells (1M cells) with 0 data bytes
	// and invalidU32 = 0xFFFFFFFF (which would look negative if cast to int32).
	rows, cols := 1000, 1000
	buf := make([]byte, HeaderSize+4*(rows+1))
	copy(buf[0:4], Magic)
	binary.LittleEndian.PutUint16(buf[4:6], Version)
	binary.LittleEndian.PutUint16(buf[6:8], uint16(rows))
	binary.LittleEndian.PutUint16(buf[8:10], uint16(cols))
	binary.LittleEndian.PutUint32(buf[12:16], 0xFFFFFFFF)
	binary.LittleEndian.PutUint32(buf[16:20], uint32(4*rows))
	binary.LittleEndian.PutUint32(buf[20:24], 0)
	path := filepath.Join(t.TempDir(), "inflated.bin")
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("inflated matrix with 0xFFFFFFFF invalid count accepted")
	}

	// Same inflated matrix with valid invalid=0 but undersized dataBytes.
	binary.LittleEndian.PutUint32(buf[12:16], 0)
	path2 := filepath.Join(t.TempDir(), "undersized.bin")
	if err := os.WriteFile(path2, buf, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path2); err == nil {
		t.Fatal("inflated matrix with undersized dataBytes accepted")
	}
}

func TestCloseReleasesMappingForRemoval(t *testing.T) {
	cells, rows, cols := sampleCells()
	path := filepath.Join(t.TempDir(), "removable.bin")
	if err := WriteFile(path, rows, cols, cells, WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	m, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	// Trigger lazy row decode for row 0 only; leave rows 1 and 2 undecoded.
	if got, ok := m.Cost(0, 1); !ok || got != int64(cells[1]) {
		t.Fatalf("Cost(0,1)=%d,%v", got, ok)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("os.Remove after Close failed (leaked mmap/handle?): %v", err)
	}
}

func TestFastVerifyMatchesStrict(t *testing.T) {
	cells, rows, cols := sampleCells()
	path := filepath.Join(t.TempDir(), "fast.bin")
	if err := WriteFile(path, rows, cols, cells, WriteOptions{SourceChecksum: 0xABCDEF01}); err != nil {
		t.Fatal(err)
	}
	strict, err := LoadWithOptions(path, Options{ConnOffset: 100, ConnScale: 2, FastVerify: false})
	if err != nil {
		t.Fatalf("strict Load: %v", err)
	}
	defer strict.Close()
	fast, err := LoadWithOptions(path, Options{ConnOffset: 100, ConnScale: 2, FastVerify: true})
	if err != nil {
		t.Fatalf("fast Load: %v", err)
	}
	defer fast.Close()

	if strict.Stats() != fast.Stats() {
		t.Fatalf("stats mismatch: strict=%+v fast=%+v", strict.Stats(), fast.Stats())
	}
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			ws, wOk := strict.Cost(r, c)
			gs, gOk := fast.Cost(r, c)
			if gs != ws || gOk != wOk {
				t.Fatalf("Cost(%d,%d) fast=(%d,%v) strict=(%d,%v)", r, c, gs, gOk, ws, wOk)
			}
		}
	}
}

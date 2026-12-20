package imecore

import (
	"os"
	"path/filepath"
	"testing"
)

func loadBigramForTest(t *testing.T) *Bigram {
	t.Helper()
	path := filepath.Join("..", "dicts", "imecore_bigram.bin")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("bigram file not available: %v", err)
	}
	b, err := LoadBigram(path)
	if err != nil {
		t.Fatalf("LoadBigram(%s) failed: %v", path, err)
	}
	return b
}

func TestBigramLoad(t *testing.T) {
	b := loadBigramForTest(t)
	if b.EntryCount < 1000000 {
		t.Errorf("EntryCount = %d, want >= 1000000", b.EntryCount)
	}
	if b.MaxScore() != 400 {
		t.Errorf("MaxScore() = %d, want 400", b.MaxScore())
	}
}

func TestBigramCostByIDMiss(t *testing.T) {
	b := loadBigramForTest(t)
	for _, p := range [][2]int{{1, 999999}, {0, 1}, {-1, 1}} {
		if _, ok := b.FindBigramByID(p[0], p[1]); ok {
			t.Errorf("FindBigramByID(%d,%d): expected miss", p[0], p[1])
		}
	}
	if got := b.BigramCostByID(1, 999999); got != DefaultBigramCost {
		t.Errorf("BigramCostByID miss = %v, want %v", got, DefaultBigramCost)
	}
}

func TestBigramCostString(t *testing.T) {
	b := loadBigramForTest(t)
	if got := b.BigramCost("你好", "吗"); got != DefaultBigramCost {
		t.Errorf("BigramCost unmapped = %v, want %v", got, DefaultBigramCost)
	}
}

func TestBigramLoadBadFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bad.bin")
	if err := os.WriteFile(p, []byte("NOPE"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadBigram(p); err == nil {
		t.Errorf("expected error for bad magic")
	}
	for _, buf := range [][]byte{nil, {}, []byte("IM"), []byte("IMCB")} {
		if _, err := ParseBigram(buf); err == nil {
			t.Errorf("ParseBigram(%q): expected error", buf)
		}
	}
	var nilB *Bigram
	if got := nilB.BigramCost("你", "好"); got != DefaultBigramCost {
		t.Errorf("nil BigramCost = %v, want %v", got, DefaultBigramCost)
	}
	if _, ok := nilB.FindBigramByID(1, 2); ok {
		t.Errorf("nil FindBigramByID: expected miss")
	}
}

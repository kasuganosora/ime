package imecore

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestMLPLoadAndForward(t *testing.T) {
	path := filepath.Join("..", "dicts", "imecore_rerank.bin")
	if _, err := os.Stat(path); err != nil {
		t.Skip("imecore_rerank.bin not available")
	}

	m, err := LoadMLP(path)
	if err != nil {
		t.Fatalf("LoadMLP failed: %v", err)
	}

	feat := make([]float32, MLPInputDim)
	for i := range feat {
		feat[i] = float32(i%7) * 0.1
	}

	score, err := m.Score(feat)
	if err != nil {
		t.Fatalf("Score failed: %v", err)
	}
	if math.IsNaN(float64(score)) || math.IsInf(float64(score), 0) {
		t.Fatalf("non-finite score: %v", score)
	}
	if _, err := m.Score(make([]float32, 10)); err == nil {
		t.Errorf("Score(dim=10): expected error")
	}
	var nilM *RerankMLP
	if _, err := nilM.Score(feat); err == nil {
		t.Errorf("nil Score: expected error")
	}
	if err := nilM.Close(); err != nil {
		t.Errorf("nil Close: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}

func TestParseMLPMalformedAndValid(t *testing.T) {
	for i, bad := range [][]byte{
		nil,
		{},
		[]byte("IM"),
		[]byte("IMCM"),
		[]byte("NOPE01234567890123456789"),
		[]byte("IMCM\x01\x00\x00\x00\x65\x00\x00\x00\xa8\x00\x00\x00\xa8\x00\x00\x00\x01\x00\x00\x00"),
	} {
		if _, err := ParseMLP(bad); err == nil {
			t.Fatalf("case %d: ParseMLP(len=%d) expected error", i, len(bad))
		}
	}

	raw := buildMinimalIMCM()
	m, err := ParseMLP(raw)
	if err != nil {
		t.Fatalf("ParseMLP(valid): %v", err)
	}
	feat := make([]float32, MLPInputDim)
	feat[0] = 2.0
	sc, err := m.Score(feat)
	if err != nil || math.Abs(float64(sc-3.0)) > 1e-5 {
		t.Fatalf("ParseMLP Score = (%v, %v), want (3.0, nil)", sc, err)
	}
	if _, err := ParseMLP(raw[:len(raw)-4]); err == nil {
		t.Fatal("ParseMLP(truncated weights) expected error")
	}
}


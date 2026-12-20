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
}

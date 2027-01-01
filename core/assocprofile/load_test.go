package assocprofile

import (
	"math"
	"testing"

	imecore "github.com/kasuganosora/ime/core"
)

func TestLoadPairedDisarmsBeforeFailure(t *testing.T) {
	e := imecore.NewEngine(imecore.DefaultConfig())
	defer e.Close()
	dir := t.TempDir()
	if _, err := LoadPaired(nil, dir, 1, 1); err == nil {
		t.Fatal("accepted nil engine")
	}
	for _, p := range [][2]float64{{math.NaN(), 1}, {1, -1}, {math.Inf(1), 1}, {1, 1}} {
		if err := e.SetAssocRankMode(imecore.AssocRankEnabled); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadPaired(e, dir, p[0], p[1]); err == nil {
			t.Fatalf("accepted invalid parameters or missing data for %v", p)
		}
		if e.AssocRankStatus().Mode != imecore.AssocRankOff {
			t.Fatal("rank mode survived a failed reload")
		}
	}
}

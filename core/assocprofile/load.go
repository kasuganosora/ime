// Package assocprofile loads optional association rankers whose zero auxiliary
// feature has a learned meaning for an individual missing head. Such rankers
// must be disabled when the entire IMAX file is absent or rejected.
package assocprofile

import (
	"errors"

	imecore "github.com/kasuganosora/ime/core"
)

// LoadPaired loads a data directory and enables bounded reranking of the first
// two rule candidates only when both IMAR and its matching IMAX are valid.
// Missing or invalid optional files leave rule ranking on. Use AssocRankStatus
// for diagnostics. The returned count and data errors come from LoadDataDir.
//
// Call this for each reload while the caller has exclusive access to e. To
// update a live service, load a fresh engine before replacing the serving one.
func LoadPaired(e *imecore.Engine, dir string, scale, limit float64) (int, error) {
	if e == nil {
		return 0, errors.New("assocprofile: nil engine")
	}
	if err := e.SetAssocRankMode(imecore.AssocRankOff); err != nil {
		return 0, err
	}
	if err := e.SetAssocRankBlend(scale, limit); err != nil {
		return 0, err
	}
	e.SetAssocRankTopPairOnly(false)
	if err := e.SetAssocRankWindow(2); err != nil {
		return 0, err
	}
	n, err := e.LoadDataDir(dir)
	if err != nil {
		return n, err
	}
	status := e.AssocRankStatus()
	if !status.Loaded || !status.AuxLoaded || scale == 0 || limit == 0 {
		return n, nil
	}
	return n, e.SetAssocRankMode(imecore.AssocRankEnabled)
}

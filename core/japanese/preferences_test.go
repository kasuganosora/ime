package japanese

import (
	"reflect"
	"testing"
)

func TestApplyPreferencesJapaneseDefaults(t *testing.T) {
	s := sessionFor(t, cityLexicon(), SessionOptions{})
	if err := s.ApplyPreferences(3, true, true, true); err != nil {
		t.Fatalf("ApplyPreferences: %v", err)
	}
	snap := s.Snapshot()
	if snap.PageSize != 3 || !snap.FullWidth || !snap.ASCIIPunct || !snap.ShowReading {
		t.Fatalf("first preference application = %+v", snap)
	}
	// Manual session toggles override defaults until a stored default changes.
	s.SetFullWidth(false)
	s.SetASCIIPunct(false)
	s.SetShowReading(false)
	if err := s.SetPageSize(2); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyPreferences(3, true, true, true); err != nil {
		t.Fatal(err)
	}
	snap = s.Snapshot()
	if snap.PageSize != 2 || snap.FullWidth || snap.ASCIIPunct || snap.ShowReading {
		t.Fatalf("unchanged defaults overwrote manual toggles: %+v", snap)
	}
	// Changing the stored page-size default resets it; unchanged boolean
	// defaults still leave manual boolean toggles alone.
	if err := s.ApplyPreferences(4, true, true, true); err != nil {
		t.Fatal(err)
	}
	snap = s.Snapshot()
	if snap.PageSize != 4 || snap.FullWidth || snap.ASCIIPunct || snap.ShowReading {
		t.Fatalf("changed page default / manual booleans = %+v", snap)
	}
	// A changed boolean default resets that toggle.
	if err := s.ApplyPreferences(4, false, true, true); err != nil {
		t.Fatal(err)
	}
	if snap = s.Snapshot(); snap.FullWidth {
		t.Fatalf("changed full-width default did not apply: %+v", snap)
	}
	// Manually re-enable all booleans, then prove unchanged defaults preserve
	// them and changed defaults replace them.
	s.SetFullWidth(true)
	s.SetASCIIPunct(true)
	s.SetShowReading(true)
	if err := s.SetPageSize(1); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyPreferences(4, false, true, true); err != nil {
		t.Fatal(err)
	}
	snap = s.Snapshot()
	if snap.PageSize != 1 || !snap.FullWidth || !snap.ASCIIPunct || !snap.ShowReading {
		t.Fatalf("manual state lost with unchanged defaults: %+v", snap)
	}
	if err := s.ApplyPreferences(5, true, false, false); err != nil {
		t.Fatal(err)
	}
	snap = s.Snapshot()
	if snap.PageSize != 5 || !snap.FullWidth || snap.ASCIIPunct || snap.ShowReading {
		t.Fatalf("changed defaults not applied: %+v", snap)
	}
}

func TestApplyPreferencesDoesNotRerankFrozenCandidates(t *testing.T) {
	s := sessionFor(t, cityLexicon(), SessionOptions{MaxCandidates: 20})
	if err := s.SetInput("nihongo"); err != nil {
		t.Fatal(err)
	}
	if r := s.ProcessKey(' ', false, false); !r.Handled || r.Done {
		t.Fatalf("Space = %+v", r)
	}
	before := s.Snapshot()
	if before.Phase != PhaseConverted || len(before.Candidates) == 0 {
		t.Fatalf("expected frozen candidates: %+v", before)
	}
	if r := s.ProcessKey(keyDown, false, false); !r.Handled || r.Done {
		t.Fatalf("Down = %+v", r)
	}
	selected := s.Snapshot().Selected
	if err := s.ApplyPreferences(2, true, true, true); err != nil {
		t.Fatal(err)
	}
	after := s.Snapshot()
	if after.Phase != PhaseConverted || after.Selected != selected {
		t.Fatalf("preference reload changed frozen phase/selection: %+v", after)
	}
	beforeSurfaces := candidateSurfacesJ(before.Candidates)
	afterSurfaces := candidateSurfacesJ(after.Candidates)
	if !reflect.DeepEqual(beforeSurfaces, afterSurfaces) {
		t.Fatalf("preference reload reranked frozen candidates: %v -> %v", beforeSurfaces, afterSurfaces)
	}
	if after.PageSize != 2 || !after.FullWidth || !after.ASCIIPunct || !after.ShowReading {
		t.Fatalf("preferences not reflected in snapshot: %+v", after)
	}
	if got := s.ProcessKey(keyReturn, false, false); !got.Done || got.Committed != after.Candidates[after.Selected].Surface {
		t.Fatalf("frozen selection commit = %+v", got)
	}
}

func TestApplyPreferencesRejectsInvalidPageSize(t *testing.T) {
	s := sessionFor(t, cityLexicon(), SessionOptions{})
	before := s.Snapshot()
	for _, n := range []int{0, -1, 10} {
		if err := s.ApplyPreferences(n, true, true, true); err == nil {
			t.Fatalf("invalid page size %d accepted", n)
		}
	}
	after := s.Snapshot()
	if after.PageSize != before.PageSize || after.FullWidth != before.FullWidth ||
		after.ASCIIPunct != before.ASCIIPunct || after.ShowReading != before.ShowReading || after.Generation != before.Generation {
		t.Fatalf("invalid preference call changed session: %+v -> %+v", before, after)
	}
}

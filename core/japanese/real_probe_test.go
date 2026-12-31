package japanese

import (
	"os"
	"testing"
)

// TestRealPackSessionProbe is opt-in. Set SORA_JA_PACK_DIR to a pack built by
// cmd/ja-dict-compile from the pinned public azooKey snapshot.
func TestRealPackSessionProbe(t *testing.T) {
	dir := os.Getenv("SORA_JA_PACK_DIR")
	if dir == "" {
		t.Skip("SORA_JA_PACK_DIR not set")
	}
	rt, err := LoadRuntime(dir)
	if err != nil {
		t.Fatalf("LoadRuntime: %v", err)
	}
	s, err := NewSession(rt, SessionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range []byte("nihongo") {
		if r := s.ProcessKey(uint32(ch), false, false); !r.Handled || r.Done {
			t.Fatalf("nihongo key %q = %+v", ch, r)
		}
	}
	snap := s.Snapshot()
	if snap.Preedit != "にほんご" || len(snap.Candidates) == 0 || snap.Candidates[0].Surface != "日本語" {
		t.Fatalf("real pack nihongo snapshot = %+v", snap)
	}
	for _, required := range []string{"にほんご", "ニホンゴ"} {
		if _, ok := findCandidateJ(snap.Candidates, required); !ok {
			t.Fatalf("real pack missing %q in %v", required, candidateSurfacesJ(snap.Candidates))
		}
	}
	if r := s.ProcessKey(' ', false, false); !r.Handled || r.Done {
		t.Fatalf("real pack Space = %+v", r)
	}
	if snap := s.Snapshot(); snap.Phase != PhaseConverted || snap.Preedit != "日本語" {
		t.Fatalf("real pack converted = %+v", snap)
	}
	wantDone(t, s.ProcessKey(keyReturn, false, false), "日本語")

	// Direct Enter is whole-reading hiragana.
	s, _ = NewSession(rt, SessionOptions{})
	if err := s.SetInput("nihongo"); err != nil {
		t.Fatal(err)
	}
	wantDone(t, s.ProcessKey(keyReturn, false, false), "にほんご")

	// hon / Space / Esc / a trajectory from the plan acceptance matrix.
	s, _ = NewSession(rt, SessionOptions{})
	for _, ch := range []byte("hon") {
		if r := s.ProcessKey(uint32(ch), false, false); !r.Handled || r.Done {
			t.Fatalf("hon key %q = %+v", ch, r)
		}
	}
	if snap := s.Snapshot(); snap.Preedit != "ほn" || len(snap.Candidates) == 0 || snap.Candidates[0].Surface != "本" {
		t.Fatalf("real pack hon snapshot = %+v", snap)
	}
	if r := s.ProcessKey(' ', false, false); !r.Handled || r.Done {
		t.Fatalf("hon Space = %+v", r)
	}
	if r := s.ProcessKey(keyEscape, false, false); !r.Handled || r.Done {
		t.Fatalf("hon Esc = %+v", r)
	}
	if r := s.ProcessKey('a', false, false); !r.Handled || r.Done {
		t.Fatalf("hon Esc a = %+v", r)
	}
	if snap := s.Snapshot(); snap.Preedit != "ほな" {
		t.Fatalf("real pack hon+a preedit = %+v", snap)
	}
	wantDone(t, s.ProcessKey(keyReturn, false, false), "ほな")
}

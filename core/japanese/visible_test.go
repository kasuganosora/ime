package japanese

import (
	"testing"

	"github.com/kasuganosora/ime/core/ja"
)

func TestVisibleCandidatesDiagnostic(t *testing.T) {
	lex := ja.MemoryLexicon{
		"にほんご": {{Surface: "日本語", Cost: 1}},
		"ほん":   {{Surface: "本", Cost: 1}},
	}
	conv, err := ja.NewConverter(lex, nil, ja.ConverterParams{
		ConnScale: 0, UnlistedFixed: 1000, UnlistedPerRune: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := NewRuntime(conv)
	if err != nil {
		t.Fatal(err)
	}
	decoded := rt.Convert("にほんご")
	if len(decoded) == 0 || decoded[0].Surface != "日本語" {
		t.Fatalf("decoder top = %+v", decoded)
	}
	visible := rt.VisibleCandidates("にほんご", 4)
	if len(visible) == 0 || visible[0].Surface != "日本語" || !visible[0].HasCost {
		t.Fatalf("visible top = %+v", visible)
	}
	surfaces := make(map[string]JapaneseCandidate, len(visible))
	for _, c := range visible {
		surfaces[c.Surface] = c
	}
	if _, ok := surfaces["にほんご"]; !ok {
		t.Fatalf("whole-reading hiragana guard missing from visible list: %+v", visible)
	}
	if _, ok := surfaces["ニホンゴ"]; !ok {
		t.Fatalf("whole-reading katakana guard missing from visible list: %+v", visible)
	}
	if got := rt.VisibleCandidates("にほんご", 0); len(got) == 0 || len(got) > DefaultMaxCandidates {
		t.Fatalf("default visible limit = %d entries", len(got))
	}
	if got := rt.VisibleCandidates("にほんご", 1000); len(got) > MaxCandidateLimit {
		t.Fatalf("visible limit not capped: %d entries", len(got))
	}
	// Diagnostics must not consume or change session state.
	s, err := NewSession(rt, SessionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.ProcessKey('n', false, false); got.Done {
		t.Fatal("session unexpectedly completed on first key")
	}
	before := s.Snapshot()
	_ = rt.VisibleCandidates("にほんご", 4)
	if after := s.Snapshot(); after.Generation != before.Generation ||
		after.Phase != before.Phase || len(after.Candidates) != len(before.Candidates) {
		t.Fatalf("diagnostic call changed session: %+v -> %+v", before, after)
	}
}

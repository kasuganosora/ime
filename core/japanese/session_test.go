package japanese

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/kasuganosora/ime/core/ja"
)

func runtimeFor(t *testing.T, lex ja.MemoryLexicon) *Runtime {
	t.Helper()
	conv, err := ja.NewConverter(lex, nil, ja.ConverterParams{
		UnlistedFixed:   100000,
		UnlistedPerRune: 10,
		MaxCandidates:   32,
	})
	if err != nil {
		t.Fatalf("NewConverter: %v", err)
	}
	rt, err := NewRuntime(conv)
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	return rt
}

func sessionFor(t *testing.T, lex ja.MemoryLexicon, opts SessionOptions) *Session {
	t.Helper()
	s, err := NewSession(runtimeFor(t, lex), opts)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	return s
}

func cityLexicon() ja.MemoryLexicon {
	return ja.MemoryLexicon{
		"にほんご":   {{Surface: "日本語", Cost: 10, Lid: 0, Rid: 0}},
		"にほん":    {{Surface: "日本", Cost: 5, Lid: 0, Rid: 0}},
		"ご":      {{Surface: "語", Cost: 50, Lid: 0, Rid: 0}, {Surface: "御", Cost: 6, Lid: 0, Rid: 0}},
		"ほん":     {{Surface: "本", Cost: 3, Lid: 0, Rid: 0}},
		"とうきょうと": {{Surface: "東京都", Cost: 1, Lid: 0, Rid: 0}},
		"とうきょう":  {{Surface: "東京", Cost: 2, Lid: 0, Rid: 0}},
		"と":      {{Surface: "と", Cost: 0, Lid: 0, Rid: 0}},
		"がっこう":   {{Surface: "学校", Cost: 4, Lid: 0, Rid: 0}},
		"きょう":    {{Surface: "今日", Cost: 5, Lid: 0, Rid: 0}},
	}
}

func candidateSurfacesJ(cands []JapaneseCandidate) []string {
	out := make([]string, len(cands))
	for i, c := range cands {
		out[i] = c.Surface
	}
	return out
}

func findCandidateJ(cands []JapaneseCandidate, surface string) (JapaneseCandidate, bool) {
	for _, c := range cands {
		if c.Surface == surface {
			return c, true
		}
	}
	return JapaneseCandidate{}, false
}

func wantDone(t *testing.T, r KeyResult, text string) {
	t.Helper()
	if !r.Handled || !r.Done || r.Committed != text {
		t.Fatalf("result = %+v, want Handled+Done %q", r, text)
	}
}

func wantEditing(t *testing.T, r KeyResult) {
	t.Helper()
	if !r.Handled || r.Done || r.Committed != "" {
		t.Fatalf("result = %+v, want handled editing", r)
	}
}

func TestNihongoTrajectory(t *testing.T) {
	s := sessionFor(t, cityLexicon(), SessionOptions{})
	want := []string{"n", "に", "にh", "にほ", "にほn", "にほんg", "にほんご"}
	for i, ch := range []byte("nihongo") {
		r := s.ProcessKey(uint32(ch), false, false)
		if !r.Handled || r.Done {
			t.Fatalf("key %q result = %+v", ch, r)
		}
		snap := s.Snapshot()
		if snap.Preedit != want[i] {
			t.Fatalf("after %q preedit = %q, want %q", "nihongo"[:i+1], snap.Preedit, want[i])
		}
		if snap.Raw != "nihongo"[:i+1] || snap.Caret != i+1 {
			t.Fatalf("after %q raw/caret = %q/%d", "nihongo"[:i+1], snap.Raw, snap.Caret)
		}
	}
	snap := s.Snapshot()
	if snap.Phase != PhaseComposingRaw || !snap.CanConvert || snap.LookupReading != "にほんご" {
		t.Fatalf("final composition = %+v", snap)
	}
	if len(snap.Candidates) == 0 || snap.Candidates[0].Surface != "日本語" ||
		snap.Candidates[0].Reading != "にほんご" || !snap.Candidates[0].HasCost {
		t.Fatalf("top candidate = %+v", snap.Candidates)
	}
	for _, required := range []string{"にほんご", "ニホンゴ"} {
		if _, ok := findCandidateJ(snap.Candidates, required); !ok {
			t.Fatalf("missing required surface %q in %v", required, candidateSurfacesJ(snap.Candidates))
		}
	}
	if snap.Selected != 0 || snap.Page != 0 || snap.Highlighted != 0 {
		t.Fatalf("preview selection/page/highlight = %d/%d/%d", snap.Selected, snap.Page, snap.Highlighted)
	}
	wantDone(t, s.ProcessKey(keyReturn, false, false), "にほんご")
	snap = s.Snapshot()
	if snap.Phase != PhaseIdle || snap.Raw != "" || snap.Preedit != "" ||
		snap.TotalCandidates != 0 || snap.Selected != -1 || snap.Hint != "" {
		t.Fatalf("idle after direct Enter: %+v", snap)
	}
}

func TestNihongoSpaceEnter(t *testing.T) {
	s := sessionFor(t, cityLexicon(), SessionOptions{MaxCandidates: 20})
	for _, ch := range []byte("nihongo") {
		s.ProcessKey(uint32(ch), false, false)
	}
	r := s.ProcessKey(' ', false, false)
	wantEditing(t, r)
	snap := s.Snapshot()
	if snap.Phase != PhaseConverted || snap.Selected != 0 || snap.Candidates[0].Surface != "日本語" {
		t.Fatalf("after Space: %+v", snap)
	}
	if snap.Preedit != "日本語" || snap.PreeditCursorBytes != len("日本語") {
		t.Fatalf("converted preedit cursor = %q/%d", snap.Preedit, snap.PreeditCursorBytes)
	}
	if snap.Raw != "nihongo" || snap.Caret != len("nihongo") {
		t.Fatalf("frozen raw/caret = %q/%d", snap.Raw, snap.Caret)
	}
	wantDone(t, s.ProcessKey(keyReturn, false, false), "日本語")
	if snap := s.Snapshot(); snap.Phase != PhaseIdle || snap.Raw != "" {
		t.Fatalf("after Enter: %+v", snap)
	}
}

func TestSpaceCyclesAndWraps(t *testing.T) {
	s := sessionFor(t, cityLexicon(), SessionOptions{MaxCandidates: 20})
	if err := s.SetInput("nihongo"); err != nil {
		t.Fatal(err)
	}
	wantEditing(t, s.ProcessKey(' ', false, false))
	first := s.Snapshot()
	if first.Phase != PhaseConverted || first.Selected != 0 {
		t.Fatalf("first Space snapshot = %+v", first)
	}
	n := len(first.Candidates)
	if n < 3 {
		t.Fatalf("need at least 3 candidates, got %d", n)
	}
	for i := 1; i <= n; i++ {
		wantEditing(t, s.ProcessKey(' ', false, false))
		snap := s.Snapshot()
		if snap.Selected != i%n {
			t.Fatalf("after %d Space selected = %d, want %d", i+1, snap.Selected, i%n)
		}
		if snap.Preedit != snap.Candidates[snap.Selected].Surface ||
			snap.PreeditCursorBytes != len(snap.Preedit) {
			t.Fatalf("visible preedit = %q cursor %d, selected %+v", snap.Preedit, snap.PreeditCursorBytes, snap.Candidates[snap.Selected])
		}
	}
	// Shift+Space and Up move back one and wrap.
	wantEditing(t, s.ProcessKey(' ', true, false))
	if snap := s.Snapshot(); snap.Selected != n-1 {
		t.Fatalf("Shift+Space selected = %d, want %d", snap.Selected, n-1)
	}
	wantEditing(t, s.ProcessKey(keyUp, false, false))
	if snap := s.Snapshot(); snap.Selected != n-2 {
		t.Fatalf("Up selected = %d, want %d", snap.Selected, n-2)
	}
	r := s.ProcessKey(keyReturn, false, false)
	if !r.Handled || !r.Done || r.Committed == "" {
		t.Fatalf("final Enter result = %+v", r)
	}
}

func TestSpaceUndoAndContinuousInput(t *testing.T) {
	s := sessionFor(t, cityLexicon(), SessionOptions{})
	if err := s.SetInput("nihongo"); err != nil {
		t.Fatal(err)
	}
	wantEditing(t, s.ProcessKey(' ', false, false))
	wantEditing(t, s.ProcessKey(keyEscape, false, false))
	snap := s.Snapshot()
	if snap.Phase != PhaseComposingRaw || snap.Raw != "nihongo" || snap.Caret != 7 ||
		snap.Preedit != "にほんご" || snap.Selected != 0 {
		t.Fatalf("after Esc undo: %+v", snap)
	}
	// The preview must be re-frozen on the next Space.
	wantEditing(t, s.ProcessKey(' ', false, false))
	if snap := s.Snapshot(); snap.Phase != PhaseConverted || snap.Selected != 0 {
		t.Fatalf("re-freeze: %+v", snap)
	}
	// Lowercase letter in Converted commits once and starts the next segment.
	r := s.ProcessKey('d', false, false)
	wantDone(t, r, "日本語")
	snap = s.Snapshot()
	if snap.Phase != PhaseComposingRaw || snap.Raw != "d" || snap.Caret != 1 ||
		snap.Preedit != "d" || snap.TotalCandidates != 0 {
		t.Fatalf("after next-segment letter: %+v", snap)
	}
	wantDone(t, s.ProcessKey(keyReturn, false, false), "d")

	// Comma after conversion commits surface + punctuation once.
	if err := s.SetInput("nihongo"); err != nil {
		t.Fatal(err)
	}
	wantEditing(t, s.ProcessKey(' ', false, false))
	wantDone(t, s.ProcessKey(',', false, false), "日本語、")
	if snap := s.Snapshot(); snap.Phase != PhaseIdle || snap.Raw != "" {
		t.Fatalf("after converted comma: %+v", snap)
	}
}

func TestHonAndKanaTrajectories(t *testing.T) {
	s := sessionFor(t, cityLexicon(), SessionOptions{MaxCandidates: 3})
	for i, ch := range []byte("hon") {
		wantEditing(t, s.ProcessKey(uint32(ch), false, false))
		wantPreedit := []string{"h", "ほ", "ほn"}[i]
		if snap := s.Snapshot(); snap.Preedit != wantPreedit {
			t.Fatalf("hon step %q preedit = %q, want %q", "hon"[:i+1], snap.Preedit, wantPreedit)
		}
	}
	snap := s.Snapshot()
	if snap.FinalText != "ほん" || snap.CanConvert != true || snap.Selected != 0 {
		t.Fatalf("hon snapshot = %+v", snap)
	}
	if got := candidateSurfacesJ(snap.Candidates); !reflect.DeepEqual(got, []string{"本", "ホン", "ほん"}) {
		t.Fatalf("hon candidates = %v", got)
	}
	wantEditing(t, s.ProcessKey(' ', false, false))
	if snap := s.Snapshot(); snap.Phase != PhaseConverted || snap.Preedit != "本" {
		t.Fatalf("hon after Space = %+v", snap)
	}
	wantEditing(t, s.ProcessKey(keyEscape, false, false))
	if snap := s.Snapshot(); snap.Preedit != "ほn" || snap.Phase != PhaseComposingRaw {
		t.Fatalf("hon after Esc = %+v", snap)
	}
	wantEditing(t, s.ProcessKey('a', false, false))
	snap = s.Snapshot()
	if snap.Preedit != "ほな" || snap.Raw != "hona" || snap.Caret != 4 || !snap.CanConvert {
		t.Fatalf("hon+a = %+v", snap)
	}
	wantDone(t, s.ProcessKey(keyReturn, false, false), "ほな")

	// Direct Enter with closed tail n.
	s = sessionFor(t, cityLexicon(), SessionOptions{})
	if err := s.SetInput("hon"); err != nil {
		t.Fatal(err)
	}
	wantDone(t, s.ProcessKey(keyReturn, false, false), "ほん")

	// honya/hony/hon'ya distinctions.
	s = sessionFor(t, cityLexicon(), SessionOptions{})
	if err := s.SetInput("honya"); err != nil {
		t.Fatal(err)
	}
	if snap := s.Snapshot(); snap.Preedit != "ほにゃ" {
		t.Fatalf("honya preedit = %q", snap.Preedit)
	}
	if err := s.SetInput("hony"); err != nil {
		t.Fatal(err)
	}
	snap = s.Snapshot()
	if snap.Preedit != "ほny" || snap.CanConvert || snap.TotalCandidates != 0 {
		t.Fatalf("hony snapshot = %+v", snap)
	}
	wantEditing(t, s.ProcessKey(keyDown, false, false))
	snap = s.Snapshot()
	if snap.Phase != PhaseComposingRaw || snap.Preedit != "ほny" || snap.Hint == "" {
		t.Fatalf("hony Down hint = %+v", snap)
	}
	wantDone(t, s.ProcessKey(keyReturn, false, false), "ほny")
	for _, tc := range []struct {
		raw, preedit, committed string
	}{
		{"hon'ya", "ほんや", "ほんや"},
		{"kon'ya", "こんや", "こんや"},
		{"tt", "っt", "っt"},
		{"kka", "っか", "っか"},
		{"n'", "ん", "ん"},
		{"nn", "ん", "ん"},
		{"nna", "んな", "んな"},
		{"nnya", "んにゃ", "んにゃ"},
		{"kyouha", "きょうは", "きょうは"},
	} {
		s = sessionFor(t, cityLexicon(), SessionOptions{})
		if err := s.SetInput(tc.raw); err != nil {
			t.Fatalf("SetInput(%q): %v", tc.raw, err)
		}
		if snap := s.Snapshot(); snap.Preedit != tc.preedit {
			t.Fatalf("%q preedit = %q, want %q", tc.raw, snap.Preedit, tc.preedit)
		}
		wantDone(t, s.ProcessKey(keyReturn, false, false), tc.committed)
	}
}

func TestIncompleteInputAndFunctionKeys(t *testing.T) {
	// Unfinished input never loses the tail and never manufactures candidates.
	for _, raw := range []string{"k", "ky", "sh", "tt", "hony"} {
		s := sessionFor(t, cityLexicon(), SessionOptions{})
		if err := s.SetInput(raw); err != nil {
			t.Fatal(err)
		}
		snap := s.Snapshot()
		if snap.CanConvert || snap.TotalCandidates != 0 || snap.LookupReading != "" {
			t.Fatalf("%q should not be convertible: %+v", raw, snap)
		}
		wantDone(t, s.ProcessKey(keyReturn, false, false), snap.FinalText)
	}
	// Space without candidates fixes FinalText; Down/Tab keep editing + hint.
	s := sessionFor(t, cityLexicon(), SessionOptions{})
	if err := s.SetInput("ky"); err != nil {
		t.Fatal(err)
	}
	wantEditing(t, s.ProcessKey(keyDown, false, false))
	if snap := s.Snapshot(); snap.Phase != PhaseComposingRaw || snap.Raw != "ky" || snap.Hint == "" {
		t.Fatalf("Down with no candidates = %+v", snap)
	}
	wantDone(t, s.ProcessKey(' ', false, false), "ky")

	// Function-key commits from raw editing.
	for _, tc := range []struct {
		raw     string
		key     uint32
		shift   bool
		commits string
	}{
		{"hon", keyF6, false, "ほん"},
		{"hon", keyF7, false, "ホン"},
		{"hon", keyF9, false, "ｈｏｎ"},
		{"hon", keyF10, false, "hon"},
		{"hon", keyReturn, true, "hon"},
		{"pa-thi-", keyF6, false, "ぱーてぃー"},
		{"pa-thi-", keyF7, false, "パーティー"},
		{"dhi", keyF7, false, "ディ"},
		{"va", keyF6, false, "ゔぁ"},
		{"vu", keyF6, false, "ゔ"},
		{"axtu", keyF6, false, "あっ"},
	} {
		s := sessionFor(t, cityLexicon(), SessionOptions{})
		if err := s.SetInput(tc.raw); err != nil {
			t.Fatal(err)
		}
		wantDone(t, s.ProcessKey(tc.key, tc.shift, false), tc.commits)
		if snap := s.Snapshot(); snap.Phase != PhaseIdle || snap.Raw != "" {
			t.Fatalf("%q F-key did not clear: %+v", tc.raw, snap)
		}
	}
	// Same function keys from Converted use the raw composition, not the
	// highlighted surface.
	for _, tc := range []struct {
		key     uint32
		shift   bool
		commits string
	}{
		{keyF6, false, "にほんご"},
		{keyF7, false, "ニホンゴ"},
		{keyF9, false, "ｎｉｈｏｎｇｏ"},
		{keyF10, false, "nihongo"},
		{keyReturn, true, "nihongo"},
	} {
		s := sessionFor(t, cityLexicon(), SessionOptions{})
		if err := s.SetInput("nihongo"); err != nil {
			t.Fatal(err)
		}
		wantEditing(t, s.ProcessKey(' ', false, false))
		wantDone(t, s.ProcessKey(tc.key, tc.shift, false), tc.commits)
	}
}

func TestUppercaseEditingAndPunctuation(t *testing.T) {
	// Uppercase inside raw editing matches lowercase romaji but preserves raw.
	s := sessionFor(t, cityLexicon(), SessionOptions{})
	wantEditing(t, s.ProcessKey('h', false, false))
	wantEditing(t, s.ProcessKey('o', false, false))
	wantEditing(t, s.ProcessKey('n', true, false))
	snap := s.Snapshot()
	if snap.Raw != "hoN" || snap.Preedit != "ほN" || snap.FinalText != "ほん" {
		t.Fatalf("uppercase raw editing = %+v", snap)
	}
	wantDone(t, s.ProcessKey(keyReturn, false, false), "ほん")

	// Japanese punctuation in editing and converted phases.
	s = sessionFor(t, cityLexicon(), SessionOptions{})
	if err := s.SetInput("kyouha"); err != nil {
		t.Fatal(err)
	}
	wantDone(t, s.ProcessKey(',', false, false), "きょうは、")
	s = sessionFor(t, cityLexicon(), SessionOptions{})
	if err := s.SetInput("kyouha"); err != nil {
		t.Fatal(err)
	}
	_ = s.ProcessKey('.', false, true)
	if snap := s.Snapshot(); !snap.ASCIIPunct {
		t.Fatal("Ctrl+. did not toggle ASCII punctuation")
	}
	wantDone(t, s.ProcessKey(',', false, false), "きょうは,")
	// Idle punctuation output follows the same toggle.
	s = sessionFor(t, cityLexicon(), SessionOptions{})
	wantDone(t, s.ProcessKey('.', false, false), "。")
	wantDone(t, s.ProcessKey('!', false, false), "！")
	_ = s.ProcessKey('.', false, true)
	wantDone(t, s.ProcessKey('.', false, false), ".")
	wantDone(t, s.ProcessKey('~', false, false), "~")

	// Full-width width mode affects idle direct characters, not Ctrl+. ASCII
	// punctuation mode.
	s = sessionFor(t, cityLexicon(), SessionOptions{})
	wantEditing(t, s.ProcessKey(' ', true, false))
	if snap := s.Snapshot(); !snap.FullWidth {
		t.Fatal("Shift+Space did not enable full-width mode")
	}
	wantDone(t, s.ProcessKey('3', false, false), "３")
	wantDone(t, s.ProcessKey(' ', false, false), "　")
	wantEditing(t, s.ProcessKey(' ', true, false))
	if snap := s.Snapshot(); snap.FullWidth {
		t.Fatal("second Shift+Space did not disable full-width mode")
	}
	wantDone(t, s.ProcessKey('0', false, false), "0")
	// Idle '-' and apostrophe pass through.
	if r := s.ProcessKey('-', false, false); r.Handled || r.Done {
		t.Fatalf("idle '-' result = %+v", r)
	}
	if r := s.ProcessKey('\'', false, false); r.Handled || r.Done {
		t.Fatalf("idle apostrophe result = %+v", r)
	}
	// Idle Enter/Escape/Backspace/navigation pass through.
	for _, key := range []uint32{keyReturn, keyEscape, keyBackspace, keyLeft, keyDelete, keyTab, keyPageDown, keyF8} {
		if r := s.ProcessKey(key, false, false); r.Handled || r.Done {
			t.Fatalf("idle key %#x result = %+v", key, r)
		}
	}
}

func TestKonnichiwaCompositionAndTailN(t *testing.T) {
	s := sessionFor(t, cityLexicon(), SessionOptions{})
	if err := s.SetInput("konnichiwa"); err != nil {
		t.Fatal(err)
	}
	if snap := s.Snapshot(); snap.Preedit != "こんにちわ" {
		t.Fatalf("konnichiwa preedit = %q", snap.Preedit)
	}
	for _, ch := range []byte("desu") {
		wantEditing(t, s.ProcessKey(uint32(ch), false, false))
	}
	if snap := s.Snapshot(); snap.Preedit != "こんにちわです" {
		t.Fatalf("konnichiwadesu preedit = %q", snap.Preedit)
	}
	if got := s.Snapshot().FinalText; got != "こんにちわです" {
		t.Fatalf("konnichiwadesu final = %q", got)
	}
}

func TestCaretMappingAndEvidence(t *testing.T) {
	s := sessionFor(t, cityLexicon(), SessionOptions{})
	if err := s.SetInput("kya"); err != nil {
		t.Fatal(err)
	}
	snap := s.Snapshot()
	if snap.Raw != "kya" || snap.Caret != 3 || snap.Preedit != "きゃ" || snap.PreeditCursorBytes != 6 {
		t.Fatalf("kya snapshot = %+v", snap)
	}
	wantEditing(t, s.ProcessKey(keyHome, false, false))
	carets := []int{0}
	cursors := []int{0}
	for i := 0; i < 3; i++ {
		wantEditing(t, s.ProcessKey(keyRight, false, false))
		snap = s.Snapshot()
		carets = append(carets, snap.Caret)
		cursors = append(cursors, snap.PreeditCursorBytes)
		if snap.PreeditCursorBytes < 0 || snap.PreeditCursorBytes > len(snap.Preedit) ||
			!utf8.ValidString(snap.Preedit[:snap.PreeditCursorBytes]) {
			t.Fatalf("invalid cursor split %d of %q", snap.PreeditCursorBytes, snap.Preedit)
		}
	}
	if !reflect.DeepEqual(carets, []int{0, 1, 2, 3}) || !reflect.DeepEqual(cursors, []int{0, 0, 0, 6}) {
		t.Fatalf("kya caret/cursor = %v / %v", carets, cursors)
	}
	// Mid-raw insertion and deletion keep the raw source authoritative.
	wantEditing(t, s.ProcessKey(keyHome, false, false))
	wantEditing(t, s.ProcessKey(keyRight, false, false))
	wantEditing(t, s.ProcessKey('a', false, false))
	snap = s.Snapshot()
	if snap.Raw != "kaya" || snap.Caret != 2 || snap.Preedit != "かや" {
		t.Fatalf("mid-insert snapshot = %+v", snap)
	}
	wantDone(t, s.ProcessKey(keyReturn, false, false), "かや")

	s = sessionFor(t, cityLexicon(), SessionOptions{})
	if err := s.SetInput("kya"); err != nil {
		t.Fatal(err)
	}
	wantEditing(t, s.ProcessKey(keyHome, false, false))
	wantEditing(t, s.ProcessKey(keyDelete, false, false))
	snap = s.Snapshot()
	if snap.Raw != "ya" || snap.Caret != 0 || snap.Preedit != "や" {
		t.Fatalf("Delete snapshot = %+v", snap)
	}
	// Backspace before the caret.
	s = sessionFor(t, cityLexicon(), SessionOptions{})
	if err := s.SetInput("ka"); err != nil {
		t.Fatal(err)
	}
	wantEditing(t, s.ProcessKey(keyHome, false, false))
	wantEditing(t, s.ProcessKey(keyRight, false, false))
	if snap := s.Snapshot(); snap.PreeditCursorBytes != 0 {
		t.Fatalf("ka cursor after one right = %d", snap.PreeditCursorBytes)
	}
	wantEditing(t, s.ProcessKey(keyBackspace, false, false))
	snap = s.Snapshot()
	if snap.Raw != "a" || snap.Caret != 0 || snap.Preedit != "あ" {
		t.Fatalf("backspace mid-raw = %+v", snap)
	}
}

func TestInputLimitAndAtomicSetInput(t *testing.T) {
	s := sessionFor(t, cityLexicon(), SessionOptions{})
	if err := s.SetInput("hon"); err != nil {
		t.Fatal(err)
	}
	before := s.Snapshot()
	for _, bad := range []string{"hon!", "ほん", "hon\x00", string([]byte{'h', 0xff}), strings.Repeat("k", MaxRawBytes+1)} {
		if err := s.SetInput(bad); err == nil {
			t.Fatalf("SetInput(%q) accepted", bad)
		}
		after := s.Snapshot()
		if after.Raw != before.Raw || after.Generation != before.Generation ||
			!reflect.DeepEqual(candidateSurfacesJ(after.Candidates), candidateSurfacesJ(before.Candidates)) {
			t.Fatalf("failed SetInput(%q) changed state", bad)
		}
	}
	// Empty input clears to idle.
	if err := s.SetInput(""); err != nil {
		t.Fatal(err)
	}
	if snap := s.Snapshot(); snap.Phase != PhaseIdle || snap.Raw != "" || snap.TotalCandidates != 0 {
		t.Fatalf("SetInput(empty) = %+v", snap)
	}
	// Interaction path consumes the 129th byte, preserves state and hints.
	full := strings.Repeat("k", MaxRawBytes)
	if err := s.SetInput(full); err != nil {
		t.Fatal(err)
	}
	before = s.Snapshot()
	r := s.ProcessKey('a', false, false)
	if !r.Handled || r.Done {
		t.Fatalf("129th key result = %+v", r)
	}
	after := s.Snapshot()
	if after.Raw != full || after.Caret != MaxRawBytes || after.Hint == "" || after.Phase != PhaseComposingRaw {
		t.Fatalf("129th byte state = %+v", after)
	}
	wantEditing(t, s.ProcessKey(keyBackspace, false, false))
	if snap := s.Snapshot(); len(snap.Raw) != MaxRawBytes-1 || snap.Hint != "" {
		t.Fatalf("after backspace from limit: rawlen=%d hint=%q", len(snap.Raw), snap.Hint)
	}
	wantEditing(t, s.ProcessKey('a', false, false))
	if snap := s.Snapshot(); len(snap.Raw) != MaxRawBytes {
		t.Fatalf("byte after backspace not accepted: rawlen=%d", len(snap.Raw))
	}
}

func TestWordAndAddressModes(t *testing.T) {
	// Idle uppercase starts Word and passes the key to the host.
	s := sessionFor(t, cityLexicon(), SessionOptions{})
	if r := s.ProcessKey('g', true, false); r.Handled || r.Done {
		t.Fatalf("uppercase G result = %+v", r)
	}
	snap := s.Snapshot()
	if snap.LatinMode != LatinWord || snap.Phase != PhaseIdle || snap.Raw != "" {
		t.Fatalf("Word start = %+v", snap)
	}
	for _, ch := range []byte("itHub1") {
		if r := s.ProcessKey(uint32(ch), false, false); r.Handled || r.Done {
			t.Fatalf("Word pass-through %q result = %+v", ch, r)
		}
		if s.Snapshot().LatinMode != LatinWord {
			t.Fatalf("Word mode ended on %q", ch)
		}
	}
	// A non-word character ends Word and is re-handled by the idle table.
	wantDone(t, s.ProcessKey('.', false, false), "。")
	if snap := s.Snapshot(); snap.LatinMode != LatinOff {
		t.Fatalf("Word did not end: %+v", snap)
	}
	// Navigation ends Word and passes through.
	s = sessionFor(t, cityLexicon(), SessionOptions{})
	_ = s.ProcessKey('G', false, false)
	if r := s.ProcessKey(keyLeft, false, false); r.Handled || r.Done {
		t.Fatalf("navigation in Word = %+v", r)
	}
	if snap := s.Snapshot(); snap.LatinMode != LatinOff {
		t.Fatalf("navigation did not end Word: %+v", snap)
	}

	// www. / https: / email prefixes commit the raw ASCII and enter Address.
	for _, tc := range []struct {
		prefix  string
		trigger uint32
		commit  string
	}{
		{"www", '.', "www."},
		{"http", ':', "http:"},
		{"https", ':', "https:"},
		{"abc", '@', "abc@"},
		{"ABC", '@', "ABC@"},
	} {
		s := sessionFor(t, cityLexicon(), SessionOptions{})
		if err := s.SetInput(tc.prefix); err != nil {
			t.Fatal(err)
		}
		wantDone(t, s.ProcessKey(tc.trigger, false, false), tc.commit)
		snap := s.Snapshot()
		if snap.LatinMode != LatinAddress || snap.Phase != PhaseIdle || snap.Raw != "" {
			t.Fatalf("%s address trigger = %+v", tc.commit, snap)
		}
	}
	// Address passes printable non-space ASCII through.
	s = sessionFor(t, cityLexicon(), SessionOptions{})
	if err := s.SetInput("www"); err != nil {
		t.Fatal(err)
	}
	wantDone(t, s.ProcessKey('.', false, false), "www.")
	for _, ch := range []byte("example.jp") {
		if r := s.ProcessKey(uint32(ch), false, false); r.Handled || r.Done {
			t.Fatalf("Address pass-through %q result = %+v", ch, r)
		}
		if snap := s.Snapshot(); snap.LatinMode != LatinAddress || snap.Raw != "" {
			t.Fatalf("Address state after %q = %+v", ch, snap)
		}
	}
	// Space ends Address; the idle Space output is committed once.
	wantDone(t, s.ProcessKey(' ', false, false), " ")
	if snap := s.Snapshot(); snap.LatinMode != LatinOff {
		t.Fatalf("space did not end Address: %+v", snap)
	}
	// A mismatch before the trigger does not enter Address.
	s = sessionFor(t, cityLexicon(), SessionOptions{})
	if err := s.SetInput("htp"); err != nil {
		t.Fatal(err)
	}
	wantDone(t, s.ProcessKey(':', false, false), "htp:")
	if snap := s.Snapshot(); snap.LatinMode != LatinOff {
		t.Fatalf("non-trigger colon entered Address: %+v", snap)
	}
	// Temporary English has priority over full-width mode and stays half-width.
	s = sessionFor(t, cityLexicon(), SessionOptions{FullWidth: true})
	if err := s.SetInput("www"); err != nil {
		t.Fatal(err)
	}
	wantDone(t, s.ProcessKey('.', false, false), "www.")
	if snap := s.Snapshot(); snap.LatinMode != LatinAddress || !snap.FullWidth {
		t.Fatalf("full-width address trigger = %+v", snap)
	}
	// Converted uppercase commits the selection and starts Word with that
	// letter included in the same committed text.
	s = sessionFor(t, cityLexicon(), SessionOptions{})
	if err := s.SetInput("hon"); err != nil {
		t.Fatal(err)
	}
	wantEditing(t, s.ProcessKey(' ', false, false))
	wantDone(t, s.ProcessKey('A', false, false), "本A")
	if snap := s.Snapshot(); snap.LatinMode != LatinWord || snap.Phase != PhaseIdle {
		t.Fatalf("converted uppercase state = %+v", snap)
	}
	if r := s.ProcessKey('b', false, false); r.Handled || r.Done {
		t.Fatalf("letter after converted uppercase = %+v", r)
	}
}

func TestCandidateBudget(t *testing.T) {
	lex := ja.MemoryLexicon{"ほん": {{Surface: "本", Cost: 3}}}
	for _, tc := range []struct {
		max  int
		want []string
	}{
		{1, []string{"本"}},
		{2, []string{"本", "ほん"}},
		{3, []string{"本", "ホン", "ほん"}},
		{20, []string{"本", "ホン", "ほん"}},
		{32, []string{"本", "ホン", "ほん"}},
	} {
		s := sessionFor(t, lex, SessionOptions{MaxCandidates: tc.max})
		if err := s.SetInput("hon"); err != nil {
			t.Fatal(err)
		}
		snap := s.Snapshot()
		if got := candidateSurfacesJ(snap.Candidates); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("K=%d candidates = %v, want %v", tc.max, got, tc.want)
		}
		if len(snap.Candidates) > tc.max {
			t.Fatalf("K=%d returned %d candidates", tc.max, len(snap.Candidates))
		}
		hon, ok := findCandidateJ(snap.Candidates, "本")
		if !ok || !hon.HasCost || hon.Unlisted || len(hon.Segments) != 1 || hon.Cost != 3 || hon.Reading != "ほん" {
			t.Fatalf("K=%d 本 details = %+v", tc.max, hon)
		}
		if tc.max >= 2 {
			hira, _ := findCandidateJ(snap.Candidates, "ほん")
			if hira.HasCost || !hira.Unlisted || len(hira.Segments) != 0 || hira.Reading != "ほん" {
				t.Fatalf("K=%d inserted hira = %+v", tc.max, hira)
			}
		}
		if tc.max >= 3 {
			kata, _ := findCandidateJ(snap.Candidates, "ホン")
			if !kata.HasCost || !kata.Unlisted || len(kata.Segments) != 1 || !kata.Segments[0].Unlisted {
				t.Fatalf("K=%d decoded katakana = %+v", tc.max, kata)
			}
		}
	}
	// With many decoded candidates the list fills K exactly while preserving
	// required kana and decoded order (pure inserts are appended at the end).
	lex = ja.MemoryLexicon{"あ": nil}
	for i := 0; i < 40; i++ {
		lex["あ"] = append(lex["あ"], ja.Entry{Surface: fmt.Sprintf("亜%02d", i), Cost: int64(i), Lid: 0, Rid: 0})
	}
	for _, tc := range []struct {
		max       int
		wantCount int
		wantTail  []string
	}{
		{3, 3, []string{"あ", "ア"}},
		{20, 20, []string{"あ", "ア"}},
		{32, 32, []string{"あ", "ア"}},
	} {
		s := sessionFor(t, lex, SessionOptions{MaxCandidates: tc.max, PageSize: 9})
		wantEditing(t, s.ProcessKey('a', false, false))
		snap := s.Snapshot()
		if len(snap.Candidates) != tc.wantCount || snap.TotalCandidates != tc.wantCount {
			t.Fatalf("K=%d count = %d/%d, want %d", tc.max, len(snap.Candidates), snap.TotalCandidates, tc.wantCount)
		}
		got := candidateSurfacesJ(snap.Candidates)
		if len(got) < len(tc.wantTail) || !reflect.DeepEqual(got[len(got)-len(tc.wantTail):], tc.wantTail) {
			t.Fatalf("K=%d candidates = %v, tail want %v", tc.max, got, tc.wantTail)
		}
		for _, required := range []string{"あ", "ア"} {
			if _, ok := findCandidateJ(snap.Candidates, required); !ok {
				t.Fatalf("K=%d missing %q", tc.max, required)
			}
		}
		for _, surface := range tc.wantTail {
			c, _ := findCandidateJ(snap.Candidates, surface)
			if c.HasCost || len(c.Segments) != 0 || !c.Unlisted {
				t.Fatalf("K=%d pure insert %q = %+v", tc.max, surface, c)
			}
		}
		wantPages := (tc.wantCount + 8) / 9
		if snap.TotalPages != wantPages {
			t.Fatalf("K=%d total pages = %d, want %d", tc.max, snap.TotalPages, wantPages)
		}
		wantFirstPage := 9
		if tc.wantCount < wantFirstPage {
			wantFirstPage = tc.wantCount
		}
		if page := snap.PageCandidates(); len(page) != wantFirstPage {
			t.Fatalf("K=%d first page len = %d, want %d", tc.max, len(page), wantFirstPage)
		}
	}
	// K=2 prioritizes a missing hiragana over missing katakana.
	s := sessionFor(t, lex, SessionOptions{MaxCandidates: 2})
	wantEditing(t, s.ProcessKey('a', false, false))
	if got := candidateSurfacesJ(s.Snapshot().Candidates); !reflect.DeepEqual(got, []string{"亜00", "あ"}) {
		t.Fatalf("K=2 candidates = %v", got)
	}
	// Required surfaces already present in decoded output keep their real
	// details and are not duplicated.
	lex2 := ja.MemoryLexicon{"ほん": {{Surface: "ほん", Cost: 1}, {Surface: "本", Cost: 2}}}
	s = sessionFor(t, lex2, SessionOptions{MaxCandidates: 2})
	if err := s.SetInput("hon"); err != nil {
		t.Fatal(err)
	}
	snap := s.Snapshot()
	hira, ok := findCandidateJ(snap.Candidates, "ほん")
	if !ok || !hira.HasCost || len(hira.Segments) == 0 {
		t.Fatalf("existing hira details lost: %+v", hira)
	}
	for _, c := range snap.Candidates {
		if c.Surface == "ほん" && (!c.HasCost || len(c.Segments) == 0) {
			t.Fatalf("duplicate synthesized hiragana: %v", candidateSurfacesJ(snap.Candidates))
		}
	}
	if got := candidateSurfacesJ(snap.Candidates); len(got) != 2 || got[0] != "ほん" || got[1] != "ホン" {
		t.Fatalf("K=2 existing hira candidates = %v", got)
	}
}

func TestFallbackOnlyCandidateBudget(t *testing.T) {
	for _, tc := range []struct {
		max  int
		want []string
	}{
		{0, []string{}},
		{1, []string{"きゃ"}},
		{2, []string{"きゃ", "キャ"}},
		{3, []string{"きゃ", "キャ"}},
	} {
		got := buildCandidates(nil, "きゃ", "キャ", tc.max)
		if surfaces := candidateSurfacesJ(got); !reflect.DeepEqual(surfaces, tc.want) {
			t.Fatalf("max=%d fallback budget = %v, want %v", tc.max, surfaces, tc.want)
		}
		for _, c := range got {
			if c.HasCost || len(c.Segments) != 0 || !c.Unlisted || c.Reading != "きゃ" {
				t.Fatalf("fallback candidate = %+v", c)
			}
		}
	}
}

func TestPagingAndSelection(t *testing.T) {
	lex := ja.MemoryLexicon{"あ": nil}
	for i := 0; i < 40; i++ {
		lex["あ"] = append(lex["あ"], ja.Entry{Surface: fmt.Sprintf("亜%02d", i), Cost: int64(i), Lid: 0, Rid: 0})
	}
	s := sessionFor(t, lex, SessionOptions{MaxCandidates: 20, PageSize: 3})
	wantEditing(t, s.ProcessKey('a', false, false))
	snap := s.Snapshot()
	if snap.Phase != PhaseComposingRaw || snap.Selected != 0 || snap.TotalPages != 7 || snap.Page != 0 {
		t.Fatalf("preview = %+v", snap)
	}
	// PageDown in preview freezes and moves to page 1.
	wantEditing(t, s.ProcessKey(keyPageDown, false, false))
	snap = s.Snapshot()
	if snap.Phase != PhaseConverted || snap.Selected != 3 || snap.Page != 1 || snap.Highlighted != 0 {
		t.Fatalf("after PageDown = %+v", snap)
	}
	// Global next crosses page boundaries; Up from first wraps to last.
	wantEditing(t, s.ProcessKey(keyDown, false, false))
	if snap = s.Snapshot(); snap.Selected != 4 || snap.Highlighted != 1 {
		t.Fatalf("Down = %+v", snap)
	}
	wantEditing(t, s.ProcessKey(keyUp, false, false))
	wantEditing(t, s.ProcessKey(keyUp, false, false))
	if snap = s.Snapshot(); snap.Selected != 2 {
		t.Fatalf("Up wrap = %+v", snap.Selected)
	}
	// Move to page 5, in-page index 2, then page to a short final page: the
	// in-page index is clamped to the last valid entry.
	for i := 0; i < 5; i++ { // page0 -> page5
		wantEditing(t, s.ProcessKey(keyPageDown, false, false))
	}
	snap = s.Snapshot()
	if snap.Selected != 17 {
		t.Fatalf("page5 in-page2 selected = %d", snap.Selected)
	}
	wantEditing(t, s.ProcessKey(keyPageDown, false, false))
	snap = s.Snapshot()
	if snap.Page != 6 || snap.Selected != 19 || snap.Highlighted != 1 {
		t.Fatalf("clamped last page = %+v", snap)
	}
	// PageDown at the last page is handled but does not wrap or change state.
	gen := snap.Generation
	r := s.ProcessKey(keyPageDown, false, false)
	if !r.Handled || r.Done {
		t.Fatalf("last PageDown result = %+v", r)
	}
	if after := s.Snapshot(); after.Selected != 19 || after.Generation != gen {
		t.Fatalf("last PageDown changed state: %+v", after)
	}
	// PageUp adjacent keeps in-page index (19%3=1 -> 15+1=16).
	wantEditing(t, s.ProcessKey(keyPageUp, false, false))
	if snap = s.Snapshot(); snap.Selected != 16 || snap.Page != 5 || snap.Highlighted != 1 {
		t.Fatalf("PageUp from last = %+v", snap)
	}
	// Low-level page calls behave the same and don't run past the edges.
	if !s.PagePrev() {
		t.Fatal("PagePrev returned false with candidates")
	}
	if snap = s.Snapshot(); snap.Page != 4 || snap.Selected != 13 {
		t.Fatalf("PagePrev = %+v", snap)
	}
	// Page size change preserves global selection and candidate order.
	beforeCandidates := candidateSurfacesJ(s.Snapshot().Candidates)
	if err := s.SetPageSize(2); err != nil {
		t.Fatal(err)
	}
	snap = s.Snapshot()
	if snap.PageSize != 2 || snap.Selected != 13 || snap.Page != 6 || snap.Highlighted != 1 ||
		!reflect.DeepEqual(candidateSurfacesJ(snap.Candidates), beforeCandidates) {
		t.Fatalf("after SetPageSize(2) = %+v", snap)
	}
	if err := s.SetPageSize(0); err == nil {
		t.Fatal("page size 0 accepted")
	}
	if err := s.SetPageSize(10); err == nil {
		t.Fatal("page size 10 accepted")
	}
	if snap = s.Snapshot(); snap.PageSize != 2 {
		t.Fatalf("invalid page size changed state: %+v", snap)
	}
	// Page-size and presentation changes never rerank a frozen list.
	beforeCandidates = candidateSurfacesJ(s.Snapshot().Candidates)
	snap = s.Snapshot()
	selectedBefore := snap.Selected
	s.SetFullWidth(true)
	s.SetASCIIPunct(true)
	s.SetShowReading(true)
	snap = s.Snapshot()
	if snap.Selected != selectedBefore || !reflect.DeepEqual(candidateSurfacesJ(snap.Candidates), beforeCandidates) ||
		!snap.ShowReading || !snap.FullWidth || !snap.ASCIIPunct {
		t.Fatalf("frozen settings change messed state: %+v", snap)
	}
	// Invalid selection leaves state unchanged.
	gen = s.Snapshot().Generation
	if r := s.Select(-1); r.Handled || r.Done {
		t.Fatalf("Select(-1) = %+v", r)
	}
	if r := s.Select(20); r.Handled || r.Done {
		t.Fatalf("Select(20) = %+v", r)
	}
	if r := s.SelectOnPage(2); r.Handled || r.Done {
		t.Fatalf("SelectOnPage(2) on 2-item page = %+v", r)
	}
	if snap := s.Snapshot(); snap.Generation != gen {
		t.Fatal("invalid selection changed generation")
	}
	// Valid page click commits exactly the indexed candidate.
	snap = s.Snapshot()
	pageStart := snap.Page * snap.PageSize
	want := snap.Candidates[pageStart].Surface
	r = s.SelectOnPage(0)
	wantDone(t, r, want)
	if snap := s.Snapshot(); snap.Phase != PhaseIdle {
		t.Fatalf("after page click: %+v", snap)
	}
	// Low-level page APIs on raw preview freeze before paging.
	s = sessionFor(t, lex, SessionOptions{MaxCandidates: 20, PageSize: 3})
	wantEditing(t, s.ProcessKey('a', false, false))
	if !s.PageNext() {
		t.Fatal("PageNext on preview returned false")
	}
	snap = s.Snapshot()
	if snap.Phase != PhaseConverted || snap.Selected != 3 || snap.Page != 1 {
		t.Fatalf("PageNext on preview = %+v", snap)
	}
}

func TestLowLevelAPIAndLifecycle(t *testing.T) {
	// Constructor validation and normalization.
	if _, err := NewRuntime(nil); err == nil {
		t.Fatal("NewRuntime(nil) accepted")
	}
	if _, err := NewSession(nil, SessionOptions{}); err == nil {
		t.Fatal("NewSession(nil) accepted")
	}
	lex := cityLexicon()
	rt := runtimeFor(t, lex)
	if _, err := NewSession(rt, SessionOptions{PageSize: -1}); err == nil {
		t.Fatal("negative page size accepted")
	}
	if _, err := NewSession(rt, SessionOptions{PageSize: 10}); err == nil {
		t.Fatal("page size 10 accepted")
	}
	rtWithPack, err := NewRuntimeWithPackID(rt.conv, "sora-ja-open")
	if err != nil {
		t.Fatal(err)
	}
	if rtWithPack.PackID() != "sora-ja-open" || rt.PackID() != "" {
		t.Fatalf("pack ids = %q / %q", rtWithPack.PackID(), rt.PackID())
	}
	if pk := rt.PackID(); pk != "" {
		t.Fatalf("runtime pack id = %q", pk)
	}
	// MaxCandidates normalization.
	many := ja.MemoryLexicon{"あ": nil}
	for i := 0; i < 40; i++ {
		many["あ"] = append(many["あ"], ja.Entry{Surface: fmt.Sprintf("字%02d", i), Cost: int64(i)})
	}
	for _, tc := range []struct {
		opt  int
		want int
	}{
		{0, 20}, {-5, 20}, {1, 1}, {100, 32},
	} {
		s := sessionFor(t, many, SessionOptions{MaxCandidates: tc.opt})
		wantEditing(t, s.ProcessKey('a', false, false))
		if got := len(s.Snapshot().Candidates); got != tc.want {
			t.Fatalf("MaxCandidates %d normalized to %d candidates, want %d", tc.opt, got, tc.want)
		}
		if got := s.Snapshot().PageSize; got != DefaultPageSize {
			t.Fatalf("default page size = %d", got)
		}
	}

	// PushKey accepts raw bytes only, edits at caret, and refuses Converted.
	s := sessionFor(t, lex, SessionOptions{})
	if s.PushKey('1') {
		t.Fatal("PushKey('1') accepted")
	}
	if !s.PushKey('h') || !s.PushKey('o') || !s.PushKey('n') {
		t.Fatal("PushKey letters rejected")
	}
	if snap := s.Snapshot(); snap.Raw != "hon" || snap.Phase != PhaseComposingRaw {
		t.Fatalf("after PushKey = %+v", snap)
	}
	if !s.PushKey('a') {
		t.Fatal("PushKey mid-edit rejected")
	}
	if snap := s.Snapshot(); snap.Raw != "hona" || snap.Caret != 4 {
		t.Fatalf("after PushKey append = %+v", snap)
	}
	s.Reset()
	if snap := s.Snapshot(); snap.Phase != PhaseIdle || snap.Raw != "" {
		t.Fatalf("Reset = %+v", snap)
	}
	if !s.PushKey('h') || !s.PushKey('o') || !s.PushKey('n') {
		t.Fatal("PushKey after reset")
	}
	wantEditing(t, s.ProcessKey(' ', false, false))
	if s.PushKey('x') {
		t.Fatal("PushKey accepted in Converted")
	}
	if snap := s.Snapshot(); snap.Phase != PhaseConverted || snap.Raw != "hon" {
		t.Fatalf("PushKey in Converted changed state: %+v", snap)
	}
	// CommitRaw returns raw and clears from Converted.
	if raw := s.CommitRaw(); raw != "hon" {
		t.Fatalf("CommitRaw = %q", raw)
	}
	if snap := s.Snapshot(); snap.Phase != PhaseIdle || snap.Raw != "" || snap.TotalCandidates != 0 {
		t.Fatalf("after CommitRaw = %+v", snap)
	}
	// Reset after Converted cancels without text.
	s.Reset()
	if s.Backspace() {
		t.Fatal("Backspace in Idle returned true")
	}
	if err := s.SetInput("hon"); err != nil {
		t.Fatal(err)
	}
	wantEditing(t, s.ProcessKey(' ', false, false))
	s.Reset()
	if snap := s.Snapshot(); snap.Phase != PhaseIdle || snap.Raw != "" {
		t.Fatalf("Reset after Converted = %+v", snap)
	}
	// Backspace in Converted only undoes; the next one deletes raw.
	if err := s.SetInput("hon"); err != nil {
		t.Fatal(err)
	}
	wantEditing(t, s.ProcessKey(' ', false, false))
	if !s.Backspace() {
		t.Fatal("Backspace in Converted returned false")
	}
	snap := s.Snapshot()
	if snap.Phase != PhaseComposingRaw || snap.Raw != "hon" || snap.Preedit != "ほn" {
		t.Fatalf("Backspace undo = %+v", snap)
	}
	if !s.Backspace() {
		t.Fatal("Backspace in raw editing returned false")
	}
	if snap := s.Snapshot(); snap.Raw != "ho" || snap.Caret != 2 {
		t.Fatalf("Backspace delete = %+v", snap)
	}
	// PushKey/Backspace are not observable in temporary English mode.
	s.Reset()
	if r := s.ProcessKey('A', false, false); r.Handled {
		t.Fatalf("idle uppercase handled: %+v", r)
	}
	if s.PushKey('b') || s.Backspace() {
		t.Fatal("low-level edit accepted in Word mode")
	}
	s.Reset()
	if s.Snapshot().LatinMode != LatinOff {
		t.Fatal("Reset did not end Word mode")
	}
}

func TestGenerationAndConcurrentSnapshots(t *testing.T) {
	s := sessionFor(t, cityLexicon(), SessionOptions{})
	gen0 := s.Snapshot().Generation
	wantEditing(t, s.ProcessKey('n', false, false))
	gen1 := s.Snapshot().Generation
	if gen1 <= gen0 {
		t.Fatalf("generation did not advance on raw edit: %d -> %d", gen0, gen1)
	}
	if err := s.SetInput("hon"); err != nil {
		t.Fatal(err)
	}
	gen2 := s.Snapshot().Generation
	wantEditing(t, s.ProcessKey(' ', false, false))
	gen3 := s.Snapshot().Generation
	wantEditing(t, s.ProcessKey(' ', false, false))
	gen4 := s.Snapshot().Generation
	if gen2 <= gen1 || gen3 <= gen2 || gen4 <= gen3 {
		t.Fatalf("generations not monotone: %d %d %d %d", gen1, gen2, gen3, gen4)
	}
	// Snapshot copies must not leak internal slices.
	snap := s.Snapshot()
	if len(snap.Candidates) > 0 {
		snap.Candidates[0].Surface = "MUTATED"
		snap.Candidates[0].Segments = append(snap.Candidates[0].Segments, ja.Segment{Surface: "x"})
	}
	if s.Snapshot().Candidates[0].Surface == "MUTATED" {
		t.Fatal("Snapshot exposed internal candidates")
	}

	s = sessionFor(t, cityLexicon(), SessionOptions{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			_ = s.Snapshot()
		}
	}()
	for i := 0; i < 200; i++ {
		key := uint32('n')
		if i%3 == 0 {
			key = ' '
		}
		_ = s.ProcessKey(key, false, false)
		_ = s.Snapshot()
	}
	<-done
}

func TestNilSessionSafe(t *testing.T) {
	var s *Session
	if s.Phase() != PhaseIdle {
		t.Fatalf("nil Phase = %v", s.Phase())
	}
	if snap := s.Snapshot(); snap.Selected != -1 {
		t.Fatalf("nil Snapshot = %+v", snap)
	}
	if err := s.SetPageSize(5); err == nil {
		t.Fatal("nil SetPageSize succeeded")
	}
	if err := s.SetInput("a"); err == nil {
		t.Fatal("nil SetInput succeeded")
	}
	if err := s.ApplyPreferences(5, false, false, false); err == nil {
		t.Fatal("nil ApplyPreferences succeeded")
	}
	s.SetShowReading(true)
	s.SetASCIIPunct(true)
	s.SetFullWidth(true)
	s.SetModes(true, true)
	s.SetPrivate(true)
	s.Reset()
	if s.PushKey('a') || s.Backspace() || s.PageNext() || s.PagePrev() {
		t.Fatal("nil mutators returned true")
	}
	if s.CommitRaw() != "" {
		t.Fatal("nil CommitRaw non-empty")
	}
	if r := s.ProcessKey('a', false, false); r != (KeyResult{}) {
		t.Fatalf("nil ProcessKey = %+v", r)
	}
	if r := s.Select(0); r != (KeyResult{}) {
		t.Fatalf("nil Select = %+v", r)
	}
	if r := s.SelectOnPage(0); r != (KeyResult{}) {
		t.Fatalf("nil SelectOnPage = %+v", r)
	}
}

func TestSetModesAtomicSingleGeneration(t *testing.T) {
	s := sessionFor(t, cityLexicon(), SessionOptions{})
	gen0 := s.Snapshot().Generation
	s.SetModes(true, true)
	snap := s.Snapshot()
	if !snap.FullWidth || !snap.ASCIIPunct {
		t.Fatalf("SetModes did not update modes: %+v", snap)
	}
	if snap.Generation != gen0+1 {
		t.Fatalf("SetModes generation = %d, want %d", snap.Generation, gen0+1)
	}
	// Repeating the same modes must not bump generation.
	s.SetModes(true, true)
	if got := s.Snapshot().Generation; got != snap.Generation {
		t.Fatalf("no-op SetModes bumped generation from %d to %d", snap.Generation, got)
	}
}

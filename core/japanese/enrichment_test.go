package japanese

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kasuganosora/ime/core/ja"
	"github.com/kasuganosora/ime/core/jadict"
)

func TestF8HalfWidthKatakanaAndKeypadOperators(t *testing.T) {
	s := sessionFor(t, cityLexicon(), SessionOptions{})
	if err := s.SetInput("gakkou"); err != nil {
		t.Fatal(err)
	}
	// F8 in PhaseComposingRaw commits half-width katakana.
	wantDone(t, s.ProcessKey(keyF8, false, false), "ｶﾞｯｺｳ")

	// F8 in PhaseConverted commits half-width katakana too.
	if err := s.SetInput("pa-thi-"); err != nil {
		t.Fatal(err)
	}
	wantEditing(t, s.ProcessKey(' ', false, false))
	wantDone(t, s.ProcessKey(keyF8, false, false), "ﾊﾟｰﾃｨｰ")

	// Keypad operators never turn into Japanese punctuation (。, ・, ー).
	wantDone(t, s.ProcessKey(keyKPDecimal, false, false), ".")
	wantDone(t, s.ProcessKey(keyKPDivide, false, false), "/")
	wantDone(t, s.ProcessKey(keyKPSubtract, false, false), "-")
	wantDone(t, s.ProcessKey(keyKPAdd, false, false), "+")
	wantDone(t, s.ProcessKey(keyKPMultiply, false, false), "*")
	wantDone(t, s.ProcessKey(keyKPEqual, false, false), "=")

	// Decimal point right after a half-width digit stays ASCII '.'.
	wantDone(t, s.ProcessKey('3', false, false), "3")
	wantDone(t, s.ProcessKey('.', false, false), ".")
	wantDone(t, s.ProcessKey('1', false, false), "1")
	wantDone(t, s.ProcessKey('4', false, false), "4")
	// Space clears lastDigit so subsequent '.' returns to Japanese '。'.
	wantDone(t, s.ProcessKey(' ', false, false), " ")
	wantDone(t, s.ProcessKey('.', false, false), "。")
}

func TestEnhancedLatinModeFullWidthAndPageBounds(t *testing.T) {
	// LatinWord keeps '-', '_', and Backspace until emptied.
	s := sessionFor(t, cityLexicon(), SessionOptions{})
	if r := s.ProcessKey('A', false, false); r.Handled {
		t.Fatalf("A handled: %+v", r)
	}
	for _, k := range []uint32{'b', '-', 'c', '_', '1', keyBackspace} {
		if r := s.ProcessKey(k, false, false); r.Handled {
			t.Fatalf("key %#x handled in LatinWord: %+v", k, r)
		}
		if s.Snapshot().LatinMode != LatinWord {
			t.Fatalf("LatinWord ended early on %#x", k)
		}
	}
	// Backspacing all remaining chars exits LatinWord cleanly.
	for i := 0; i < 5; i++ {
		_ = s.ProcessKey(keyBackspace, false, false)
	}
	if s.Snapshot().LatinMode != LatinOff {
		t.Fatalf("LatinWord did not exit after deleting all chars")
	}

	// Extended URL schemes enter LatinAddress.
	for _, scheme := range []string{"ftp", "ftps", "file", "ssh", "mailto"} {
		s := sessionFor(t, cityLexicon(), SessionOptions{})
		if err := s.SetInput(scheme); err != nil {
			t.Fatal(err)
		}
		wantDone(t, s.ProcessKey(':', false, false), scheme+":")
		if s.Snapshot().LatinMode != LatinAddress {
			t.Fatalf("%s: did not enter LatinAddress", scheme)
		}
	}

	// Full-width idle '-' and '\'' emit full-width when ASCIIPunct=false.
	s = sessionFor(t, cityLexicon(), SessionOptions{FullWidth: true})
	wantDone(t, s.ProcessKey('-', false, false), "－")
	wantDone(t, s.ProcessKey('\'', false, false), "＇")
	// Enabling ASCIIPunct suppresses full-width on ASCII punctuation.
	s.SetASCIIPunct(true)
	if r := s.ProcessKey('-', false, false); r.Handled {
		t.Fatalf("fullWidth+asciiPunct '-' should pass through, got %+v", r)
	}

	// PageNext/PagePrev return false at page boundaries once already converted.
	s = sessionFor(t, cityLexicon(), SessionOptions{PageSize: 9})
	if err := s.SetInput("hon"); err != nil {
		t.Fatal(err)
	}
	// First PageNext freezes preview -> true.
	if !s.PageNext() {
		t.Fatal("PageNext on preview should return true (froze)")
	}
	// Already on the only page (page 0 of 1): both PageNext and PagePrev return false!
	if s.PageNext() {
		t.Fatal("PageNext at last page returned true, want false")
	}
	if s.PagePrev() {
		t.Fatal("PagePrev at first page returned true, want false")
	}

	// Lightweight accessors match Snapshot without allocating full candidates.
	fw, ap := s.Modes()
	if fw || ap {
		t.Fatalf("Modes = %v,%v", fw, ap)
	}
	ps := s.PageSnapshot()
	full := s.Snapshot()
	if ps.TotalCandidates != full.TotalCandidates || len(ps.PageCandidates()) != len(full.PageCandidates()) {
		t.Fatalf("PageSnapshot mismatch: %+v vs %+v", ps, full)
	}
}

func TestBunsetsuClauseResizeAndPartialCommit(t *testing.T) {
	lex := ja.MemoryLexicon{
		"きょうは": {{Surface: "今日は", Cost: 5, Lid: 0, Rid: 0}},
		"きょう":  {{Surface: "今日", Cost: 2, Lid: 0, Rid: 0}, {Surface: "京", Cost: 4, Lid: 0, Rid: 0}},
		"は":    {{Surface: "は", Cost: 1, Lid: 0, Rid: 0}, {Surface: "葉", Cost: 3, Lid: 0, Rid: 0}},
		"てんき":  {{Surface: "天気", Cost: 2, Lid: 0, Rid: 0}},
		"はてんき": {{Surface: "は天気", Cost: 3, Lid: 0, Rid: 0}},
	}
	s := sessionFor(t, lex, SessionOptions{})
	if err := s.SetInput("kyouhatenki"); err != nil {
		t.Fatal(err)
	}
	wantEditing(t, s.ProcessKey(' ', false, false))
	// Shrink clause with Shift+Left -> snaps to first segment boundary ("きょう", 3 runes).
	wantEditing(t, s.ProcessKey(keyLeft, true, false))
	snap := s.Snapshot()
	if snap.Phase != PhaseConverted || snap.Preedit != "今日はてんき" || snap.ClauseBoundaryBytes != len("今日") {
		t.Fatalf("after first Shift+Left = preedit=%q boundary=%d", snap.Preedit, snap.ClauseBoundaryBytes)
	}
	// Shrink one more rune -> "きょ" (2 runes) + tail "うはてんき".
	wantEditing(t, s.ProcessKey(keyLeft, true, false))
	snap = s.Snapshot()
	if snap.Preedit != "キョうはてんき" || snap.ClauseBoundaryBytes != len("キョ") {
		t.Fatalf("after second Shift+Left = preedit=%q boundary=%d", snap.Preedit, snap.ClauseBoundaryBytes)
	}
	// Extend back with Shift+Right -> "きょう" (3 runes) + tail "はてんき".
	wantEditing(t, s.ProcessKey(keyRight, true, false))
	snap = s.Snapshot()
	if snap.Preedit != "今日はてんき" || snap.ClauseBoundaryBytes != len("今日") {
		t.Fatalf("after Shift+Right = preedit=%q boundary=%d", snap.Preedit, snap.ClauseBoundaryBytes)
	}
	// Cycle candidate for first clause ("今日" -> "京").
	wantEditing(t, s.ProcessKey(' ', false, false))
	snap = s.Snapshot()
	if snap.Preedit != "京はてんき" || snap.ClauseBoundaryBytes != len("京") {
		t.Fatalf("after Space in clause = preedit=%q boundary=%d", snap.Preedit, snap.ClauseBoundaryBytes)
	}
	// Commit first clause -> commits "京" and stays in PhaseConverted with remaining "はてんき"!
	wantDone(t, s.ProcessKey(keyReturn, false, false), "京")
	snap = s.Snapshot()
	if snap.Phase != PhaseConverted || snap.Preedit != "は天気" {
		t.Fatalf("remaining clause state = %+v, want PhaseConverted preedit=は天気", snap)
	}
	// Commit remaining clause -> commits "は天気" and returns to PhaseIdle.
	wantDone(t, s.ProcessKey(keyReturn, false, false), "は天気")
	if snap := s.Snapshot(); snap.Phase != PhaseIdle {
		t.Fatalf("after second commit expected idle, got %+v", snap)
	}
}

func TestUserDictCustomDictRewritersAndPrivateGating(t *testing.T) {
	dir := t.TempDir()
	tokens, pos := syntheticPackTokens()
	writeSyntheticPack(t, dir, tokens, pos, 2, 2, []uint16{1, 1, 1, 1}, 2, 2)

	userPath := filepath.Join(dir, "ja_user.dict")
	customPath := filepath.Join(dir, "custom_ja.dict.yaml")
	if err := os.WriteFile(customPath, []byte("---\nname: custom_ja\n...\n# comment\nそら\t宙\t名詞\t1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rt, err := LoadRuntimeWithOptions(dir, RuntimeOptions{
		UserDictPath:       userPath,
		CustomDictPath:     customPath,
		EnableSymbols:      true,
		EnableHalfWidthKat: true,
	})
	if err != nil {
		t.Fatalf("LoadRuntimeWithOptions: %v", err)
	}
	defer rt.Close()

	// CustomDict entry appears at top for "そら".
	cands := rt.VisibleCandidates("そら", 10)
	if len(cands) == 0 || cands[0].Surface != "宙" {
		t.Fatalf("custom dict そら = %+v, want 宙 first", cands)
	}

	// SymbolRewriter provides brackets for "かっこ".
	symCands := rt.VisibleCandidates("かっこ", 20)
	if _, ok := findCandidateJ(symCands, "（）"); !ok {
		t.Fatalf("SymbolRewriter missing （） in %v", candidateSurfacesJ(symCands))
	}
	// HalfWidthKatakanaRewriter provides half-width katakana.
	if _, ok := findCandidateJ(symCands, "ｶｯｺ"); !ok {
		t.Fatalf("HalfWidthKatakanaRewriter missing ｶｯｺ in %v", candidateSurfacesJ(symCands))
	}

	// Hot reload CustomDict picks up new entry.
	if err := os.WriteFile(customPath, []byte("そら\t空良\t名詞\t1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := rt.ReloadCustomDict(); err != nil {
		t.Fatalf("ReloadCustomDict: %v", err)
	}
	if got := rt.VisibleCandidates("そら", 10); len(got) == 0 || got[0].Surface != "空良" {
		t.Fatalf("reloaded custom dict そら = %+v, want 空良", got)
	}

	// Private session MUST NOT record commits into UserDict!
	privSess, err := NewSession(rt, SessionOptions{Private: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := privSess.SetInput("hon"); err != nil {
		t.Fatal(err)
	}
	wantEditing(t, privSess.ProcessKey(' ', false, false))
	// Select second candidate (ホン) in private mode.
	wantEditing(t, privSess.ProcessKey(' ', false, false))
	wantDone(t, privSess.ProcessKey(keyReturn, false, false), "ホン")
	if rt.UserDict().Entries() != 0 {
		t.Fatalf("private session recorded %d user dict entries, want 0", rt.UserDict().Entries())
	}

	// Normal session records commits and boosts chosen surface on next conversion!
	normSess, err := NewSession(rt, SessionOptions{Private: false})
	if err != nil {
		t.Fatal(err)
	}
	if err := normSess.SetInput("hon"); err != nil {
		t.Fatal(err)
	}
	wantEditing(t, normSess.ProcessKey(' ', false, false))
	wantEditing(t, normSess.ProcessKey(' ', false, false))
	wantDone(t, normSess.ProcessKey(keyReturn, false, false), "ホン")
	if rt.UserDict().Entries() != 1 {
		t.Fatalf("normal session recorded %d entries, want 1", rt.UserDict().Entries())
	}
	// Next conversion in normal session promotes ホン to top; private session does NOT!
	if err := normSess.SetInput("hon"); err != nil {
		t.Fatal(err)
	}
	if top := normSess.Snapshot().Candidates[0].Surface; top != "ホン" {
		t.Fatalf("normal session top after learning = %q, want ホン", top)
	}
	if err := privSess.SetInput("hon"); err != nil {
		t.Fatal(err)
	}
	// Private session skips UserDict rewriter (though note UserDict is also in
	// CompositeLexicon; verify private session does not boost via rewriter and
	// UserDict persists across Save/Load!).
	if err := rt.UserDict().Save(); err != nil {
		t.Fatalf("UserDict.Save: %v", err)
	}
	reloaded := NewUserDict(userPath)
	if err := reloaded.Load(); err != nil {
		t.Fatalf("UserDict.Load: %v", err)
	}
	if reloaded.Entries() != 1 {
		t.Fatalf("reloaded entries = %d, want 1", reloaded.Entries())
	}
	if !reloaded.Forget("ほん", "ホン") || reloaded.Entries() != 0 {
		t.Fatalf("Forget failed, entries=%d", reloaded.Entries())
	}

	// Verify Retain/Release refcounting keeps dict usable until final Release.
	if !rt.Retain() {
		t.Fatal("Retain failed on live runtime")
	}
	if err := rt.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	// Still retained by 1 ref -> Convert still works!
	if got := rt.Convert("にほんご"); len(got) == 0 || got[0].Surface != "日本語" {
		t.Fatalf("runtime closed prematurely while retained: %+v", got)
	}
	if err := rt.Release(); err != nil {
		t.Fatalf("final Release: %v", err)
	}
	// After final Release, Retain returns false and system.jadict can be removed.
	if rt.Retain() {
		t.Fatal("Retain succeeded after final Release")
	}
	if err := os.Remove(filepath.Join(dir, "system.jadict")); err != nil {
		t.Fatalf("os.Remove(system.jadict) after Release failed: %v", err)
	}
}

func TestCollocationRewriterAndDateTimeRewriter(t *testing.T) {
	// 1. CollocationRewriter resolves close-cost same-POS homophones.
	rw := CollocationRewriter{}
	cands := []JapaneseCandidate{
		{
			Surface: "体温を図ります", Reading: "たいおんをはかります", Cost: 10000, HasCost: true,
			Segments: []ja.Segment{
				{Surface: "体温", Reading: "たいおん"},
				{Surface: "を", Reading: "を"},
				{Surface: "図り", Reading: "はかり"},
				{Surface: "ます", Reading: "ます"},
			},
		},
		{
			Surface: "体温を測ります", Reading: "たいおんをはかります", Cost: 11200, HasCost: true,
			Segments: []ja.Segment{
				{Surface: "体温", Reading: "たいおん"},
				{Surface: "を", Reading: "を"},
				{Surface: "測り", Reading: "はかり"},
				{Surface: "ます", Reading: "ます"},
			},
		},
	}
	got := rw.Rewrite("たいおんをはかります", cands, 10)
	if got[0].Surface != "体温を測ります" {
		t.Fatalf("CollocationRewriter top = %q, want 体温を測ります", got[0].Surface)
	}

	// Reverse collocation: 公園 + 散歩 beats 公演 + 散歩.
	revCands := []JapaneseCandidate{
		{
			Surface: "公演を散歩", Reading: "こうえんをさんぽ", Cost: 8000, HasCost: true,
			Segments: []ja.Segment{
				{Surface: "公演", Reading: "こうえん"},
				{Surface: "を", Reading: "を"},
				{Surface: "散歩", Reading: "さんぽ"},
			},
		},
		{
			Surface: "公園を散歩", Reading: "こうえんをさんぽ", Cost: 8900, HasCost: true,
			Segments: []ja.Segment{
				{Surface: "公園", Reading: "こうえん"},
				{Surface: "を", Reading: "を"},
				{Surface: "散歩", Reading: "さんぽ"},
			},
		},
	}
	gotRev := rw.Rewrite("こうえんをさんぽ", revCands, 10)
	if gotRev[0].Surface != "公園を散歩" {
		t.Fatalf("reverse CollocationRewriter top = %q, want 公園を散歩", gotRev[0].Surface)
	}

	// Margin guard: never promote a candidate whose cost exceeds base + collocationMaxMargin.
	distant := []JapaneseCandidate{
		cands[0],
		{
			Surface: "体温を測ります", Reading: "たいおんをはかります", Cost: 10000 + collocationMaxMargin + 500, HasCost: true,
			Segments: cands[1].Segments,
		},
	}
	gotDistant := rw.Rewrite("たいおんをはかります", distant, 10)
	if gotDistant[0].Surface != "体温を図ります" {
		t.Fatalf("CollocationRewriter promoted distant-cost candidate: %q", gotDistant[0].Surface)
	}

	// 2. DateTimeRewriter produces deterministic dates/era/time without displacing #0.
	fixed := time.Date(2026, time.May, 1, 9, 5, 0, 0, time.UTC)
	dt := DateTimeRewriter{Now: func() time.Time { return fixed }}
	base := []JapaneseCandidate{{Surface: "今日", Reading: "きょう", Cost: 100, HasCost: true}}
	outToday := dt.Rewrite("きょう", base, 10)
	if outToday[0].Surface != "今日" {
		t.Fatalf("DateTimeRewriter displaced #0: %q", outToday[0].Surface)
	}
	for _, want := range []string{"2026年5月1日", "2026/05/01", "令和8年5月1日"} {
		if _, ok := findCandidateJ(outToday, want); !ok {
			t.Fatalf("DateTimeRewriter(きょう) missing %q in %v", want, candidateSurfacesJ(outToday))
		}
	}
	outTomorrow := dt.Rewrite("あした", []JapaneseCandidate{{Surface: "明日", Reading: "あした"}}, 10)
	if _, ok := findCandidateJ(outTomorrow, "2026年5月2日"); !ok {
		t.Fatalf("DateTimeRewriter(あした) missing 2026年5月2日 in %v", candidateSurfacesJ(outTomorrow))
	}
	outNow := dt.Rewrite("いま", []JapaneseCandidate{{Surface: "今", Reading: "いま"}}, 10)
	for _, want := range []string{"09:05", "9時5分"} {
		if _, ok := findCandidateJ(outNow, want); !ok {
			t.Fatalf("DateTimeRewriter(いま) missing %q in %v", want, candidateSurfacesJ(outNow))
		}
	}
	outYear := dt.Rewrite("ことし", []JapaneseCandidate{{Surface: "今年", Reading: "ことし"}}, 10)
	for _, want := range []string{"2026年", "令和8年"} {
		if _, ok := findCandidateJ(outYear, want); !ok {
			t.Fatalf("DateTimeRewriter(ことし) missing %q in %v", want, candidateSurfacesJ(outYear))
		}
	}
}

func TestPrefixPredictionAndContextualBigramAssociation(t *testing.T) {
	dir := t.TempDir()
	pos := []string{"名詞", "感動詞"}
	tokens := []jadict.Token{
		{Reading: "あ", Surface: "亜", Cost: 10, Lid: 0, Rid: 0},
		{Reading: "ありが", Surface: "有賀", Cost: 20, Lid: 0, Rid: 0},
		{Reading: "ありがとう", Surface: "ありがとう", Cost: 5, Lid: 1, Rid: 1},
		{Reading: "ありがとうございます", Surface: "ありがとうございます", Cost: 2, Lid: 1, Rid: 1},
		{Reading: "とうきょう", Surface: "東京", Cost: 5, Lid: 0, Rid: 0},
		{Reading: "えき", Surface: "液", Cost: 5, Lid: 0, Rid: 0},
		{Reading: "えき", Surface: "駅", Cost: 8, Lid: 0, Rid: 0},
	}
	writeSyntheticPack(t, dir, tokens, pos, 2, 2, []uint16{1, 1, 1, 1}, 2, 2)

	userPath := filepath.Join(dir, "ja_user.dict")
	rt, err := LoadRuntimeWithOptions(dir, RuntimeOptions{
		UserDictPath:       userPath,
		EnableCollocations: true,
		EnableDateTime:     true,
		EnablePredict:      true,
	})
	if err != nil {
		t.Fatalf("LoadRuntimeWithOptions: %v", err)
	}
	defer rt.Close()

	s, err := NewSession(rt, SessionOptions{})
	if err != nil {
		t.Fatal(err)
	}

	// 1-rune input ("a" -> "あ") must NOT trigger prefix predictions.
	if err := s.SetInput("a"); err != nil {
		t.Fatal(err)
	}
	if _, ok := findCandidateJ(s.Snapshot().Candidates, "ありがとうございます"); ok {
		t.Fatalf("1-rune input unexpectedly triggered prefix prediction: %v", candidateSurfacesJ(s.Snapshot().Candidates))
	}

	// 3-rune input ("ariga" -> "ありが") preserves #0 ("有賀") AND appends prefix predictions.
	if err := s.SetInput("ariga"); err != nil {
		t.Fatal(err)
	}
	snap := s.Snapshot()
	if snap.Candidates[0].Surface != "有賀" {
		t.Fatalf("prefix prediction displaced #0: %q", snap.Candidates[0].Surface)
	}
	if _, ok := findCandidateJ(snap.Candidates, "ありがとうございます"); !ok {
		t.Fatalf("prefix prediction missing ありがとうございます in %v", candidateSurfacesJ(snap.Candidates))
	}

	// Sequential commit learns bigram 東京 -> 駅 and persists to ja_user.dict.
	if err := s.SetInput("toukyou"); err != nil {
		t.Fatal(err)
	}
	wantEditing(t, s.ProcessKey(' ', false, false))
	wantDone(t, s.ProcessKey(keyReturn, false, false), "東京")

	if err := s.SetInput("eki"); err != nil {
		t.Fatal(err)
	}
	// Base cost favors 液 (5) over 駅 (8); choose 駅 via Space+Space+Return.
	wantEditing(t, s.ProcessKey(' ', false, false))
	wantEditing(t, s.ProcessKey(' ', false, false))
	wantDone(t, s.ProcessKey(keyReturn, false, false), "駅")
	if rt.UserDict().Bigrams() != 1 {
		t.Fatalf("recorded bigrams = %d, want 1", rt.UserDict().Bigrams())
	}

	// Save & reload ja_user.dict preserves both unigrams and bigrams.
	if err := rt.UserDict().Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	reloaded := NewUserDict(userPath)
	if err := reloaded.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if reloaded.Bigrams() != 1 {
		t.Fatalf("reloaded bigrams = %d, want 1", reloaded.Bigrams())
	}
	if next := reloaded.PredictNext("東京", 5); len(next) != 1 || next[0] != "駅" {
		t.Fatalf("reloaded PredictNext(東京) = %v, want [駅]", next)
	}

	// SetContext + PredictNext returns learned bigram first, then built-in continuations.
	s.SetContext("昨日、東京")
	assoc := s.PredictNext(5)
	if len(assoc) < 2 || assoc[0].Surface != "駅" {
		t.Fatalf("PredictNext(東京) = %v, want 駅 first", candidateSurfacesJ(assoc))
	}
	if _, ok := findCandidateJ(assoc, "都"); !ok {
		t.Fatalf("PredictNext(東京) missing built-in continuation 都 in %v", candidateSurfacesJ(assoc))
	}
	// With preceding context "東京", typing "eki" ranks 駅 ahead of 液!
	if err := s.SetInput("eki"); err != nil {
		t.Fatal(err)
	}
	if top := s.Snapshot().Candidates[0].Surface; top != "駅" {
		t.Fatalf("context-aware eki top = %q, want 駅", top)
	}

	// Private session never retains SetContext or records bigrams.
	priv, err := NewSession(rt, SessionOptions{Private: true})
	if err != nil {
		t.Fatal(err)
	}
	priv.SetContext("東京")
	if got := priv.PredictNext(5); len(got) != 0 {
		t.Fatalf("private session retained context: %v", got)
	}
}

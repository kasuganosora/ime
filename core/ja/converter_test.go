package ja

import (
	"fmt"
	"reflect"
	"sort"
	"sync"
	"testing"
)

func fixtureConverter(t *testing.T, lex Lexicon, con Connection, p ConverterParams) *Converter {
	t.Helper()
	c, err := NewConverter(lex, con, p)
	if err != nil {
		t.Fatalf("NewConverter: %v", err)
	}
	return c
}

func fixtureMatrix(t *testing.T, rows, cols int) *Matrix {
	t.Helper()
	m, err := NewMatrix(rows, cols)
	if err != nil {
		t.Fatalf("NewMatrix: %v", err)
	}
	return m
}

func requireCandidate(t *testing.T, c Candidate) {
	t.Helper()
	if err := CheckInvariants(c); err != nil {
		t.Fatalf("invariants for %q: %v", c.Surface, err)
	}
}

func candidateSurfaces(cs []Candidate) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Surface
	}
	return out
}

func TestConvertBasic(t *testing.T) {
	lex := MemoryLexicon{
		"にほんご":   {{Surface: "日本語", Cost: 10, Lid: 0, Rid: 0, POS: "名詞", POSRight: "名詞"}},
		"にほん":    {{Surface: "日本", Cost: 5, Lid: 0, Rid: 0}},
		"ご":      {{Surface: "語", Cost: 100}, {Surface: "御", Cost: 6}},
		"とうきょうと": {{Surface: "東京都", Cost: 3, Lid: 0, Rid: 0}},
		"とうきょう":  {{Surface: "東京", Cost: 4, Lid: 0, Rid: 0}},
		"と":      {{Surface: "と", Cost: 0, Lid: 0, Rid: 0}},
		"がっこう":   {{Surface: "学校", Cost: 2, Lid: 0, Rid: 0}},
	}
	c := fixtureConverter(t, lex, nil, ConverterParams{UnlistedFixed: 1000, UnlistedPerRune: 10, MaxCandidates: 32})

	got := c.Convert("にほんご")
	if len(got) == 0 || got[0].Surface != "日本語" || got[0].Cost != 10 {
		t.Fatalf("にほんご top = %+v, want 日本語 cost 10", got)
	}
	for _, cand := range got {
		requireCandidate(t, cand)
	}
	surfaces := candidateSurfaces(got)
	countJP := 0
	for _, s := range surfaces {
		if s == "日本語" {
			countJP++
		}
	}
	if countJP != 1 {
		t.Fatalf("same surface must be deduplicated, got %v", surfaces)
	}
	if len(got) > 1 && !containsString(surfaces, "日本御") {
		t.Fatalf("expected alternative segmentation 日本御, got %v", surfaces)
	}

	got = c.Convert("とうきょうと")
	if len(got) < 2 || got[0].Surface != "東京都" || got[0].Cost != 3 {
		t.Fatalf("とうきょうと top = %v, want 東京都 first", got)
	}
	if !containsString(candidateSurfaces(got), "東京と") {
		t.Fatalf("missing 東京と alternative in %v", candidateSurfaces(got))
	}
	for _, cand := range c.Convert("がっこう") {
		requireCandidate(t, cand)
	}
	if got := c.Convert("がっこう"); len(got) == 0 || got[0].Surface != "学校" {
		t.Fatalf("がっこう top = %v", got)
	}
	if got := c.Convert("がっこう"); got[0].Reading != "がっこう" {
		t.Fatalf("reading = %q", got[0].Reading)
	}
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func TestConvertPreservesPOSStates(t *testing.T) {
	// Two entries share a surface but have different right classes. The
	// cheaper prefix cannot connect to the following word, the costlier one
	// can. State must therefore be (position, known, rid), not surface alone.
	lex := MemoryLexicon{
		"あ": {{Surface: "亜", Cost: 1, Lid: 0, Rid: 1}, {Surface: "亜", Cost: 3, Lid: 0, Rid: 2}},
		"い": {{Surface: "伊", Cost: 5, Lid: 0, Rid: 3}},
	}
	m := fixtureMatrix(t, 4, 4)
	if err := m.Set(1, 0, 100, true); err != nil {
		t.Fatal(err)
	}
	if err := m.Set(2, 0, 0, true); err != nil {
		t.Fatal(err)
	}
	c := fixtureConverter(t, lex, m, ConverterParams{
		ConnScale: 1, UnlistedFixed: 10000, MaxCandidates: 8,
	})
	got := c.Convert("あい")
	if len(got) == 0 {
		t.Fatal("no candidates")
	}
	top := got[0]
	if top.Surface != "亜伊" || top.Cost != 8 {
		t.Fatalf("top = %q cost %d, want 亜伊 cost 8", top.Surface, top.Cost)
	}
	if len(top.Segments) != 2 || top.Segments[0].Rid != 2 {
		t.Fatalf("wrong path: %+v", top.Segments)
	}
	if top.Segments[0].Cost != 3 || top.Segments[1].Cost != 5 {
		t.Fatalf("segment costs = %+v, want [3 5]", top.Segments)
	}
	requireCandidate(t, top)
}

func TestConvertKeepsLaterRightClass(t *testing.T) {
	// The fifth prefix is the most expensive by itself, but only its right
	// class can connect legally to the following word.
	lex := MemoryLexicon{"あ": nil, "い": {{Surface: "合流", Cost: 0, Lid: 0, Rid: 0}}}
	for i := 1; i <= 5; i++ {
		lex["あ"] = append(lex["あ"], Entry{Surface: fmt.Sprintf("候%d", i), Cost: int64((i - 1) * 10), Lid: 0, Rid: i})
	}
	m := fixtureMatrix(t, 6, 2)
	for i := 1; i <= 4; i++ {
		if err := m.Set(i, 0, 0, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Set(5, 0, 0, true); err != nil {
		t.Fatal(err)
	}
	c := fixtureConverter(t, lex, m, ConverterParams{ConnScale: 1, UnlistedFixed: 100000, MaxCandidates: 16})
	got := c.Convert("あい")
	if len(got) == 0 || got[0].Surface != "候5合流" {
		t.Fatalf("top = %v, want 候5合流", got)
	}
	if got[0].Cost != 40 || got[0].Segments[0].Rid != 5 {
		t.Fatalf("top cost/rid = %d/%d, want 40/5", got[0].Cost, got[0].Segments[0].Rid)
	}
}

func TestConvertLaterStateBeatsTruncatedPrefixRanking(t *testing.T) {
	lex := MemoryLexicon{"あ": nil, "い": {{Surface: "後", Cost: 0, Lid: 0, Rid: 0}}}
	for i := 1; i <= 33; i++ {
		lex["あ"] = append(lex["あ"], Entry{Surface: fmt.Sprintf("前%d", i), Cost: int64(i - 1), Lid: 0, Rid: i})
	}
	m := fixtureMatrix(t, 34, 2)
	for i := 1; i <= 32; i++ {
		if err := m.Set(i, 0, 0, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Set(33, 0, 0, true); err != nil {
		t.Fatal(err)
	}
	c := fixtureConverter(t, lex, m, ConverterParams{ConnScale: 1, UnlistedFixed: 100000, MaxCandidates: 32})
	got := c.Convert("あい")
	if len(got) == 0 || got[0].Surface != "前33後" {
		t.Fatalf("top = %v, want 前33後 (33rd prefix must win after suffix)", got)
	}
	if got[0].Cost != 32 {
		t.Fatalf("cost = %d, want 32", got[0].Cost)
	}
}

func TestConvertEOSChangesWinner(t *testing.T) {
	lex := MemoryLexicon{
		"あ": {{Surface: "安", Cost: 1, Lid: 0, Rid: 1}, {Surface: "亜", Cost: 4, Lid: 0, Rid: 2}},
	}
	for _, forbidFirstEOS := range []bool{false, true} {
		m := fixtureMatrix(t, 3, 2)
		if err := m.Set(0, 0, 0, true); err != nil {
			t.Fatal(err)
		}
		if err := m.Set(1, 1, 10, true); err != nil {
			t.Fatal(err)
		}
		if err := m.Set(2, 1, 0, true); err != nil {
			t.Fatal(err)
		}
		if forbidFirstEOS {
			if err := m.Set(1, 1, 0, false); err != nil {
				t.Fatal(err)
			}
		}
		c := fixtureConverter(t, lex, m, ConverterParams{
			ConnScale: 1, UseEOS: true, BOSRid: 0, EOSLid: 1, UnlistedFixed: 100000, MaxCandidates: 8,
		})
		got := c.Convert("あ")
		if len(got) == 0 || got[0].Surface != "亜" {
			t.Fatalf("forbidFirstEOS=%v: top = %v, want 亜", forbidFirstEOS, got)
		}
		if got[0].Cost != 4 {
			t.Fatalf("forbidFirstEOS=%v: cost = %d, want 4", forbidFirstEOS, got[0].Cost)
		}
		if forbidFirstEOS {
			for _, cand := range got {
				if cand.Surface == "安" {
					t.Fatalf("first EOS transition forbidden but 安 was returned")
				}
			}
		} else if !containsString(candidateSurfaces(got), "安") {
			// The unsafe bare-cost winner should still be reported, just not
			// ahead of the EOS-aware winner.
			t.Fatalf("expected 安 as a lower candidate, got %v", candidateSurfaces(got))
		}
		for _, cand := range got {
			requireCandidate(t, cand)
		}
	}
}

func TestConvertEOSCostIncludedInLastSegment(t *testing.T) {
	lex := MemoryLexicon{"あ": {{Surface: "安", Cost: 1, Lid: 0, Rid: 1}}}
	m := fixtureMatrix(t, 2, 2)
	if err := m.Set(0, 0, 0, true); err != nil {
		t.Fatal(err)
	}
	if err := m.Set(1, 1, 10, true); err != nil {
		t.Fatal(err)
	}
	c := fixtureConverter(t, lex, m, ConverterParams{
		ConnScale: 1, UseEOS: true, BOSRid: 0, EOSLid: 1, UnlistedFixed: 99999,
	})
	got := c.Convert("あ")
	if len(got) == 0 || got[0].Cost != 11 || got[0].Segments[0].Cost != 11 {
		t.Fatalf("EOS not folded into last segment: %+v", got)
	}
	requireCandidate(t, got[0])
}

func TestConvertUnknownBoundaries(t *testing.T) {
	lex := MemoryLexicon{
		"き": {{Surface: "木", Cost: 5, Lid: 0, Rid: 1}},
		"け": {{Surface: "毛", Cost: 7, Lid: 0, Rid: 2}},
	}
	m := fixtureMatrix(t, 3, 3)
	p := ConverterParams{
		ConnScale: 1, ConnUnlistedCost: 30, UnlistedFixed: 20, UnlistedPerRune: 0,
		MaxFallbackRunes: 1, MaxSegmentRunes: 4, BOSRid: 0, EOSLid: 2, MaxCandidates: 32,
	}
	c := fixtureConverter(t, lex, m, p)

	got := c.Convert("かきくけ")
	if len(got) == 0 || got[0].Surface != "カ木ク毛" {
		t.Fatalf("mixed top = %v, want カ木ク毛", got)
	}
	top := got[0]
	if top.Cost != 172 {
		t.Fatalf("mixed cost = %d, want 172", top.Cost)
	}
	wantFlags := []bool{true, false, true, false}
	wantCosts := []int64{50, 35, 50, 37}
	if len(top.Segments) != 4 {
		t.Fatalf("segments = %+v", top.Segments)
	}
	for i, seg := range top.Segments {
		if seg.Unlisted != wantFlags[i] || seg.Cost != wantCosts[i] {
			t.Fatalf("segment %d = %+v, want unlisted=%v cost=%d", i, seg, wantFlags[i], wantCosts[i])
		}
	}
	requireCandidate(t, top)

	// UNK -> UNK and UNK -> EOS: every UNK-involved boundary is charged by the
	// profile constant and the matrix is never indexed with rid=-1.
	m2 := fixtureMatrix(t, 3, 3)
	c2 := fixtureConverter(t, MemoryLexicon{}, m2, p)
	got = c2.Convert("かく")
	if len(got) == 0 || got[0].Surface != "カク" || got[0].Cost != 100 {
		t.Fatalf("UNK->UNK top = %+v, want カク cost 100", got)
	}
	if len(got[0].Segments) != 2 || got[0].Segments[0].Cost != 50 || got[0].Segments[1].Cost != 50 {
		t.Fatalf("UNK->UNK segments = %+v", got[0].Segments)
	}
	requireCandidate(t, got[0])

	pEOS := p
	pEOS.UseEOS = true
	c3 := fixtureConverter(t, MemoryLexicon{}, m2, pEOS)
	got = c3.Convert("か")
	if len(got) == 0 || got[0].Surface != "カ" || got[0].Cost != 80 {
		t.Fatalf("UNK->EOS top = %+v, want カ cost 80", got)
	}
	if len(got[0].Segments) != 1 || got[0].Segments[0].Cost != 80 {
		t.Fatalf("UNK->EOS segment cost = %+v", got[0].Segments)
	}
	requireCandidate(t, got[0])

	// Known -> UNK and then EOS (known last is covered separately).
	lexOne := MemoryLexicon{"か": {{Surface: "蚊", Cost: 10, Lid: 0, Rid: 1}}}
	c4 := fixtureConverter(t, lexOne, m2, p)
	got = c4.Convert("かき")
	if len(got) == 0 || got[0].Surface != "蚊キ" || got[0].Cost != 60 {
		t.Fatalf("known->UNK top = %+v, want 蚊キ cost 60", got)
	}
}

func TestConvertUnknownThenDictionary(t *testing.T) {
	lex := MemoryLexicon{"き": {{Surface: "木", Cost: 10, Lid: 0, Rid: 1}}}
	m := fixtureMatrix(t, 2, 2)
	p := ConverterParams{
		ConnScale: 1, ConnUnlistedCost: 30, UnlistedFixed: 20,
		MaxFallbackRunes: 1, MaxSegmentRunes: 2, MaxCandidates: 8,
	}
	c := fixtureConverter(t, lex, m, p)
	got := c.Convert("かき")
	if len(got) == 0 || got[0].Surface != "カ木" || got[0].Cost != 90 {
		t.Fatalf("top = %+v, want カ木 cost 90", got)
	}
	if len(got[0].Segments) != 2 || got[0].Segments[1].Cost != 40 {
		t.Fatalf("segments = %+v", got[0].Segments)
	}
	requireCandidate(t, got[0])

	// Without any known continuation the initial UNK segment must still be
	// charged once for BOS.
	got = fixtureConverter(t, MemoryLexicon{}, m, p).Convert("か")
	if len(got) == 0 || got[0].Cost != 50 {
		t.Fatalf("initial UNK top = %+v, want cost 50", got)
	}
}

func TestConvertForbiddenTransition(t *testing.T) {
	lex := MemoryLexicon{
		"あ": {{Surface: "亜", Cost: 0, Lid: 0, Rid: 1}},
		"い": {{Surface: "伊", Cost: 0, Lid: 0, Rid: 2}},
	}
	m := fixtureMatrix(t, 3, 3)
	if err := m.Set(1, 0, 12, true); err != nil {
		t.Fatal(err)
	}
	c := fixtureConverter(t, lex, m, ConverterParams{ConnScale: 1, UnlistedFixed: 1000, MaxCandidates: 8})
	if got := c.Convert("あい"); len(got) == 0 || got[0].Surface != "亜伊" || got[0].Cost != 12 {
		t.Fatalf("allowed transition top = %v, want 亜伊 cost 12", got)
	}
	if cost, ok := m.Cost(1, 0); !ok || cost != 12 {
		t.Fatalf("Matrix.Cost(1,0) = %d,%v", cost, ok)
	}
	if err := m.Set(1, 0, 0, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Cost(1, 0); ok {
		t.Fatal("forbidden matrix cell reported allowed")
	}
	if got := c.Convert("あい"); containsString(candidateSurfaces(got), "亜伊") {
		t.Fatalf("forbidden transition produced 亜伊: %v", got)
	}
}

func TestConvertSameSurfaceKeepsLegalPath(t *testing.T) {
	lex := MemoryLexicon{
		"あ": {{Surface: "亜", Cost: 0, Lid: 0, Rid: 1}, {Surface: "亜", Cost: 5, Lid: 0, Rid: 2}},
		"い": {{Surface: "伊", Cost: 0, Lid: 0, Rid: 0}},
	}
	m := fixtureMatrix(t, 4, 4)
	if err := m.Set(1, 0, 0, false); err != nil {
		t.Fatal(err)
	}
	c := fixtureConverter(t, lex, m, ConverterParams{ConnScale: 1, UnlistedFixed: 1000, MaxCandidates: 8})
	got := c.Convert("あい")
	if len(got) == 0 || got[0].Surface != "亜伊" {
		t.Fatalf("top = %v, want legal 亜伊 from second POS entry", got)
	}
	if got[0].Cost != 5 || len(got[0].Segments) != 2 || got[0].Segments[0].Rid != 2 {
		t.Fatalf("path = %+v, want second variant cost 5", got[0])
	}
	requireCandidate(t, got[0])
}

func TestConvertPropagatesSegmentMetadata(t *testing.T) {
	lex := MemoryLexicon{
		"あ": {{Surface: "訂", Cost: 1, Lid: 2, Rid: 3, POS: "名詞", POSRight: "名詞-普通", SpellingCorrection: true, Kind: 2}},
		"い": {{Surface: "伊", Cost: 1, Lid: 4, Rid: 5, POS: "接尾", POSRight: "接尾"}},
	}
	c := fixtureConverter(t, lex, nil, ConverterParams{UnlistedFixed: 1000, MaxCandidates: 8})
	got := c.Convert("あい")
	if len(got) == 0 || got[0].Surface != "訂伊" {
		t.Fatalf("top = %v", got)
	}
	first, second := got[0].Segments[0], got[0].Segments[1]
	if !first.SpellingCorrection || first.Kind != 2 || first.POS != "名詞" || first.POSRight != "名詞-普通" {
		t.Fatalf("first metadata lost: %+v", first)
	}
	if first.Lid != 2 || first.Rid != 3 || second.Lid != 4 || second.Rid != 5 {
		t.Fatalf("POS ids lost: %+v / %+v", first, second)
	}
	if second.SpellingCorrection || second.POS != "接尾" {
		t.Fatalf("second metadata = %+v", second)
	}
	requireCandidate(t, got[0])
}

func TestConvertNormalizationAndLimits(t *testing.T) {
	lex := MemoryLexicon{
		"にほんご": {{Surface: "日本語", Cost: 1}, {Surface: "日本語", Cost: 2}},
	}
	c := fixtureConverter(t, lex, nil, ConverterParams{UnlistedFixed: 1000, MaxCandidates: 2})
	base := c.Convert("にほんご")
	if len(base) != 2 || base[0].Surface != "日本語" || base[0].Cost != 1 || base[1].Surface != "ニホンゴ" {
		t.Fatalf("base = %+v", base)
	}
	for _, input := range []string{"ニホンゴ", "に ほん\tご", "ニホンご", "にほんご\x00"} {
		got := c.Convert(input)
		if len(got) != 2 || got[0].Surface != "日本語" || got[0].Cost != 1 || got[0].Reading != "にほんご" {
			t.Fatalf("Convert(%q) = %+v", input, got)
		}
	}
	for _, input := range []string{"", "   ", "\x00\t"} {
		if got := c.Convert(input); got != nil {
			t.Fatalf("Convert(%q) = %+v, want nil", input, got)
		}
	}
	if got := c.Convert(string([]byte{0xff, 0xfe})); got != nil {
		t.Fatalf("invalid UTF-8 returned %+v", got)
	}
}

func TestConvertCandidateLimitAndDeterminism(t *testing.T) {
	lex := MemoryLexicon{"あ": nil}
	for i := 0; i < 12; i++ {
		lex["あ"] = append(lex["あ"], Entry{Surface: fmt.Sprintf("字%02d", i), Cost: int64(10 - i)})
	}
	c := fixtureConverter(t, lex, nil, ConverterParams{UnlistedFixed: 1000, MaxCandidates: 5})
	first := c.Convert("あ")
	if len(first) != 5 {
		t.Fatalf("len = %d, want 5", len(first))
	}
	for i := 1; i < len(first); i++ {
		if first[i-1].Cost > first[i].Cost {
			t.Fatalf("not sorted: %+v", first)
		}
	}
	if err := CheckInvariants(first[0]); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		if got := c.Convert("あ"); !reflect.DeepEqual(got, first) {
			t.Fatalf("nondeterministic on run %d: %+v vs %+v", i, got, first)
		}
	}
	var wg sync.WaitGroup
	errs := make(chan string, 8)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				if got := c.Convert("あ"); !reflect.DeepEqual(got, first) {
					errs <- fmt.Sprintf("concurrent mismatch on run %d", i)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Fatal(msg)
	}
}

func TestMatrix(t *testing.T) {
	if _, err := NewMatrix(0, 1); err == nil {
		t.Fatal("zero rows accepted")
	}
	if _, err := NewMatrix(1, -1); err == nil {
		t.Fatal("negative cols accepted")
	}
	m := fixtureMatrix(t, 2, 3)
	if cost, ok := m.Cost(1, 2); !ok || cost != 0 {
		t.Fatalf("default cell = %d,%v, want 0,true", cost, ok)
	}
	if err := m.Set(0, 1, -7, true); err != nil {
		t.Fatal(err)
	}
	if cost, ok := m.Cost(0, 1); !ok || cost != -7 {
		t.Fatalf("set cell = %d,%v, want -7,true", cost, ok)
	}
	if err := m.Set(0, 1, 0, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Cost(0, 1); ok {
		t.Fatal("forbidden cell allowed")
	}
	if err := m.Set(2, 0, 1, true); err == nil {
		t.Fatal("out-of-range row accepted")
	}
	if err := m.Set(0, 3, 1, true); err == nil {
		t.Fatal("out-of-range col accepted")
	}
	if _, ok := m.Cost(-1, 0); ok {
		t.Fatal("negative row allowed")
	}
	var nilMatrix *Matrix
	if _, ok := nilMatrix.Cost(0, 0); ok {
		t.Fatal("nil matrix allowed")
	}
}

func TestNewConverterValidation(t *testing.T) {
	lex := MemoryLexicon{}
	if _, err := NewConverter(nil, nil, ConverterParams{}); err == nil {
		t.Fatal("nil lexicon accepted")
	}
	if _, err := NewConverter(lex, nil, ConverterParams{ConnScale: 1}); err == nil {
		t.Fatal("ConnScale>0 without connection accepted")
	}
	if _, err := NewConverter(lex, nil, ConverterParams{MaxCandidates: 257}); err == nil {
		t.Fatal("oversized limits accepted")
	}
	if _, err := NewConverter(lex, nil, ConverterParams{UseEOS: true, EOSLid: -1}); err == nil {
		t.Fatal("negative EOS class accepted")
	}
	if _, err := NewConverter(lex, nil, ConverterParams{ConnScale: -1}); err != nil {
		t.Fatalf("negative ConnScale should normalize to 0, got %v", err)
	}
}

// ---- exhaustive reference decoder ----

type refPath struct {
	surface string
	cost    int64
	segCos  []int64
}

func refEffective(p ConverterParams) ConverterParams {
	if p.MaxSegmentRunes <= 0 {
		p.MaxSegmentRunes = 24
	}
	if p.MaxFallbackRunes <= 0 {
		p.MaxFallbackRunes = 32
	}
	if p.MaxCandidates <= 0 {
		p.MaxCandidates = 32
	}
	if p.ConnScale < 0 {
		p.ConnScale = 0
	}
	return p
}

func refTransition(con Connection, p ConverterParams, prevKnown bool, prevRid int, curKnown bool, curLid int) (int64, bool) {
	if p.ConnScale == 0 {
		return 0, true
	}
	if !prevKnown || !curKnown {
		return p.ConnUnlistedCost * p.ConnScale, true
	}
	v, ok := con.Cost(prevRid, curLid)
	if !ok {
		return 0, false
	}
	return v * p.ConnScale, true
}

func refEOS(con Connection, p ConverterParams, lastKnown bool, lastRid int) (int64, bool) {
	if !p.UseEOS || p.ConnScale == 0 {
		return 0, true
	}
	if !lastKnown {
		return p.ConnUnlistedCost * p.ConnScale, true
	}
	v, ok := con.Cost(lastRid, p.EOSLid)
	if !ok {
		return 0, false
	}
	return v * p.ConnScale, true
}

func refEnumerate(lex Lexicon, con Connection, params ConverterParams, input string) []refPath {
	p := refEffective(params)
	runes := []rune(input)
	var out []refPath
	var rec func(pos int, prevKnown bool, prevRid int, surface string, cost int64, segs []int64)
	rec = func(pos int, prevKnown bool, prevRid int, surface string, cost int64, segs []int64) {
		n := len(runes)
		if pos == n {
			eos, ok := refEOS(con, p, prevKnown, prevRid)
			if !ok {
				return
			}
			finalSegs := append([]int64(nil), segs...)
			if len(finalSegs) > 0 && eos != 0 {
				finalSegs[len(finalSegs)-1] += eos
			}
			out = append(out, refPath{surface: surface, cost: cost + eos, segCos: finalSegs})
			return
		}
		maxSpan := p.MaxSegmentRunes
		if p.MaxFallbackRunes > maxSpan {
			maxSpan = p.MaxFallbackRunes
		}
		for l := 1; l <= maxSpan && pos+l <= n; l++ {
			reading := string(runes[pos : pos+l])
			if l <= p.MaxSegmentRunes {
				if entries := lex.Lookup(reading); entries != nil {
					for _, e := range entries {
						tr, ok := refTransition(con, p, prevKnown, prevRid, true, e.Lid)
						if !ok {
							continue
						}
						sc := e.Cost + p.BaseEdgePenalty + int64(l)*p.RuneLengthPenalty + tr
						rec(pos+l, true, e.Rid, surface+e.Surface, cost+sc, append(segs, sc))
					}
				}
			}
			if l <= p.MaxFallbackRunes {
				tr, ok := refTransition(con, p, prevKnown, prevRid, false, -1)
				if !ok {
					continue
				}
				sc := p.UnlistedFixed + int64(l)*p.UnlistedPerRune + tr
				rec(pos+l, false, -1, surface+kanaToKatakana(reading), cost+sc, append(segs, sc))
			}
		}
	}
	rec(0, true, p.BOSRid, "", 0, nil)
	return out
}

func refBestBySurface(paths []refPath) (map[string]int64, []string) {
	best := make(map[string]int64)
	for _, p := range paths {
		if old, ok := best[p.surface]; !ok || p.cost < old {
			best[p.surface] = p.cost
		}
	}
	surfaces := make([]string, 0, len(best))
	for s := range best {
		surfaces = append(surfaces, s)
	}
	sort.Slice(surfaces, func(i, j int) bool {
		if best[surfaces[i]] != best[surfaces[j]] {
			return best[surfaces[i]] < best[surfaces[j]]
		}
		return surfaces[i] < surfaces[j]
	})
	return best, surfaces
}

func exhaustiveFixture() (MemoryLexicon, *Matrix) {
	lex := MemoryLexicon{
		"あ":   {{Surface: "阿", Cost: 3, Lid: 0, Rid: 1}, {Surface: "亜", Cost: 1, Lid: 1, Rid: 2}, {Surface: "唖", Cost: 2, Lid: 2, Rid: 0}},
		"い":   {{Surface: "伊", Cost: 5, Lid: 1, Rid: 1}, {Surface: "夷", Cost: -2, Lid: 2, Rid: 2}},
		"う":   {{Surface: "宇", Cost: 7, Lid: 0, Rid: 2}, {Surface: "烏", Cost: 1, Lid: 2, Rid: 1}, {Surface: "羽", Cost: 4, Lid: 1, Rid: 0}},
		"あい":  {{Surface: "愛", Cost: 2, Lid: 0, Rid: 0}, {Surface: "藍", Cost: 4, Lid: 1, Rid: 1}},
		"いう":  {{Surface: "言", Cost: -1, Lid: 2, Rid: 1}},
		"あいう": {{Surface: "相", Cost: 6, Lid: 1, Rid: 2}},
	}
	m, _ := NewMatrix(4, 4)
	// rows = previous right class 0..2, plus BOS row 3.
	// cols = current left class 0..2, plus EOS col 3.
	set := func(r, c int, v int64) { _ = m.Set(r, c, v, true) }
	_ = m.Set(1, 2, 0, false)
	set(0, 0, 2)
	set(0, 1, -4)
	set(0, 2, 1)
	set(0, 3, 5)
	set(1, 0, -1)
	set(1, 1, 3)
	set(1, 3, 2)
	set(2, 0, 4)
	set(2, 1, -2)
	set(2, 2, 0)
	set(2, 3, -3)
	set(3, 0, 1)
	set(3, 1, -1)
	set(3, 2, 2)
	set(3, 3, 9)
	return lex, m
}

func TestConvertExhaustiveReference(t *testing.T) {
	lex, m := exhaustiveFixture()
	matrixParams := ConverterParams{
		BaseEdgePenalty: 1, RuneLengthPenalty: 1, UnlistedFixed: 3, UnlistedPerRune: 1,
		ConnScale: 1, ConnUnlistedCost: 2, MaxSegmentRunes: 6, MaxFallbackRunes: 2,
		MaxCandidates: 256, BOSRid: 3, UseEOS: true, EOSLid: 3,
	}
	noMatrixParams := ConverterParams{
		BaseEdgePenalty: 1, RuneLengthPenalty: 1, UnlistedFixed: 2, UnlistedPerRune: 0,
		MaxSegmentRunes: 6, MaxFallbackRunes: 3, MaxCandidates: 256,
	}
	scaledParams := ConverterParams{
		BaseEdgePenalty: -1, RuneLengthPenalty: 2, UnlistedFixed: 4, UnlistedPerRune: -1,
		ConnScale: 2, ConnUnlistedCost: 2, MaxSegmentRunes: 6, MaxFallbackRunes: 1,
		MaxCandidates: 256, BOSRid: 3, UseEOS: true, EOSLid: 3,
	}
	configs := []struct {
		name string
		con  Connection
		p    ConverterParams
	}{
		{"matrix-asymmetric-eos", m, matrixParams},
		{"no-matrix", nil, noMatrixParams},
		{"scaled-signed", m, scaledParams},
	}
	alphabet := []string{"あ", "い", "う"}
	var inputs []string
	for length := 1; length <= 4; length++ {
		var grow func(prefix string, depth int)
		grow = func(prefix string, depth int) {
			if depth == 0 {
				inputs = append(inputs, prefix)
				return
			}
			for _, s := range alphabet {
				grow(prefix+s, depth-1)
			}
		}
		grow("", length)
	}
	inputs = append(inputs, "あいうあいう", "いいいいいい")

	for _, cfg := range configs {
		cfg := cfg
		t.Run(cfg.name, func(t *testing.T) {
			p := refEffective(cfg.p)
			c, err := NewConverter(lex, cfg.con, cfg.p)
			if err != nil {
				t.Fatalf("NewConverter: %v", err)
			}
			for _, input := range inputs {
				refs := refEnumerate(lex, cfg.con, cfg.p, input)
				if len(refs) == 0 {
					if got := c.Convert(input); len(got) != 0 {
						t.Fatalf("%q: converter returned %v, reference has no legal paths", input, got)
					}
					continue
				}
				best, surfaces := refBestBySurface(refs)
				got := c.Convert(input)
				if len(got) == 0 {
					t.Fatalf("%q: converter returned no candidates", input)
				}
				if len(got) > p.MaxCandidates {
					t.Fatalf("%q: returned %d > limit %d", input, len(got), p.MaxCandidates)
				}
				if got[0].Cost != best[surfaces[0]] || got[0].Surface != surfaces[0] {
					t.Fatalf("%q: top = %q/%d, reference = %q/%d", input, got[0].Surface, got[0].Cost, surfaces[0], best[surfaces[0]])
				}
				// Compare the leading part of the candidate list for short
				// inputs. Every returned surface must have its reference-best
				// cost and satisfy segment accounting.
				compare := len(surfaces)
				if compare > len(got) {
					compare = len(got)
				}
				for _, cand := range got {
					if err := CheckInvariants(cand); err != nil {
						t.Fatalf("%q: candidate %q invalid: %v", input, cand.Surface, err)
					}
					if cand.Reading != input {
						// Inputs use only hiragana, so normalization is identity.
						t.Fatalf("%q: reading = %q", input, cand.Reading)
					}
					if want, ok := best[cand.Surface]; !ok || want != cand.Cost {
						t.Fatalf("%q: candidate %q/%d not a reference-best path (ref=%d, ok=%v)", input, cand.Surface, cand.Cost, want, ok)
					}
				}
				if len(input) <= 3 {
					for i := 0; i < compare; i++ {
						if got[i].Surface != surfaces[i] || got[i].Cost != best[surfaces[i]] {
							t.Fatalf("%q: candidate %d = %q/%d, reference = %q/%d", input, i, got[i].Surface, got[i].Cost, surfaces[i], best[surfaces[i]])
						}
					}
				}
				for i := 1; i < len(got); i++ {
					if got[i-1].Cost > got[i].Cost {
						t.Fatalf("%q: candidates not cost-sorted", input)
					}
				}
				// Same input must produce the same output across repeated runs.
				if again := c.Convert(input); !reflect.DeepEqual(got, again) {
					t.Fatalf("%q: nondeterministic output", input)
				}
			}
		})
	}
}

func TestCheckInvariantsDetectsTampering(t *testing.T) {
	c := Candidate{
		Surface:  "日本",
		Reading:  "にほん",
		Cost:     10,
		Segments: []Segment{{Surface: "日", Reading: "に", Cost: 5}, {Surface: "本", Reading: "ほん", Cost: 5}},
	}
	if err := CheckInvariants(c); err != nil {
		t.Fatalf("valid candidate rejected: %v", err)
	}
	bad := c
	bad.Cost = 9
	if err := CheckInvariants(bad); err == nil {
		t.Fatal("cost mismatch accepted")
	}
	bad = c
	bad.Surface = "日本国"
	if err := CheckInvariants(bad); err == nil {
		t.Fatal("surface mismatch accepted")
	}
	bad = c
	bad.Reading = "にっぽん"
	if err := CheckInvariants(bad); err == nil {
		t.Fatal("reading mismatch accepted")
	}
}

func TestConvertFallbackExceedsMaxSegmentRunes(t *testing.T) {
	// MaxFallbackRunes > MaxSegmentRunes must allow single unlisted fallback
	// segments longer than MaxSegmentRunes (e.g. default 32 > 24).
	c := fixtureConverter(t, MemoryLexicon{}, nil, ConverterParams{
		UnlistedFixed:    100,
		UnlistedPerRune:  1,
		MaxSegmentRunes:  2,
		MaxFallbackRunes: 4,
		MaxCandidates:    8,
	})
	got := c.Convert("あいうえ")
	if len(got) == 0 {
		t.Fatal("no candidates")
	}
	// Single 4-rune fallback costs 104, whereas two 2-rune fallbacks cost 204.
	if got[0].Surface != "アイウエ" || got[0].Cost != 104 || len(got[0].Segments) != 1 {
		t.Fatalf("top = %+v, want single 4-rune segment cost 104", got[0])
	}
	requireCandidate(t, got[0])
}

func TestConvertDuplicateSurfaceDoesNotEvictDistinctCandidates(t *testing.T) {
	// Multiple segmentations of the same prefix surface ("XX") with the same
	// right class must deduplicate before truncating to MaxCandidates=2, so
	// the distinct surface "YY" is not evicted.
	lex := MemoryLexicon{
		"あ": {{Surface: "X", Cost: 1, Lid: 0, Rid: 0}},
		"ああ": {
			{Surface: "XX", Cost: 1, Lid: 0, Rid: 0},
			{Surface: "XX", Cost: 2, Lid: 0, Rid: 0},
			{Surface: "XX", Cost: 3, Lid: 0, Rid: 0},
			{Surface: "YY", Cost: 5, Lid: 0, Rid: 0},
		},
		"い": {{Surface: "Z", Cost: 1, Lid: 0, Rid: 0}},
	}
	c := fixtureConverter(t, lex, nil, ConverterParams{
		UnlistedFixed: 10000,
		MaxCandidates: 2,
	})
	got := c.Convert("ああい")
	surfaces := candidateSurfaces(got)
	if len(got) != 2 || surfaces[0] != "XXZ" || surfaces[1] != "YYZ" {
		t.Fatalf("got = %v, want [XXZ YYZ]", surfaces)
	}
}

func TestNewConverterRejectsNegativeBOSRidWithConnScale(t *testing.T) {
	m := fixtureMatrix(t, 2, 2)
	if _, err := NewConverter(MemoryLexicon{}, m, ConverterParams{
		ConnScale: 1,
		UseEOS:    false,
		BOSRid:    -1,
	}); err == nil {
		t.Fatal("negative BOSRid with ConnScale>0 and UseEOS=false accepted")
	}
}

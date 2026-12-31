package jaquality

import (
	"encoding/json"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/kasuganosora/ime/core/ja"
	"github.com/kasuganosora/ime/core/japanese"
)

func TestDefaultDataset(t *testing.T) {
	ds, sha, err := DefaultDataset()
	if err != nil {
		t.Fatalf("DefaultDataset: %v", err)
	}
	if len(sha) != 64 {
		t.Fatalf("dataset sha256 = %q", sha)
	}
	if len(ds.Cases) != 364 {
		t.Fatalf("cases = %d, want 364", len(ds.Cases))
	}
	counts := make(map[string]int)
	unique := make(map[string]bool)
	annotated := 0
	for _, c := range ds.Cases {
		counts[c.Group+"/"+c.Split]++
		if unique[c.Reading] {
			t.Fatalf("duplicate reading %q", c.Reading)
		}
		unique[c.Reading] = true
		if len(c.Boundaries) > 0 {
			annotated++
			if c.Group != "common-sentence" {
				t.Fatalf("%s: boundary annotation outside sentences", c.ID)
			}
		}
	}
	want := map[string]int{
		"core-word/dev": 100, "core-word/holdout": 100,
		"common-sentence/dev": 50, "common-sentence/holdout": 50,
		"multi-answer/dev": 8, "multi-answer/holdout": 6,
		"inflection/dev": 5, "inflection/holdout": 5,
		"loanword/dev": 5, "loanword/holdout": 5,
		"name/dev": 5, "name/holdout": 5,
		"mixed-unknown/dev": 5, "mixed-unknown/holdout": 5,
		"symbol/dev": 5, "symbol/holdout": 5,
	}
	for key, n := range want {
		if counts[key] != n {
			t.Errorf("%s = %d, want %d", key, counts[key], n)
		}
	}
	if annotated != 100 {
		t.Errorf("annotated sentences = %d, want 100", annotated)
	}
	for _, devProbe := range []string{
		"とうきょうと", "こんにちわ", "ぱそこん", "わたしはがくせいです",
		"きょうはいいてんきです", "とうきょうにいきます",
	} {
		if unique[devProbe] {
			t.Errorf("development probe %q leaked into the frozen set", devProbe)
		}
	}
}

func TestDatasetRejectsInvalidBoundaryAndTemplate(t *testing.T) {
	ds, _, err := DefaultDataset()
	if err != nil {
		t.Fatal(err)
	}
	bad := *ds
	bad.Cases = append([]Case(nil), ds.Cases...)
	bad.Cases[0].Boundaries = []int{0}
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "boundary") {
		t.Fatalf("invalid boundary error = %v", err)
	}
	// Reuse a template from the opposite split.
	for i := range ds.Cases {
		if ds.Cases[i].Group == "common-sentence" && ds.Cases[i].Split == "dev" {
			bad = *ds
			bad.Cases = append([]Case(nil), ds.Cases...)
			for j := range bad.Cases {
				if bad.Cases[j].Group == "common-sentence" && bad.Cases[j].Split == "holdout" {
					bad.Cases[j].Template = ds.Cases[i].Template
					break
				}
			}
			break
		}
	}
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "template") {
		t.Fatalf("cross-split template error = %v", err)
	}
}

func syntheticRuntime(t *testing.T, maxCandidates int) *japanese.Runtime {
	t.Helper()
	lex := ja.MemoryLexicon{
		"にほんご":  {{Surface: "日本語", Cost: 1}},
		"を":     {{Surface: "を", Cost: 0}},
		"べんきょう": {{Surface: "勉強", Cost: 1}},
		"します":   {{Surface: "します", Cost: 1}},
		"ほん":    {{Surface: "本", Cost: 1}},
	}
	conv, err := ja.NewConverter(lex, nil, ja.ConverterParams{
		ConnScale: 0, UnlistedFixed: 1000000, UnlistedPerRune: 1000,
		MaxSegmentRunes: 16, MaxFallbackRunes: 16, MaxCandidates: maxCandidates,
		BOSRid: 0, UseEOS: false, EOSLid: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := japanese.NewRuntime(conv)
	if err != nil {
		t.Fatal(err)
	}
	return rt
}

func TestEvaluateSummaryAndBoundary(t *testing.T) {
	ds := &Dataset{
		Schema: DatasetSchema, FrozenAt: "test",
		Cases: []Case{
			{ID: "cw-dev-1", Split: "dev", Group: "core-word", Reading: "ほん", Accept: []string{"本"}},
			{ID: "cw-holdout-1", Split: "holdout", Group: "core-word", Reading: "べんきょう", Accept: []string{"勉強"}},
			{ID: "cs-holdout-1", Split: "holdout", Group: "common-sentence",
				Reading: "にほんごをべんきょうします", Accept: []string{"日本語を勉強します"},
				Boundaries: []int{4, 5, 10}, Template: "sentence"},
		},
	}
	rt := syntheticRuntime(t, 8)
	results := Evaluate(ds, rt, 8)
	if len(results) != 3 {
		t.Fatalf("results = %d", len(results))
	}
	if !results[0].DecoderTop1Hit || results[0].DecoderTop1 != "本" {
		t.Errorf("first result = %+v", results[0])
	}
	sentence := results[2]
	if !sentence.DecoderTop1Hit || sentence.DecoderTop1 != "日本語を勉強します" {
		t.Fatalf("sentence top1 = %q", sentence.DecoderTop1)
	}
	if got := strings.Join(sentence.DecoderTop1Segments, "/"); got != "日本語/を/勉強/します" {
		t.Fatalf("sentence segments = %q", got)
	}
	if sentence.BoundaryTP != 3 || sentence.BoundaryFP != 0 || sentence.BoundaryFN != 0 || math.Abs(sentence.BoundaryF1-1) > 1e-12 {
		t.Fatalf("boundary metrics = tp=%d fp=%d fn=%d f1=%v", sentence.BoundaryTP, sentence.BoundaryFP, sentence.BoundaryFN, sentence.BoundaryF1)
	}
	summary := BuildSummary(ds, results)
	if summary.TotalCases != 3 || len(summary.Results) != 3 {
		t.Fatalf("summary = %+v", summary)
	}
	core := findSummary(summary, "core-word", "holdout")
	if core == nil || core.Total != 1 || core.Decoder.Top1Hits != 1 {
		t.Fatalf("core summary = %+v", core)
	}
	sentences := findSummary(summary, "common-sentence", "holdout")
	if sentences == nil || sentences.Boundary.Annotated != 1 || sentences.Boundary.F1 != 1 {
		t.Fatalf("sentence summary = %+v", sentences)
	}
}

func TestVisibleListFillsFallbackBudget(t *testing.T) {
	ds := &Dataset{
		Schema: DatasetSchema, FrozenAt: "test",
		Cases: []Case{{ID: "mix-1", Split: "holdout", Group: "mixed-unknown", Reading: "ぴかぴか", Accept: []string{"ぴかぴか"}}},
	}
	rt := syntheticRuntime(t, 1)
	results := Evaluate(ds, rt, 5)
	r := results[0]
	if r.DecoderTop1Hit || r.DecoderTop5Hit {
		t.Fatalf("decoder unexpectedly matched kana guard: %+v", r)
	}
	if r.VisibleTop1Hit || !r.VisibleTop5Hit {
		t.Fatalf("visible guard not in top5: %+v", r)
	}
	if !r.Top1Unlisted || !r.VisibleHasSynthesized {
		t.Fatalf("fallback flags = unlisted:%v synthesized:%v", r.Top1Unlisted, r.VisibleHasSynthesized)
	}
	if len(r.VisibleTop5) < 2 || r.VisibleTop5[1] != "ぴかぴか" {
		t.Fatalf("visible top5 = %v", r.VisibleTop5)
	}
	reasons := failureReasons(r)
	joined := strings.Join(reasons, ",")
	if !strings.Contains(joined, "decoder_top1_miss") || !strings.Contains(joined, "top1_unlisted") {
		t.Fatalf("reasons = %v", reasons)
	}
}

func TestGateThresholds(t *testing.T) {
	makeSummary := func(top1, top5, sentence int) Summary {
		return Summary{Results: []GroupSummary{
			{Group: "core-word", Split: "holdout", Decoder: HitSummary{Total: 200, Top1Hits: top1, Top5Hits: top5}},
			{Group: "common-sentence", Split: "holdout", Decoder: HitSummary{Total: 100, Top1Hits: sentence}},
		}}
	}
	if g := buildGate(makeSummary(180, 190, 70), DefaultGateThresholds); !g.Passed {
		t.Fatalf("exactly-at-threshold gate failed: %+v", g)
	}
	if g := buildGate(makeSummary(179, 190, 70), DefaultGateThresholds); g.Passed {
		t.Fatalf("below top1 threshold passed: %+v", g)
	}
	if g := buildGate(makeSummary(180, 189, 70), DefaultGateThresholds); g.Passed {
		t.Fatalf("below top5 threshold passed: %+v", g)
	}
	if g := buildGate(makeSummary(180, 190, 69), DefaultGateThresholds); g.Passed {
		t.Fatalf("below sentence threshold passed: %+v", g)
	}
	if g := buildGate(Summary{}, DefaultGateThresholds); g.Passed {
		t.Fatalf("empty summary passed gate: %+v", g)
	} else if len(g.Checks) != 3 {
		t.Fatalf("empty summary gate emitted %d checks, want 3 (top1, top5, sentence): %+v", len(g.Checks), g.Checks)
	}
}

func TestParamOverrides(t *testing.T) {
	o, err := ParseParamOverrides(`{"unlisted_fixed":12000,"use_eos":true,"eos_lid":1}`)
	if err != nil {
		t.Fatal(err)
	}
	p := ja.ConverterParams{
		BaseEdgePenalty: 1, RuneLengthPenalty: 2, UnlistedFixed: 15000, UnlistedPerRune: 500,
		ConnUnlistedCost: 5000, ConnScale: 1, MaxSegmentRunes: 24, MaxFallbackRunes: 32,
		MaxCandidates: 32, BOSRid: 0, UseEOS: false, EOSLid: 0,
	}
	o.Apply(&p)
	if p.UnlistedFixed != 12000 || !p.UseEOS || p.EOSLid != 1 || p.ConnUnlistedCost != 5000 {
		t.Fatalf("applied params = %+v", p)
	}
	if err := ValidateEffectiveParams(p, 2, 2); err != nil {
		t.Fatalf("valid params rejected: %v", err)
	}
	bad := p
	bad.ConnUnlistedCost = -1
	if err := ValidateEffectiveParams(bad, 2, 2); err == nil {
		t.Fatal("negative unknown cost accepted")
	}
	bad = p
	bad.BOSRid = 2
	if err := ValidateEffectiveParams(bad, 2, 2); err == nil {
		t.Fatal("out-of-range BOS accepted")
	}
	if _, err := ParseParamOverrides(`{"unknown_field":1}`); err == nil {
		t.Fatal("unknown override field accepted")
	}
}

func TestQualityGateProbe(t *testing.T) {
	dir := os.Getenv("SORA_JA_QUALITY_PACK_DIR")
	if dir == "" {
		dir = os.Getenv("SORA_JA_PACK_DIR")
	}
	if dir == "" {
		t.Skip("SORA_JA_QUALITY_PACK_DIR/SORA_JA_PACK_DIR not set")
	}
	ds, sha, err := DefaultDataset()
	if err != nil {
		t.Fatal(err)
	}
	res, err := LoadResources(dir)
	if err != nil {
		t.Fatalf("LoadResources: %v", err)
	}
	report, err := EvaluatePackage(ds, sha, res, ParamOverrides{}, 32, DefaultGateThresholds)
	if err != nil {
		t.Fatalf("EvaluatePackage: %v", err)
	}
	t.Logf("%s", report.Text())
	if os.Getenv("SORA_JA_QUALITY_ENFORCE") == "1" && !report.Gate.Passed {
		t.Fatalf("holdout quality gate not met")
	}
}

func TestBuildSummaryZeroPredictedBoundariesNoNaN(t *testing.T) {
	// When all boundary-annotated cases predict zero boundaries (TP=0, FP=0, FN>0),
	// Precision must be 0 rather than NaN so JSON serialization succeeds.
	results := []CaseResult{
		{
			Case:              Case{ID: "c1", Group: "common-sentence", Split: "holdout", Reading: "にほんご"},
			BoundaryAnnotated: true,
			BoundaryTP:        0,
			BoundaryFP:        0,
			BoundaryFN:        2,
		},
	}
	sum := BuildSummary(&Dataset{}, results)
	if len(sum.Results) != 1 {
		t.Fatalf("results = %d, want 1", len(sum.Results))
	}
	b := sum.Results[0].Boundary
	if math.IsNaN(b.Precision) || math.IsNaN(b.Recall) || math.IsNaN(b.F1) {
		t.Fatalf("boundary metrics contain NaN: %+v", b)
	}
	if _, err := json.Marshal(sum); err != nil {
		t.Fatalf("json.Marshal(summary) failed: %v", err)
	}
}

func TestBuildSummaryUniqueReadingsDeduplicates(t *testing.T) {
	results := []CaseResult{
		{Case: Case{ID: "1", Group: "core-word", Split: "dev", Reading: "にほん"}},
		{Case: Case{ID: "2", Group: "core-word", Split: "holdout", Reading: "にほん"}},
		{Case: Case{ID: "3", Group: "core-word", Split: "holdout", Reading: "ほん"}},
	}
	sum := BuildSummary(&Dataset{}, results)
	if sum.TotalCases != 3 || sum.UniqueReadings != 2 {
		t.Fatalf("TotalCases=%d UniqueReadings=%d, want 3 / 2", sum.TotalCases, sum.UniqueReadings)
	}
}

package jaquality

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"text/tabwriter"
	"unicode/utf8"

	"github.com/kasuganosora/ime/core/conn"
	"github.com/kasuganosora/ime/core/ja"
	"github.com/kasuganosora/ime/core/jadict"
	"github.com/kasuganosora/ime/core/japanese"
)

const ReportSchema = "sora-ja-quality-report-v1"

// GateThresholds are the initial release gates from plan section 11.4.
type GateThresholds struct {
	CoreWordTop1      float64 `json:"core_word_top1"`
	CoreWordTop5      float64 `json:"core_word_top5"`
	SentenceExactTop1 float64 `json:"sentence_exact_top1"`
}

// DefaultGateThresholds must not be lowered after inspecting holdout results.
var DefaultGateThresholds = GateThresholds{
	CoreWordTop1:      0.90,
	CoreWordTop5:      0.95,
	SentenceExactTop1: 0.70,
}

// ParamOverrides replaces individual decoder fields while evaluating a pack.
// The manifest is never modified; reports show effective and manifest params.
type ParamOverrides struct {
	BaseEdgePenalty           *int64 `json:"base_edge_penalty,omitempty"`
	RuneLengthPenalty         *int64 `json:"rune_length_penalty,omitempty"`
	UnlistedFixed             *int64 `json:"unlisted_fixed,omitempty"`
	UnlistedPerRune           *int64 `json:"unlisted_per_rune,omitempty"`
	ConnUnlistedCost          *int64 `json:"conn_unlisted_cost,omitempty"`
	ConnScale                 *int64 `json:"conn_scale,omitempty"`
	SpellingCorrectionPenalty *int64 `json:"spelling_correction_penalty,omitempty"`
	UseUnlistedProxyClass     *bool  `json:"use_unlisted_proxy_class,omitempty"`
	UnlistedProxyClass        *int   `json:"unlisted_proxy_class,omitempty"`
	MaxSegmentRunes           *int   `json:"max_segment_runes,omitempty"`
	MaxFallbackRunes          *int   `json:"max_fallback_runes,omitempty"`
	MaxCandidates             *int   `json:"max_candidates,omitempty"`
	BOSRid                    *int   `json:"bos_rid,omitempty"`
	UseEOS                    *bool  `json:"use_eos,omitempty"`
	EOSLid                    *int   `json:"eos_lid,omitempty"`
}

// ParseParamOverrides parses a JSON object containing only known overrides.
func ParseParamOverrides(raw string) (ParamOverrides, error) {
	var o ParamOverrides
	if strings.TrimSpace(raw) == "" {
		return o, nil
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&o); err != nil {
		return o, fmt.Errorf("params override: %w", err)
	}
	return o, nil
}

// Apply writes the non-nil overrides into p.
func (o ParamOverrides) Apply(p *ja.ConverterParams) {
	if p == nil {
		return
	}
	if o.BaseEdgePenalty != nil {
		p.BaseEdgePenalty = *o.BaseEdgePenalty
	}
	if o.RuneLengthPenalty != nil {
		p.RuneLengthPenalty = *o.RuneLengthPenalty
	}
	if o.UnlistedFixed != nil {
		p.UnlistedFixed = *o.UnlistedFixed
	}
	if o.UnlistedPerRune != nil {
		p.UnlistedPerRune = *o.UnlistedPerRune
	}
	if o.ConnUnlistedCost != nil {
		p.ConnUnlistedCost = *o.ConnUnlistedCost
	}
	if o.ConnScale != nil {
		p.ConnScale = *o.ConnScale
	}
	if o.SpellingCorrectionPenalty != nil {
		p.SpellingCorrectionPenalty = *o.SpellingCorrectionPenalty
	}
	if o.UseUnlistedProxyClass != nil {
		p.UseUnlistedProxyClass = *o.UseUnlistedProxyClass
	}
	if o.UnlistedProxyClass != nil {
		p.UnlistedProxyClass = *o.UnlistedProxyClass
	}
	if o.MaxSegmentRunes != nil {
		p.MaxSegmentRunes = *o.MaxSegmentRunes
	}
	if o.MaxFallbackRunes != nil {
		p.MaxFallbackRunes = *o.MaxFallbackRunes
	}
	if o.MaxCandidates != nil {
		p.MaxCandidates = *o.MaxCandidates
	}
	if o.BOSRid != nil {
		p.BOSRid = *o.BOSRid
	}
	if o.UseEOS != nil {
		p.UseEOS = *o.UseEOS
	}
	if o.EOSLid != nil {
		p.EOSLid = *o.EOSLid
	}
}

// ValidateEffectiveParams rejects nonsensical evaluation parameters that
// Converter would otherwise normalize silently.
func ValidateEffectiveParams(p ja.ConverterParams, rows, cols int) error {
	if p.MaxSegmentRunes <= 0 || p.MaxSegmentRunes > 256 {
		return fmt.Errorf("max_segment_runes %d outside 1..256", p.MaxSegmentRunes)
	}
	if p.MaxFallbackRunes <= 0 || p.MaxFallbackRunes > 256 {
		return fmt.Errorf("max_fallback_runes %d outside 1..256", p.MaxFallbackRunes)
	}
	if p.MaxCandidates <= 0 || p.MaxCandidates > 256 {
		return fmt.Errorf("max_candidates %d outside 1..256", p.MaxCandidates)
	}
	if p.ConnScale < 0 {
		return fmt.Errorf("conn_scale %d must not be negative", p.ConnScale)
	}
	if p.UnlistedFixed < 0 || p.UnlistedPerRune < 0 || p.ConnUnlistedCost < 0 {
		return fmt.Errorf("unknown/fallback costs must not be negative")
	}
	if p.BOSRid < 0 || p.BOSRid >= rows {
		return fmt.Errorf("bos_rid %d outside matrix rows %d", p.BOSRid, rows)
	}
	if p.EOSLid < 0 || p.EOSLid >= cols {
		return fmt.Errorf("eos_lid %d outside matrix columns %d", p.EOSLid, cols)
	}
	if p.UseUnlistedProxyClass && (p.UnlistedProxyClass < 0 || p.UnlistedProxyClass >= rows || p.UnlistedProxyClass >= cols) {
		return fmt.Errorf("unlisted_proxy_class %d outside matrix %dx%d", p.UnlistedProxyClass, rows, cols)
	}
	return nil
}

// Resources holds a verified pack loaded once for one or more conversions.
type Resources struct {
	manifest       *ja.PackManifest
	manifestSHA256 string
	dictionary     *jadict.Dict
	matrix         *conn.Matrix
	lexicon        *ja.DictLexicon
}

// PackInfo is the reproducible pack metadata recorded in a quality report.
type PackInfo struct {
	PackID         string         `json:"pack_id"`
	Variant        string         `json:"variant,omitempty"`
	BuilderVersion string         `json:"builder_version"`
	ManifestSHA256 string         `json:"manifest_sha256"`
	Files          []ja.PackFile  `json:"files"`
	BuildStats     map[string]any `json:"build_stats,omitempty"`
}

// LoadResources verifies a compiled pack and loads its dictionary/matrix.
func LoadResources(dir string) (*Resources, error) {
	manifestPath := filepath.Join(dir, "manifest.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, err
	}
	m, err := ja.ReadManifest(manifestPath)
	if err != nil {
		return nil, err
	}
	if err := m.VerifyFiles(dir); err != nil {
		return nil, err
	}
	if m.Encoding.JadictVersion != jadict.Version || m.Encoding.ConnVersion != conn.Version {
		return nil, fmt.Errorf("unsupported package encoding %+v", m.Encoding)
	}
	var d *jadict.Dict
	var mat *conn.Matrix
	keep := false
	defer func() {
		if !keep {
			if mat != nil {
				_ = mat.Close()
			}
			if d != nil {
				_ = d.Close()
			}
		}
	}()
	d, err = jadict.LoadWithOptions(filepath.Join(dir, "system.jadict"), jadict.Options{
		WordCostOffset: m.Costs.WordOffset,
	})
	if err != nil {
		return nil, fmt.Errorf("load system.jadict: %w", err)
	}
	ds := d.Stats()
	mat, err = conn.LoadWithOptions(filepath.Join(dir, "conn.bin"), conn.Options{
		ConnOffset: m.Costs.ConnOffset,
		ConnScale:  m.Costs.ConnScale,
	})
	if err != nil {
		return nil, fmt.Errorf("load conn.bin: %w", err)
	}
	rows, cols := mat.Size()
	if rows != m.Connection.Rows || cols != m.Connection.Cols {
		return nil, fmt.Errorf("matrix dimensions %dx%d != manifest %dx%d", rows, cols, m.Connection.Rows, m.Connection.Cols)
	}
	if ds.MaxLid < 0 || ds.MaxLid >= cols || ds.MaxRid < 0 || ds.MaxRid >= rows {
		return nil, fmt.Errorf("dictionary class ids (%d,%d) outside matrix %dx%d", ds.MaxLid, ds.MaxRid, rows, cols)
	}
	lex, err := ja.NewDictLexicon(d)
	if err != nil {
		return nil, err
	}
	keep = true
	return &Resources{
		manifest: m, manifestSHA256: sha256Hex(raw), dictionary: d, matrix: mat, lexicon: lex,
	}, nil
}

// Close releases underlying dictionary and matrix memory mappings.
func (r *Resources) Close() error {
	if r == nil {
		return nil
	}
	var firstErr error
	if r.matrix != nil {
		if err := r.matrix.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if r.dictionary != nil {
		if err := r.dictionary.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// BaseParams returns the unmodified converter parameters from the manifest.
func (r *Resources) BaseParams() ja.ConverterParams {
	if r == nil || r.manifest == nil {
		return ja.ConverterParams{}
	}
	return r.manifest.ConverterParams()
}

// NewRuntime builds a fresh read-only runtime with optional overrides.
func (r *Resources) NewRuntime(overrides ParamOverrides) (*japanese.Runtime, ja.ConverterParams, error) {
	if r == nil || r.manifest == nil || r.lexicon == nil || r.matrix == nil {
		return nil, ja.ConverterParams{}, fmt.Errorf("quality resources not loaded")
	}
	p := r.manifest.ConverterParams()
	overrides.Apply(&p)
	if err := ValidateEffectiveParams(p, r.manifest.Connection.Rows, r.manifest.Connection.Cols); err != nil {
		return nil, p, err
	}
	conv, err := ja.NewConverter(r.lexicon, r.matrix, p)
	if err != nil {
		return nil, p, err
	}
	rt, err := japanese.NewRuntimeWithPackID(conv, r.manifest.PackID)
	if err != nil {
		return nil, p, err
	}
	return rt, p, nil
}

// Info returns the pack metadata used in reports.
func (r *Resources) Info() PackInfo {
	if r == nil || r.manifest == nil {
		return PackInfo{}
	}
	files := append([]ja.PackFile(nil), r.manifest.Files...)
	return PackInfo{
		PackID:         r.manifest.PackID,
		Variant:        r.manifest.Variant,
		BuilderVersion: r.manifest.BuilderVersion,
		ManifestSHA256: r.manifestSHA256,
		Files:          files,
		BuildStats:     r.manifest.BuildStats,
	}
}

// CaseResult stores the observation for one frozen case.
type CaseResult struct {
	Case                  Case
	DecoderTop1           string
	DecoderTop5           []string
	DecoderTop1Segments   []string
	VisibleTop1           string
	VisibleTop5           []string
	DecoderTop1Hit        bool
	DecoderTop5Hit        bool
	VisibleTop1Hit        bool
	VisibleTop5Hit        bool
	NoCandidates          bool
	Top1Unlisted          bool
	VisibleHasSynthesized bool
	BoundaryAnnotated     bool
	BoundaryTP            int
	BoundaryFP            int
	BoundaryFN            int
	BoundaryF1            float64
}

// Evaluate runs every case through the decoder and the visible candidate
// budget. hit means any accepted surface is the top-1 or within the top-5;
// for common sentences the top-1 hit is the exact-match rate.
func Evaluate(ds *Dataset, rt *japanese.Runtime, visibleMax int) []CaseResult {
	if ds == nil || rt == nil {
		return nil
	}
	if visibleMax <= 0 {
		visibleMax = japanese.MaxCandidateLimit
	}
	out := make([]CaseResult, len(ds.Cases))
	workers := runtime.GOMAXPROCS(0)
	if workers > len(ds.Cases) {
		workers = len(ds.Cases)
	}
	if workers <= 0 {
		workers = 1
	}
	jobs := make(chan int)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				out[idx] = evaluateCase(ds.Cases[idx], rt, visibleMax)
			}
		}()
	}
	for i := range ds.Cases {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return out
}

// evaluateCase is independent and safe to run concurrently: Converter.Convert
// and Runtime.VisibleCandidates are read-only, and results are written by
// index so report order remains the fixed dataset order.
func evaluateCase(c Case, rt *japanese.Runtime, visibleMax int) CaseResult {
	decoded := rt.Convert(c.Reading)
	visible := rt.VisibleCandidates(c.Reading, visibleMax)
	r := CaseResult{
		Case:         c,
		DecoderTop1:  firstCandidateSurface(decoded),
		DecoderTop5:  topCandidateSurfaces(decoded, 5),
		VisibleTop1:  firstVisibleSurface(visible),
		VisibleTop5:  topVisibleSurfaces(visible, 5),
		NoCandidates: len(decoded) == 0,
	}
	r.DecoderTop1Hit = containsSurface(c.Accept, r.DecoderTop1)
	r.DecoderTop5Hit = anySurfaceIn(c.Accept, r.DecoderTop5)
	r.VisibleTop1Hit = containsSurface(c.Accept, r.VisibleTop1)
	r.VisibleTop5Hit = anySurfaceIn(c.Accept, r.VisibleTop5)
	if len(decoded) > 0 {
		r.DecoderTop1Segments = make([]string, 0, len(decoded[0].Segments))
		for _, seg := range decoded[0].Segments {
			r.DecoderTop1Segments = append(r.DecoderTop1Segments, seg.Surface)
			if seg.Unlisted {
				r.Top1Unlisted = true
			}
		}
	}
	for _, candidate := range visible {
		if !candidate.HasCost {
			r.VisibleHasSynthesized = true
		}
	}
	if len(c.Boundaries) > 0 {
		r.BoundaryAnnotated = true
		predicted := []int(nil)
		if len(decoded) > 0 {
			predicted = boundaryOffsets(decoded[0].Segments)
		}
		r.BoundaryTP, r.BoundaryFP, r.BoundaryFN = boundaryCounts(c.Boundaries, predicted)
		r.BoundaryF1 = f1(r.BoundaryTP, r.BoundaryFP, r.BoundaryFN)
	}
	return r
}

func firstCandidateSurface(cands []ja.Candidate) string {
	if len(cands) == 0 {
		return ""
	}
	return cands[0].Surface
}

func topCandidateSurfaces(cands []ja.Candidate, n int) []string {
	if n > len(cands) {
		n = len(cands)
	}
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, cands[i].Surface)
	}
	return out
}

func firstVisibleSurface(cands []japanese.JapaneseCandidate) string {
	if len(cands) == 0 {
		return ""
	}
	return cands[0].Surface
}

func topVisibleSurfaces(cands []japanese.JapaneseCandidate, n int) []string {
	if n > len(cands) {
		n = len(cands)
	}
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, cands[i].Surface)
	}
	return out
}

func containsSurface(accept []string, surface string) bool {
	if surface == "" {
		return false
	}
	for _, a := range accept {
		if a == surface {
			return true
		}
	}
	return false
}

func anySurfaceIn(accept, surfaces []string) bool {
	for _, surface := range surfaces {
		if containsSurface(accept, surface) {
			return true
		}
	}
	return false
}

func boundaryOffsets(segments []ja.Segment) []int {
	if len(segments) < 2 {
		return nil
	}
	out := make([]int, 0, len(segments)-1)
	cumulative := 0
	for _, seg := range segments[:len(segments)-1] {
		cumulative += utf8.RuneCountInString(seg.Reading)
		out = append(out, cumulative)
	}
	return out
}

func boundaryCounts(reference, predicted []int) (tp, fp, fn int) {
	ref := make(map[int]bool, len(reference))
	for _, b := range reference {
		ref[b] = true
	}
	pred := make(map[int]bool, len(predicted))
	for _, b := range predicted {
		pred[b] = true
	}
	for b := range pred {
		if ref[b] {
			tp++
		} else {
			fp++
		}
	}
	for b := range ref {
		if !pred[b] {
			fn++
		}
	}
	return tp, fp, fn
}

func f1(tp, fp, fn int) float64 {
	denom := 2*tp + fp + fn
	if denom == 0 {
		return 0
	}
	return float64(2*tp) / float64(denom)
}

// HitSummary counts accepted-surface hits for one group/split.
type HitSummary struct {
	Total    int     `json:"total"`
	Top1Hits int     `json:"top1_hits"`
	Top5Hits int     `json:"top5_hits"`
	Top1Rate float64 `json:"top1_rate"`
	Top5Rate float64 `json:"top5_rate"`
}

// BoundarySummary is micro-averaged over annotated cases.
type BoundarySummary struct {
	Annotated int     `json:"annotated"`
	TP        int     `json:"tp"`
	FP        int     `json:"fp"`
	FN        int     `json:"fn"`
	Precision float64 `json:"precision"`
	Recall    float64 `json:"recall"`
	F1        float64 `json:"f1"`
}

// GroupSummary is one row of the report.
type GroupSummary struct {
	Group        string          `json:"group"`
	Split        string          `json:"split"`
	Total        int             `json:"total"`
	NoCandidates int             `json:"no_candidates"`
	Top1Unlisted int             `json:"top1_unlisted"`
	Decoder      HitSummary      `json:"decoder"`
	Visible      HitSummary      `json:"visible"`
	Boundary     BoundarySummary `json:"boundary"`
}

// Summary is the deterministic aggregation of all case results.
type Summary struct {
	TotalCases     int            `json:"total_cases"`
	UniqueReadings int            `json:"unique_readings"`
	Results        []GroupSummary `json:"results"`
}

// ParamReport is the JSON view of effective decoder parameters.
type ParamReport struct {
	BaseEdgePenalty   int64 `json:"base_edge_penalty"`
	RuneLengthPenalty int64 `json:"rune_length_penalty"`
	UnlistedFixed     int64 `json:"unlisted_fixed"`
	UnlistedPerRune   int64 `json:"unlisted_per_rune"`
	ConnUnlistedCost  int64 `json:"conn_unlisted_cost"`
	ConnScale         int64 `json:"conn_scale"`
	MaxSegmentRunes   int   `json:"max_segment_runes"`
	MaxFallbackRunes  int   `json:"max_fallback_runes"`
	MaxCandidates     int   `json:"max_candidates"`
	BOSRid            int   `json:"bos_rid"`
	UseEOS            bool  `json:"use_eos"`
	EOSLid            int   `json:"eos_lid"`
}

func paramReport(p ja.ConverterParams) ParamReport {
	return ParamReport{
		BaseEdgePenalty: p.BaseEdgePenalty, RuneLengthPenalty: p.RuneLengthPenalty,
		UnlistedFixed: p.UnlistedFixed, UnlistedPerRune: p.UnlistedPerRune,
		ConnUnlistedCost: p.ConnUnlistedCost, ConnScale: p.ConnScale,
		MaxSegmentRunes: p.MaxSegmentRunes, MaxFallbackRunes: p.MaxFallbackRunes,
		MaxCandidates: p.MaxCandidates, BOSRid: p.BOSRid,
		UseEOS: p.UseEOS, EOSLid: p.EOSLid,
	}
}

// GateCheck is one threshold comparison.
type GateCheck struct {
	Name     string  `json:"name"`
	Group    string  `json:"group"`
	Split    string  `json:"split"`
	Metric   string  `json:"metric"`
	Hits     int     `json:"hits"`
	Total    int     `json:"total"`
	Observed float64 `json:"observed"`
	Minimum  float64 `json:"minimum"`
	Passed   bool    `json:"passed"`
}

// GateResult records the holdout release-gate decision.
type GateResult struct {
	Passed bool        `json:"passed"`
	Scope  string      `json:"scope"`
	Checks []GateCheck `json:"checks"`
	Note   string      `json:"note"`
}

// Failure records every non-clean case with enough detail to diagnose it.
type Failure struct {
	ID                    string   `json:"id"`
	Split                 string   `json:"split"`
	Group                 string   `json:"group"`
	Reading               string   `json:"reading"`
	Accept                []string `json:"accept"`
	DecoderTop1           string   `json:"decoder_top1"`
	DecoderTop5           []string `json:"decoder_top5"`
	DecoderTop1Segments   []string `json:"decoder_top1_segments,omitempty"`
	VisibleTop1           string   `json:"visible_top1"`
	VisibleTop5           []string `json:"visible_top5"`
	Top1Unlisted          bool     `json:"top1_unlisted"`
	VisibleHasSynthesized bool     `json:"visible_has_synthesized"`
	BoundaryAnnotated     bool     `json:"boundary_annotated"`
	BoundaryF1            float64  `json:"boundary_f1"`
	Reasons               []string `json:"reasons"`
}

// Report is the complete, deterministic quality-gate output.
type Report struct {
	Schema                 string      `json:"schema"`
	DatasetSchema          string      `json:"dataset_schema"`
	DatasetSHA256          string      `json:"dataset_sha256"`
	DatasetFrozenAt        string      `json:"dataset_frozen_at"`
	Pack                   PackInfo    `json:"pack"`
	ManifestCalibrated     bool        `json:"manifest_calibrated"`
	ManifestDecoderParams  ParamReport `json:"manifest_decoder_params"`
	EffectiveDecoderParams ParamReport `json:"effective_decoder_params"`
	VisibleMaxCandidates   int         `json:"visible_max_candidates"`
	Summary                Summary     `json:"summary"`
	Gate                   GateResult  `json:"gate"`
	Failures               []Failure   `json:"failures"`
}

// BuildSummary aggregates case results in fixed group/split order.
func BuildSummary(ds *Dataset, results []CaseResult) Summary {
	type key struct{ group, split string }
	acc := make(map[key]*GroupSummary)
	uniqueReadings := make(map[string]struct{}, len(results))
	for _, r := range results {
		uniqueReadings[r.Case.Reading] = struct{}{}
		k := key{r.Case.Group, r.Case.Split}
		s := acc[k]
		if s == nil {
			s = &GroupSummary{Group: r.Case.Group, Split: r.Case.Split}
			acc[k] = s
		}
		s.Total++
		s.Decoder.Total++
		s.Visible.Total++
		if r.DecoderTop1Hit {
			s.Decoder.Top1Hits++
		}
		if r.DecoderTop5Hit {
			s.Decoder.Top5Hits++
		}
		if r.VisibleTop1Hit {
			s.Visible.Top1Hits++
		}
		if r.VisibleTop5Hit {
			s.Visible.Top5Hits++
		}
		if r.NoCandidates {
			s.NoCandidates++
		}
		if r.Top1Unlisted {
			s.Top1Unlisted++
		}
		if r.BoundaryAnnotated {
			s.Boundary.Annotated++
			s.Boundary.TP += r.BoundaryTP
			s.Boundary.FP += r.BoundaryFP
			s.Boundary.FN += r.BoundaryFN
		}
	}
	out := Summary{TotalCases: len(results), UniqueReadings: len(uniqueReadings)}
	for _, group := range GroupOrder {
		for _, split := range SplitOrder {
			s := acc[key{group, split}]
			if s == nil {
				continue
			}
			s.Decoder.Top1Rate = rate(s.Decoder.Top1Hits, s.Decoder.Total)
			s.Decoder.Top5Rate = rate(s.Decoder.Top5Hits, s.Decoder.Total)
			s.Visible.Top1Rate = rate(s.Visible.Top1Hits, s.Visible.Total)
			s.Visible.Top5Rate = rate(s.Visible.Top5Hits, s.Visible.Total)
			if s.Boundary.TP+s.Boundary.FP > 0 {
				s.Boundary.Precision = float64(s.Boundary.TP) / float64(s.Boundary.TP+s.Boundary.FP)
			}
			if s.Boundary.TP+s.Boundary.FN > 0 {
				s.Boundary.Recall = float64(s.Boundary.TP) / float64(s.Boundary.TP+s.Boundary.FN)
			}
			s.Boundary.F1 = f1(s.Boundary.TP, s.Boundary.FP, s.Boundary.FN)
			out.Results = append(out.Results, *s)
		}
	}
	return out
}

func rate(hits, total int) float64 {
	if total == 0 {
		return 0
	}
	return float64(hits) / float64(total)
}

func findSummary(summary Summary, group, split string) *GroupSummary {
	for i := range summary.Results {
		if summary.Results[i].Group == group && summary.Results[i].Split == split {
			return &summary.Results[i]
		}
	}
	return nil
}

func gateCheck(name, group, split, metric string, hits, total int, minimum float64) GateCheck {
	observed := 0.0
	if total > 0 {
		observed = float64(hits) / float64(total)
	}
	return GateCheck{
		Name: name, Group: group, Split: split, Metric: metric,
		Hits: hits, Total: total, Observed: observed, Minimum: minimum,
		Passed: total > 0 && observed+1e-12 >= minimum,
	}
}

func buildGate(summary Summary, thresholds GateThresholds) GateResult {
	gate := GateResult{
		Scope: "holdout / decoder output",
		Note:  "Visible-list metrics include synthesized whole-reading kana guards and are reported separately; they do not replace the decoder gate.",
	}
	if s := findSummary(summary, "core-word", "holdout"); s == nil {
		gate.Checks = append(gate.Checks,
			gateCheck("core-word-top1", "core-word", "holdout", "top1", 0, 0, thresholds.CoreWordTop1),
			gateCheck("core-word-top5", "core-word", "holdout", "top5", 0, 0, thresholds.CoreWordTop5),
		)
	} else {
		gate.Checks = append(gate.Checks,
			gateCheck("core-word-top1", "core-word", "holdout", "top1", s.Decoder.Top1Hits, s.Decoder.Total, thresholds.CoreWordTop1),
			gateCheck("core-word-top5", "core-word", "holdout", "top5", s.Decoder.Top5Hits, s.Decoder.Total, thresholds.CoreWordTop5),
		)
	}
	if sentence := findSummary(summary, "common-sentence", "holdout"); sentence == nil {
		gate.Checks = append(gate.Checks,
			gateCheck("common-sentence-exact-top1", "common-sentence", "holdout", "exact_match", 0, 0, thresholds.SentenceExactTop1),
		)
	} else {
		gate.Checks = append(gate.Checks,
			gateCheck("common-sentence-exact-top1", "common-sentence", "holdout", "exact_match", sentence.Decoder.Top1Hits, sentence.Decoder.Total, thresholds.SentenceExactTop1),
		)
	}
	gate.Passed = len(gate.Checks) > 0
	for _, c := range gate.Checks {
		if !c.Passed {
			gate.Passed = false
		}
	}
	return gate
}

func failureReasons(r CaseResult) []string {
	var reasons []string
	if r.NoCandidates {
		reasons = append(reasons, "no_candidates")
	}
	if !r.DecoderTop1Hit {
		reasons = append(reasons, "decoder_top1_miss")
	}
	if !r.DecoderTop5Hit {
		reasons = append(reasons, "decoder_top5_miss")
	}
	if !r.VisibleTop1Hit {
		reasons = append(reasons, "visible_top1_miss")
	}
	if !r.VisibleTop5Hit {
		reasons = append(reasons, "visible_top5_miss")
	}
	if r.BoundaryAnnotated && r.BoundaryF1 < 1 {
		reasons = append(reasons, "boundary_mismatch")
	}
	if r.Top1Unlisted {
		reasons = append(reasons, "top1_unlisted")
	}
	return reasons
}

// BuildReport constructs the final report from evaluated results.
func BuildReport(ds *Dataset, datasetSHA string, info PackInfo, manifestCalibrated bool,
	manifestParams, effectiveParams ja.ConverterParams, visibleMax int,
	results []CaseResult, thresholds GateThresholds) *Report {
	report := &Report{
		Schema:                 ReportSchema,
		DatasetSchema:          ds.Schema,
		DatasetSHA256:          datasetSHA,
		DatasetFrozenAt:        ds.FrozenAt,
		Pack:                   info,
		ManifestCalibrated:     manifestCalibrated,
		ManifestDecoderParams:  paramReport(manifestParams),
		EffectiveDecoderParams: paramReport(effectiveParams),
		VisibleMaxCandidates:   visibleMax,
		Summary:                BuildSummary(ds, results),
		Failures:               []Failure{},
	}
	report.Gate = buildGate(report.Summary, thresholds)
	for _, r := range results {
		reasons := failureReasons(r)
		if len(reasons) == 0 {
			continue
		}
		report.Failures = append(report.Failures, Failure{
			ID: r.Case.ID, Split: r.Case.Split, Group: r.Case.Group, Reading: r.Case.Reading,
			Accept: r.Case.Accept, DecoderTop1: r.DecoderTop1, DecoderTop5: r.DecoderTop5,
			DecoderTop1Segments: r.DecoderTop1Segments, VisibleTop1: r.VisibleTop1,
			VisibleTop5: r.VisibleTop5, Top1Unlisted: r.Top1Unlisted,
			VisibleHasSynthesized: r.VisibleHasSynthesized,
			BoundaryAnnotated:     r.BoundaryAnnotated, BoundaryF1: r.BoundaryF1,
			Reasons: reasons,
		})
	}
	return report
}

// EvaluatePackage loads the runtime, evaluates all cases and returns a report.
func EvaluatePackage(ds *Dataset, datasetSHA string, res *Resources, overrides ParamOverrides,
	visibleMax int, thresholds GateThresholds) (*Report, error) {
	if ds == nil || res == nil {
		return nil, fmt.Errorf("quality evaluation needs dataset and resources")
	}
	if visibleMax <= 0 {
		visibleMax = japanese.MaxCandidateLimit
	}
	if thresholds.CoreWordTop1 < 0 || thresholds.CoreWordTop1 > 1 ||
		thresholds.CoreWordTop5 < 0 || thresholds.CoreWordTop5 > 1 ||
		thresholds.SentenceExactTop1 < 0 || thresholds.SentenceExactTop1 > 1 {
		return nil, fmt.Errorf("quality gate thresholds must be within 0..1")
	}
	rt, effective, err := res.NewRuntime(overrides)
	if err != nil {
		return nil, err
	}
	results := Evaluate(ds, rt, visibleMax)
	report := BuildReport(ds, datasetSHA, res.Info(), res.manifest.Decoder.Calibrated,
		res.BaseParams(), effective, visibleMax, results, thresholds)
	return report, nil
}

// Text renders the report for a terminal.
func (r *Report) Text() string {
	if r == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Sora Japanese quality report (%s)\n", r.Schema)
	fmt.Fprintf(&b, "pack=%s manifest_sha256=%s builder=%s manifest_calibrated=%t\n",
		r.Pack.PackID, r.Pack.ManifestSHA256, r.Pack.BuilderVersion, r.ManifestCalibrated)
	fmt.Fprintf(&b, "dataset=%s sha256=%s frozen=%s cases=%d unique_readings=%d\n",
		r.DatasetSchema, r.DatasetSHA256, r.DatasetFrozenAt,
		r.Summary.TotalCases, r.Summary.UniqueReadings)
	p := r.EffectiveDecoderParams
	fmt.Fprintf(&b, "effective params: base_edge=%d rune=%d unlisted_fixed=%d unlisted_per_rune=%d conn_unlisted=%d conn_scale=%d max_seg=%d max_fallback=%d max_candidates=%d bos_rid=%d use_eos=%t eos_lid=%d visible_max=%d\n",
		p.BaseEdgePenalty, p.RuneLengthPenalty, p.UnlistedFixed, p.UnlistedPerRune,
		p.ConnUnlistedCost, p.ConnScale, p.MaxSegmentRunes, p.MaxFallbackRunes,
		p.MaxCandidates, p.BOSRid, p.UseEOS, p.EOSLid, r.VisibleMaxCandidates)
	b.WriteString("\n")
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "group\tsplit\ttotal\tdecoder_top1\tdecoder_top5\tvisible_top1\tvisible_top5\tboundary_f1")
	for _, s := range r.Summary.Results {
		boundary := "-"
		if s.Boundary.Annotated > 0 {
			boundary = fmt.Sprintf("%.3f (n=%d tp=%d fp=%d fn=%d)", s.Boundary.F1,
				s.Boundary.Annotated, s.Boundary.TP, s.Boundary.FP, s.Boundary.FN)
		}
		fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s\n",
			s.Group, s.Split, s.Total,
			hitText(s.Decoder.Top1Hits, s.Decoder.Total, s.Decoder.Top1Rate),
			hitText(s.Decoder.Top5Hits, s.Decoder.Total, s.Decoder.Top5Rate),
			hitText(s.Visible.Top1Hits, s.Visible.Total, s.Visible.Top1Rate),
			hitText(s.Visible.Top5Hits, s.Visible.Total, s.Visible.Top5Rate),
			boundary)
	}
	tw.Flush()
	fmt.Fprintf(&b, "\nGate scope: %s\n", r.Gate.Scope)
	for _, c := range r.Gate.Checks {
		status := "PASS"
		if !c.Passed {
			status = "FAIL"
		}
		fmt.Fprintf(&b, "  %s %-28s %d/%d = %.1f%% (minimum %.1f%%)\n",
			status, c.Name, c.Hits, c.Total, c.Observed*100, c.Minimum*100)
	}
	gateStatus := "FAIL"
	if r.Gate.Passed {
		gateStatus = "PASS"
	}
	fmt.Fprintf(&b, "Gate result: %s. %s\n", gateStatus, r.Gate.Note)
	fmt.Fprintf(&b, "\nFailures: %d\n", len(r.Failures))
	for _, f := range r.Failures {
		top5 := strings.Join(f.DecoderTop5, " | ")
		if top5 == "" {
			top5 = "-"
		}
		fmt.Fprintf(&b, "  %s [%s/%s] %s -> %s (want %s; top5: %s; reasons: %s)\n",
			f.ID, f.Split, f.Group, f.Reading, f.DecoderTop1,
			strings.Join(f.Accept, "/"), top5, strings.Join(f.Reasons, ","))
	}
	return b.String()
}

func hitText(hits, total int, r float64) string {
	return fmt.Sprintf("%d/%d %.1f%%", hits, total, r*100)
}

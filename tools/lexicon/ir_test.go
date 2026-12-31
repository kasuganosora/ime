package lexicon

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func i32(v int32) *int32 { return &v }
func i64(v int64) *int64 { return &v }

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func baseManifest() Manifest {
	return Manifest{
		SchemaVersion:  SchemaVersion,
		PackID:         "test-ja-open",
		LanguageTag:    "ja",
		ProfileVersion: "ja-ir-v1",
		CostDomains:    []string{"azookey.cc.score.v1", "naist.word_cost.v1"},
		Capabilities: map[string]bool{
			"pos_connection": true,
			"fallback":       true,
		},
		Sources: []SourceRef{
			{SourceID: "azookey", Version: "4d418525b090cf49c219819d05a7e3cc2a4346eb", License: "Apache-2.0", Role: "primary"},
			{SourceID: "naist", Version: "0.6.3b-20111013", License: "BSD-3-Clause", Role: "integer-reference"},
		},
	}
}

func sampleEntries() []LexemeRecord {
	return []LexemeRecord{
		{
			LexemeID: "a-1", SourceID: "azookey", SourceEntryID: "louds/000:1", SourceOrder: 1,
			RawReading: "ニホンゴ", Surface: "日本語", Reading: "にほんご",
			ReadingUnits: []string{"に", "ほん", "ご"},
			UnigramCost:  Float32Cost(-1.5634), CostDomain: "azookey.cc.score.v1",
			LeftClass: i32(1), RightClass: i32(2),
			Extensions: map[string]json.RawMessage{
				"ja.kind":                json.RawMessage(`0`),
				"ja.spelling_correction": json.RawMessage(`false`),
				"x-vendor":               json.RawMessage(`"keep-me"`),
			},
		},
		{
			LexemeID: "b-2", SourceID: "naist", SourceEntryID: "row-42", SourceOrder: 7,
			RawReading: "ガッコウ", Surface: "学校", Reading: "がっこう",
			UnigramCost: IntCost(-4381), CostDomain: "naist.word_cost.v1",
			LeftClass: i32(0), RightClass: i32(0),
		},
		{
			LexemeID: "a-2", SourceID: "azookey", SourceEntryID: "louds/000:2", SourceOrder: 2,
			RawReading: "ホン", Surface: "本", Reading: "ほん",
			UnigramCost: Float32Cost(-2.5), CostDomain: "azookey.cc.score.v1",
			LeftClass: i32(0), RightClass: i32(0),
		},
		{
			LexemeID: "b-1", SourceID: "naist", SourceEntryID: "row-7", SourceOrder: 3,
			RawReading: "ホン", Surface: "本", Reading: "ほん",
			UnigramCost: IntCost(-10), CostDomain: "naist.word_cost.v1",
			LeftClass: i32(1), RightClass: i32(1),
		},
	}
}

func TestCostValue(t *testing.T) {
	for _, v := range []int64{math.MinInt64, -1, 0, 1, math.MaxInt64} {
		c := IntCost(v)
		if err := c.Validate(); err != nil {
			t.Fatalf("IntCost(%d) invalid: %v", v, err)
		}
		got, err := c.Int64()
		if err != nil || got != v {
			t.Fatalf("IntCost(%d) round trip = %d,%v", v, got, err)
		}
	}
	for _, v := range []float32{0, -0.0, -1.5634, math.MaxFloat32, math.SmallestNonzeroFloat32} {
		c := Float32Cost(v)
		if err := c.Validate(); err != nil {
			t.Fatalf("Float32Cost(%v) invalid: %v", v, err)
		}
		got, err := c.Float32()
		if err != nil || math.Float32bits(got) != math.Float32bits(v) {
			t.Fatalf("Float32Cost(%v) round trip = %v,%v", v, got, err)
		}
		if _, err := c.Int64(); err == nil {
			t.Fatal("f32 cost returned as i64")
		}
	}
	for _, v := range []float64{0, -0.0, 1.0 / 3.0, math.MaxFloat64} {
		c := Float64Cost(v)
		if err := c.Validate(); err != nil {
			t.Fatalf("Float64Cost(%v) invalid: %v", v, err)
		}
		got, err := c.Float64()
		if err != nil || math.Float64bits(got) != math.Float64bits(v) {
			t.Fatalf("Float64Cost(%v) round trip = %v,%v", v, got, err)
		}
	}
	bad := []CostValue{
		{Kind: "unknown", Value: "1"},
		{Kind: CostI64, Value: ""},
		{Kind: CostI64, Value: "1.0"},
		{Kind: CostI64, Value: "9223372036854775808"},
		{Kind: CostF32Bits, Value: "7fc00000"}, // NaN
		{Kind: CostF32Bits, Value: "7f800000"}, // +Inf
		{Kind: CostF32Bits, Value: "ff800000"}, // -Inf
		{Kind: CostF32Bits, Value: "BFC7F82C"}, // uppercase not canonical
		{Kind: CostF32Bits, Value: "1234"},
		{Kind: CostF64Bits, Value: "7ff8000000000000"},
		{Kind: CostF64Bits, Value: "7ff0000000000000"},
		{Kind: CostF64Bits, Value: "fff0000000000000"},
		{Kind: CostF64Bits, Value: "1234"},
		{},
	}
	for _, v := range bad {
		if err := v.Validate(); err == nil {
			t.Fatalf("bad CostValue %+v accepted", v)
		}
	}
}

func TestSortEntriesCanonicalAndStable(t *testing.T) {
	entries := sampleEntries()
	SortEntries(entries)
	got := make([]string, len(entries))
	for i, e := range entries {
		got[i] = e.LexemeID
	}
	// reading/surface/classes/source_id/source_entry_id order:
	// がっこう/学校 (b-2), にほんご/日本語 (a-1),
	// ほん/本 with left 0 (a-2), then left 1 (b-1).
	want := []string{"b-2", "a-1", "a-2", "b-1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	// Stable behavior for entries that compare equal: original order wins.
	a := LexemeRecord{
		LexemeID: "first", SourceID: "s", SourceEntryID: "1", SourceOrder: 1,
		RawReading: "あ", Surface: "亜", Reading: "あ",
		UnigramCost: IntCost(1), CostDomain: "d",
	}
	b := a
	b.LexemeID = "second"
	b.SourceOrder = 2
	tie := []LexemeRecord{a, b}
	SortEntries(tie)
	if tie[0].LexemeID != "first" || tie[1].LexemeID != "second" {
		t.Fatalf("stable equal entries reordered: %v", []string{tie[0].LexemeID, tie[1].LexemeID})
	}
	// Absent classes sort before present ones.
	c := a
	c.LexemeID = "absent"
	c.LeftClass, c.RightClass = nil, nil
	d := a
	d.LexemeID = "present"
	d.LeftClass, d.RightClass = i32(0), i32(0)
	classes := []LexemeRecord{d, c}
	SortEntries(classes)
	if classes[0].LexemeID != "absent" {
		t.Fatalf("absent class did not sort first: %+v", classes)
	}
}

func createModel(t *testing.T, dir string) ModelRef {
	t.Helper()
	rel := "models/pos.txt"
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	data := []byte("0 BOS/EOS\n1 名詞\n")
	if err := os.WriteFile(full, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return ModelRef{Name: "pos-table", Capability: "pos_connection", Path: rel, Format: "tsv", Namespace: "ja.pos.v1", SHA256: hashOf(data)}
}

func TestWriteReadPackRoundTrip(t *testing.T) {
	dir := t.TempDir()
	pack := &Pack{Manifest: baseManifest(), Entries: sampleEntries()}
	pack.Manifest.Models = []ModelRef{createModel(t, dir)}
	original := append([]LexemeRecord(nil), pack.Entries...)
	if err := WritePack(dir, pack); err != nil {
		t.Fatalf("WritePack: %v", err)
	}
	// The caller's order must not be mutated.
	if !reflect.DeepEqual(pack.Entries, original) {
		t.Fatal("WritePack mutated caller entries")
	}
	entriesBytes, err := os.ReadFile(filepath.Join(dir, EntriesFile))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(entriesBytes, []byte(dir)) {
		t.Fatal("pack contains an absolute build path")
	}
	manifestBytes, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	var rawManifest Manifest
	if err := json.Unmarshal(manifestBytes, &rawManifest); err != nil {
		t.Fatal(err)
	}
	if rawManifest.EntryCount != len(pack.Entries) || rawManifest.EntriesSHA256 != hashOf(entriesBytes) {
		t.Fatalf("manifest count/hash not populated: %+v", rawManifest)
	}
	read, err := ReadPack(dir)
	if err != nil {
		t.Fatalf("ReadPack: %v", err)
	}
	wantEntries := append([]LexemeRecord(nil), sampleEntries()...)
	SortEntries(wantEntries)
	if !reflect.DeepEqual(read.Entries, wantEntries) {
		t.Fatalf("entries mismatch\ngot  %+v\nwant %+v", read.Entries, wantEntries)
	}
	if !reflect.DeepEqual(read.Manifest.Sources, baseManifest().Sources) {
		t.Fatal("source provenance changed")
	}
	if read.Manifest.Models[0].SHA256 != pack.Manifest.Models[0].SHA256 {
		t.Fatal("model ref changed")
	}
	got, err := read.Entries[1].UnigramCost.Float32()
	if err != nil || got != float32(-1.5634) {
		t.Fatalf("f32 source cost not preserved: %v,%v", got, err)
	}
	if string(read.Entries[1].Extensions["x-vendor"]) != `"keep-me"` {
		t.Fatalf("unknown extension lost: %s", read.Entries[1].Extensions["x-vendor"])
	}
}

func TestWritePackIsDeterministic(t *testing.T) {
	dir1, dir2 := t.TempDir(), t.TempDir()
	pack1 := &Pack{Manifest: baseManifest(), Entries: sampleEntries()}
	pack2 := &Pack{Manifest: baseManifest(), Entries: sampleEntries()}
	if err := WritePack(dir1, pack1); err != nil {
		t.Fatal(err)
	}
	if err := WritePack(dir2, pack2); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{EntriesFile, ManifestFile} {
		a, err := os.ReadFile(filepath.Join(dir1, name))
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dir2, name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a, b) {
			t.Fatalf("%s differs between deterministic builds", name)
		}
	}
	// Rewriting the same directory must also be idempotent.
	if err := WritePack(dir1, pack1); err != nil {
		t.Fatal(err)
	}
	again, err := os.ReadFile(filepath.Join(dir1, ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	first, _ := os.ReadFile(filepath.Join(dir2, ManifestFile))
	if !bytes.Equal(again, first) {
		t.Fatal("rewrite changed manifest bytes")
	}
}

func TestReadPackDetectsTampering(t *testing.T) {
	dir := t.TempDir()
	pack := &Pack{Manifest: baseManifest(), Entries: sampleEntries()}
	if err := WritePack(dir, pack); err != nil {
		t.Fatal(err)
	}
	entriesPath := filepath.Join(dir, EntriesFile)
	good, err := os.ReadFile(entriesPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entriesPath, append(append([]byte(nil), good...), []byte(" ")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPack(dir); err == nil {
		t.Fatal("tampered entries accepted")
	}
	if err := os.WriteFile(entriesPath, good, 0o644); err != nil {
		t.Fatal(err)
	}
	// Change only entry_count; the hash still matches, so count validation must
	// catch it (or reading must fail).
	manifestPath := filepath.Join(dir, ManifestFile)
	mb, _ := os.ReadFile(manifestPath)
	var m Manifest
	if err := json.Unmarshal(mb, &m); err != nil {
		t.Fatal(err)
	}
	m.EntryCount++
	mb, _ = json.MarshalIndent(m, "", "  ")
	if err := os.WriteFile(manifestPath, mb, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPack(dir); err == nil {
		t.Fatal("count mismatch accepted")
	}

	// Model hash mismatch.
	dir2 := t.TempDir()
	pack2 := &Pack{Manifest: baseManifest(), Entries: sampleEntries()}
	model := createModel(t, dir2)
	pack2.Manifest.Models = []ModelRef{model}
	if err := WritePack(dir2, pack2); err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(dir2, filepath.FromSlash(model.Path))
	if err := os.WriteFile(full, []byte("tampered model\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPack(dir2); err == nil {
		t.Fatal("model hash mismatch accepted")
	}
	// Missing model file.
	if err := os.Remove(full); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPack(dir2); err == nil {
		t.Fatal("missing model accepted")
	}
	// Truncated malformed line.
	dir3 := t.TempDir()
	pack3 := &Pack{Manifest: baseManifest(), Entries: sampleEntries()}
	if err := WritePack(dir3, pack3); err != nil {
		t.Fatal(err)
	}
	ep := filepath.Join(dir3, EntriesFile)
	eb, _ := os.ReadFile(ep)
	cut := bytes.LastIndexByte(eb, '\n')
	if err := os.WriteFile(ep, eb[:cut], 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPack(dir3); err == nil {
		t.Fatal("truncated entries accepted")
	}
}

func TestManifestAndRecordValidation(t *testing.T) {
	validPack := func() *Pack {
		return &Pack{Manifest: baseManifest(), Entries: sampleEntries()}
	}
	if err := validPack().Validate(); err != nil {
		t.Fatalf("fixture pack invalid: %v", err)
	}
	// Entry validations.
	recordCases := []struct {
		name string
		mut  func(*LexemeRecord)
	}{
		{"empty lexeme id", func(r *LexemeRecord) { r.LexemeID = "" }},
		{"invalid utf8", func(r *LexemeRecord) { r.Surface = string([]byte{0xff}) }},
		{"nul", func(r *LexemeRecord) { r.Reading = "あ\x00い" }},
		{"newline", func(r *LexemeRecord) { r.Surface = "日本\n語" }},
		{"too long", func(r *LexemeRecord) { r.Surface = strings.Repeat("あ", maxTextBytes) }},
		{"empty surface", func(r *LexemeRecord) { r.Surface = "" }},
		{"empty reading", func(r *LexemeRecord) { r.Reading = "" }},
		{"empty raw reading", func(r *LexemeRecord) { r.RawReading = "" }},
		{"missing left class", func(r *LexemeRecord) { r.LeftClass = nil }},
		{"missing right class", func(r *LexemeRecord) { r.RightClass = nil }},
		{"negative class", func(r *LexemeRecord) { r.LeftClass = i32(-1) }},
		{"class too large", func(r *LexemeRecord) { r.RightClass = i32(65536) }},
		{"negative word feature", func(r *LexemeRecord) { r.WordFeatureID = i64(-1) }},
		{"bad cost", func(r *LexemeRecord) { r.UnigramCost = CostValue{Kind: CostF32Bits, Value: "7fc00000"} }},
		{"bad extension json", func(r *LexemeRecord) { r.Extensions = map[string]json.RawMessage{"x": json.RawMessage(`{`)} }},
		{"empty extension key", func(r *LexemeRecord) { r.Extensions = map[string]json.RawMessage{"": json.RawMessage(`1`)} }},
	}
	for _, tc := range recordCases {
		t.Run(tc.name, func(t *testing.T) {
			p := validPack()
			tc.mut(&p.Entries[0])
			if err := p.Validate(); err == nil {
				t.Fatalf("invalid record accepted: %s", tc.name)
			}
		})
	}
	// Pack/manifest validations.
	packCases := []struct {
		name string
		mut  func(*Pack)
	}{
		{"wrong schema", func(p *Pack) { p.Manifest.SchemaVersion = 2 }},
		{"empty pack id", func(p *Pack) { p.Manifest.PackID = "" }},
		{"empty language", func(p *Pack) { p.Manifest.LanguageTag = "" }},
		{"empty profile", func(p *Pack) { p.Manifest.ProfileVersion = "" }},
		{"empty domains", func(p *Pack) { p.Manifest.CostDomains = nil }},
		{"duplicate domain", func(p *Pack) {
			p.Manifest.CostDomains = append(p.Manifest.CostDomains, p.Manifest.CostDomains[0])
		}},
		{"undeclared domain", func(p *Pack) { p.Entries[0].CostDomain = "other" }},
		{"undeclared source", func(p *Pack) { p.Entries[0].SourceID = "other" }},
		{"duplicate lexeme", func(p *Pack) { p.Entries[1].LexemeID = p.Entries[0].LexemeID }},
		{"duplicate source ref", func(p *Pack) {
			p.Manifest.Sources = append(p.Manifest.Sources, p.Manifest.Sources[0])
		}},
		{"undefined source in manifest", func(p *Pack) { p.Manifest.Sources = nil }},
		{"pos capability missing", func(p *Pack) { delete(p.Manifest.Capabilities, "pos_connection") }},
		{"bad source sha", func(p *Pack) { p.Manifest.Sources[0].SHA256 = "xyz" }},
		{"duplicate model", func(p *Pack) {
			model := ModelRef{Name: "pos", Capability: "pos_connection", SHA256: strings.Repeat("0", 64)}
			p.Manifest.Models = []ModelRef{model, model}
		}},
		{"model path escape", func(p *Pack) {
			p.Manifest.Models = []ModelRef{{Name: "pos", Capability: "pos_connection", Path: "../x", SHA256: strings.Repeat("0", 64)}}
		}},
		{"model drive path", func(p *Pack) {
			p.Manifest.Models = []ModelRef{{Name: "pos", Capability: "pos_connection", Path: "C:/x", SHA256: strings.Repeat("0", 64)}}
		}},
		{"model path no sha", func(p *Pack) {
			p.Manifest.Models = []ModelRef{{Name: "pos", Capability: "pos_connection", Path: "models/x"}}
		}},
		{"negative entry count", func(p *Pack) { p.Manifest.EntryCount = -1 }},
		{"bad entries sha", func(p *Pack) { p.Manifest.EntriesSHA256 = "xyz" }},
		{"bad manifest extension", func(p *Pack) {
			p.Manifest.Extensions = map[string]json.RawMessage{"x": json.RawMessage(`[`)}
		}},
	}
	for _, tc := range packCases {
		t.Run(tc.name, func(t *testing.T) {
			p := validPack()
			tc.mut(p)
			if err := p.Validate(); err == nil {
				t.Fatalf("invalid pack accepted: %s", tc.name)
			}
		})
	}
}

func TestWordFeatureRecordKeepsAbsentClasses(t *testing.T) {
	entry := LexemeRecord{
		LexemeID: "zh-1", SourceID: "azookey", SourceEntryID: "1",
		RawReading: "shen", Surface: "深", Reading: "shen",
		ReadingUnits: []string{"shen"},
		UnigramCost:  IntCost(42), CostDomain: "azookey.cc.score.v1",
		WordFeatureID: i64(7),
	}
	if entry.LeftClass != nil || entry.RightClass != nil {
		t.Fatal("fixture unexpectedly has classes")
	}
	pack := &Pack{Manifest: baseManifest(), Entries: []LexemeRecord{entry}}
	if err := pack.Validate(); err != nil {
		t.Fatalf("record with absent classes rejected: %v", err)
	}
}

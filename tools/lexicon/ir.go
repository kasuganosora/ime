// Package lexicon defines the language-neutral offline lexicon IR used by
// Sora's dictionary compilers. It is deliberately independent of the Chinese
// IMCD runtime and the Japanese jadict runtime: records are exchanged as
// deterministic JSONL plus a manifest, and each language profile compiles its
// own runtime format from them.
package lexicon

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	SchemaVersion = 1

	maxIdentifierBytes = 256
	maxTextBytes       = 4096
	maxReadingUnits    = 1024
	maxStorageClassID  = 0xFFFF
)

// CostKind identifies the tagged representation of a source unigram cost.
type CostKind string

const (
	CostI64     CostKind = "i64"
	CostF32Bits CostKind = "f32_bits"
	CostF64Bits CostKind = "f64_bits"
)

// CostValue preserves either an exact signed integer or the exact bits of a
// finite IEEE floating-point score. It never stores a rounded display string.
type CostValue struct {
	Kind  CostKind `json:"kind"`
	Value string   `json:"value"`
}

// IntCost creates an exact integer cost.
func IntCost(v int64) CostValue {
	return CostValue{Kind: CostI64, Value: strconv.FormatInt(v, 10)}
}

// Float32Cost preserves a finite Float32 source score (for azooKey, "larger is
// better") as bits rather than decimal text.
func Float32Cost(v float32) CostValue {
	return CostValue{Kind: CostF32Bits, Value: fmt.Sprintf("%08x", math.Float32bits(v))}
}

// Float64Cost preserves a finite Float64 source score as bits.
func Float64Cost(v float64) CostValue {
	return CostValue{Kind: CostF64Bits, Value: fmt.Sprintf("%016x", math.Float64bits(v))}
}

func canonicalHex(s string, n int) bool {
	if len(s) != n || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// Validate checks the tagged value, including rejecting non-finite floats.
func (v CostValue) Validate() error {
	switch v.Kind {
	case CostI64:
		if _, err := strconv.ParseInt(v.Value, 10, 64); err != nil {
			return fmt.Errorf("i64 cost %q: %w", v.Value, err)
		}
	case CostF32Bits:
		if !canonicalHex(v.Value, 8) {
			return fmt.Errorf("f32_bits cost %q is not 8 lowercase hex digits", v.Value)
		}
		raw, err := strconv.ParseUint(v.Value, 16, 32)
		if err != nil {
			return fmt.Errorf("f32_bits cost %q: %w", v.Value, err)
		}
		f := math.Float32frombits(uint32(raw))
		if math.IsNaN(float64(f)) || math.IsInf(float64(f), 0) {
			return errors.New("f32_bits cost is not finite")
		}
	case CostF64Bits:
		if !canonicalHex(v.Value, 16) {
			return fmt.Errorf("f64_bits cost %q is not 16 lowercase hex digits", v.Value)
		}
		raw, err := strconv.ParseUint(v.Value, 16, 64)
		if err != nil {
			return fmt.Errorf("f64_bits cost %q: %w", v.Value, err)
		}
		f := math.Float64frombits(raw)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return errors.New("f64_bits cost is not finite")
		}
	default:
		return fmt.Errorf("unknown cost kind %q", v.Kind)
	}
	return nil
}

// Int64 returns the exact integer value of an i64 cost.
func (v CostValue) Int64() (int64, error) {
	if v.Kind != CostI64 {
		return 0, fmt.Errorf("cost kind is %q, not i64", v.Kind)
	}
	if err := v.Validate(); err != nil {
		return 0, err
	}
	return strconv.ParseInt(v.Value, 10, 64)
}

// Float32 returns the exact Float32 value of an f32_bits cost.
func (v CostValue) Float32() (float32, error) {
	if v.Kind != CostF32Bits {
		return 0, fmt.Errorf("cost kind is %q, not f32_bits", v.Kind)
	}
	if err := v.Validate(); err != nil {
		return 0, err
	}
	raw, _ := strconv.ParseUint(v.Value, 16, 32)
	return math.Float32frombits(uint32(raw)), nil
}

// Float64 returns the exact Float64 value of an f64_bits cost.
func (v CostValue) Float64() (float64, error) {
	if v.Kind != CostF64Bits {
		return 0, fmt.Errorf("cost kind is %q, not f64_bits", v.Kind)
	}
	if err := v.Validate(); err != nil {
		return 0, err
	}
	raw, _ := strconv.ParseUint(v.Value, 16, 64)
	return math.Float64frombits(raw), nil
}

// SourceRef records where a slice of entries came from, including licensing
// provenance. SHA256, when set, binds a source snapshot or file.
type SourceRef struct {
	SourceID string `json:"source_id"`
	Name     string `json:"name,omitempty"`
	Version  string `json:"version,omitempty"`
	URL      string `json:"url,omitempty"`
	License  string `json:"license,omitempty"`
	Role     string `json:"role,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
}

// ModelRef binds the lexicon to an external model section whose class IDs or
// feature IDs are referenced by records. Path is relative to the IR pack.
type ModelRef struct {
	Name       string `json:"name"`
	Capability string `json:"capability"`
	Path       string `json:"path,omitempty"`
	Format     string `json:"format,omitempty"`
	Namespace  string `json:"class_namespace,omitempty"`
	SHA256     string `json:"sha256,omitempty"`
}

// Manifest describes the version, capabilities, provenance and model
// references of an IR pack. EntryCount and EntriesSHA256 are filled by
// WritePack and checked by ReadPack.
type Manifest struct {
	SchemaVersion  int                        `json:"schema_version"`
	PackID         string                     `json:"pack_id"`
	LanguageTag    string                     `json:"language_tag"`
	ProfileVersion string                     `json:"profile_version"`
	CostDomains    []string                   `json:"cost_domains"`
	Capabilities   map[string]bool            `json:"capabilities,omitempty"`
	Sources        []SourceRef                `json:"sources,omitempty"`
	Models         []ModelRef                 `json:"models,omitempty"`
	Extensions     map[string]json.RawMessage `json:"extensions,omitempty"`
	EntryCount     int                        `json:"entry_count"`
	EntriesSHA256  string                     `json:"entries_sha256"`
}

// LexemeRecord is one entry under one reading. Reading and surface are kept
// separately and multiple records may share either.
type LexemeRecord struct {
	LexemeID      string                     `json:"lexeme_id"`
	SourceID      string                     `json:"source_id"`
	SourceEntryID string                     `json:"source_entry_id"`
	SourceOrder   int64                      `json:"source_order,omitempty"`
	RawReading    string                     `json:"raw_reading"`
	Surface       string                     `json:"surface"`
	Reading       string                     `json:"reading"`
	ReadingUnits  []string                   `json:"reading_units,omitempty"`
	UnigramCost   CostValue                  `json:"unigram_cost"`
	CostDomain    string                     `json:"cost_domain"`
	LeftClass     *int32                     `json:"left_class,omitempty"`
	RightClass    *int32                     `json:"right_class,omitempty"`
	WordFeatureID *int64                     `json:"word_feature_id,omitempty"`
	Extensions    map[string]json.RawMessage `json:"extensions,omitempty"`
}

// Pack is the in-memory IR read from or written to a pack directory.
type Pack struct {
	Manifest Manifest       `json:"manifest"`
	Entries  []LexemeRecord `json:"entries"`
}

func validateToken(s string, max int) error {
	if s == "" {
		return errors.New("empty value")
	}
	if len(s) > max {
		return fmt.Errorf("value length %d exceeds limit %d", len(s), max)
	}
	if !utf8.ValidString(s) {
		return errors.New("invalid UTF-8")
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return fmt.Errorf("control character U+%04X", r)
		}
	}
	return nil
}

func validateIdentifier(field, s string) error {
	if err := validateToken(s, maxIdentifierBytes); err != nil {
		return fmt.Errorf("%s: %w", field, err)
	}
	return nil
}

func validateExtensions(ext map[string]json.RawMessage) error {
	for k, v := range ext {
		if err := validateIdentifier("extension key", k); err != nil {
			return err
		}
		if len(v) == 0 || !json.Valid(v) {
			return fmt.Errorf("extension %q is not valid JSON", k)
		}
	}
	return nil
}

func validRelativePath(p string) bool {
	if p == "" || strings.ContainsAny(p, "\\\x00") || strings.HasPrefix(p, "/") {
		return false
	}
	if strings.Contains(p, ":") { // drive letters / alternate streams
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// Validate checks one record without consulting the pack manifest.
func (r LexemeRecord) Validate() error {
	if err := validateIdentifier("lexeme_id", r.LexemeID); err != nil {
		return err
	}
	if err := validateIdentifier("source_id", r.SourceID); err != nil {
		return err
	}
	if err := validateIdentifier("source_entry_id", r.SourceEntryID); err != nil {
		return err
	}
	for field, s := range map[string]string{
		"raw_reading": r.RawReading,
		"surface":     r.Surface,
		"reading":     r.Reading,
	} {
		if err := validateToken(s, maxTextBytes); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
	}
	if err := validateIdentifier("cost_domain", r.CostDomain); err != nil {
		return err
	}
	if err := r.UnigramCost.Validate(); err != nil {
		return fmt.Errorf("unigram_cost: %w", err)
	}
	if len(r.ReadingUnits) > maxReadingUnits {
		return fmt.Errorf("reading_units length %d exceeds limit", len(r.ReadingUnits))
	}
	for i, unit := range r.ReadingUnits {
		if err := validateToken(unit, maxTextBytes); err != nil {
			return fmt.Errorf("reading_units[%d]: %w", i, err)
		}
	}
	if (r.LeftClass == nil) != (r.RightClass == nil) {
		return errors.New("left_class and right_class must both be present or both be absent")
	}
	if r.LeftClass != nil {
		if *r.LeftClass < 0 || *r.LeftClass > maxStorageClassID || *r.RightClass < 0 || *r.RightClass > maxStorageClassID {
			return errors.New("class id outside u16 range")
		}
	}
	if r.WordFeatureID != nil && *r.WordFeatureID < 0 {
		return errors.New("negative word_feature_id")
	}
	return validateExtensions(r.Extensions)
}

// Validate checks manifest-level invariants.
func (m Manifest) Validate() error {
	if m.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported schema_version %d, want %d", m.SchemaVersion, SchemaVersion)
	}
	if err := validateIdentifier("pack_id", m.PackID); err != nil {
		return err
	}
	if err := validateIdentifier("language_tag", m.LanguageTag); err != nil {
		return err
	}
	if err := validateIdentifier("profile_version", m.ProfileVersion); err != nil {
		return err
	}
	if len(m.CostDomains) == 0 {
		return errors.New("cost_domains is empty")
	}
	seenDomains := make(map[string]bool, len(m.CostDomains))
	for _, d := range m.CostDomains {
		if err := validateIdentifier("cost_domain", d); err != nil {
			return err
		}
		if seenDomains[d] {
			return fmt.Errorf("duplicate cost_domain %q", d)
		}
		seenDomains[d] = true
	}
	for k := range m.Capabilities {
		if err := validateIdentifier("capability", k); err != nil {
			return err
		}
	}
	seenSources := make(map[string]bool, len(m.Sources))
	for _, s := range m.Sources {
		if err := validateIdentifier("source_id", s.SourceID); err != nil {
			return err
		}
		if seenSources[s.SourceID] {
			return fmt.Errorf("duplicate source_id %q", s.SourceID)
		}
		seenSources[s.SourceID] = true
		if s.SHA256 != "" && !canonicalHex(s.SHA256, 64) {
			return fmt.Errorf("source %q has invalid sha256", s.SourceID)
		}
		for field, v := range map[string]string{"name": s.Name, "version": s.Version, "url": s.URL, "license": s.License, "role": s.Role} {
			if v == "" {
				continue
			}
			if len(v) > maxTextBytes || !utf8.ValidString(v) {
				return fmt.Errorf("source %q %s is invalid", s.SourceID, field)
			}
		}
	}
	seenModels := make(map[string]bool, len(m.Models))
	for _, model := range m.Models {
		if err := validateIdentifier("model name", model.Name); err != nil {
			return err
		}
		if err := validateIdentifier("model capability", model.Capability); err != nil {
			return err
		}
		if seenModels[model.Name] {
			return fmt.Errorf("duplicate model name %q", model.Name)
		}
		seenModels[model.Name] = true
		if model.Path != "" && !validRelativePath(model.Path) {
			return fmt.Errorf("model %q has unsafe path %q", model.Name, model.Path)
		}
		if model.Path != "" && !canonicalHex(model.SHA256, 64) {
			return fmt.Errorf("model %q path requires a lowercase sha256", model.Name)
		}
		if model.SHA256 != "" && !canonicalHex(model.SHA256, 64) {
			return fmt.Errorf("model %q has invalid sha256", model.Name)
		}
	}
	if err := validateExtensions(m.Extensions); err != nil {
		return fmt.Errorf("manifest extensions: %w", err)
	}
	if m.EntryCount < 0 {
		return errors.New("negative entry_count")
	}
	if m.EntriesSHA256 != "" && !canonicalHex(m.EntriesSHA256, 64) {
		return errors.New("invalid entries_sha256")
	}
	return nil
}

// Validate checks the manifest, every record, uniqueness, cost-domain use and
// the declared/profile field consistency. Hash/count fields are checked by
// ReadPack against the actual entries file.
func (p *Pack) Validate() error {
	if p == nil {
		return errors.New("nil pack")
	}
	if err := p.Manifest.Validate(); err != nil {
		return fmt.Errorf("manifest: %w", err)
	}
	domains := make(map[string]bool, len(p.Manifest.CostDomains))
	for _, d := range p.Manifest.CostDomains {
		domains[d] = true
	}
	sources := make(map[string]bool, len(p.Manifest.Sources))
	for _, s := range p.Manifest.Sources {
		sources[s.SourceID] = true
	}
	seen := make(map[string]bool, len(p.Entries))
	hasClasses := false
	for i, r := range p.Entries {
		if err := r.Validate(); err != nil {
			return fmt.Errorf("entries[%d]: %w", i, err)
		}
		if seen[r.LexemeID] {
			return fmt.Errorf("duplicate lexeme_id %q", r.LexemeID)
		}
		seen[r.LexemeID] = true
		if !domains[r.CostDomain] {
			return fmt.Errorf("entries[%d]: undeclared cost_domain %q", i, r.CostDomain)
		}
		if !sources[r.SourceID] {
			return fmt.Errorf("entries[%d]: undeclared source_id %q", i, r.SourceID)
		}
		if r.LeftClass != nil || r.RightClass != nil {
			hasClasses = true
		}
	}
	if hasClasses && !p.Manifest.Capabilities["pos_connection"] {
		return errors.New("entries carry connection classes but capability pos_connection is not declared")
	}
	return nil
}

func compareOptionalClass(a, b *int32) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	case *a < *b:
		return -1
	case *a > *b:
		return 1
	default:
		return 0
	}
}

// LessEntry is the canonical IR ordering:
//
//	(reading, surface, left_class, right_class, source_id, source_entry_id)
//
// Absent classes sort before present ones and the first absent class compares
// equal to the next absent class. Sorting callers use SliceStable so records
// that compare equal retain their original source order.
func LessEntry(a, b LexemeRecord) bool {
	if a.Reading != b.Reading {
		return a.Reading < b.Reading
	}
	if a.Surface != b.Surface {
		return a.Surface < b.Surface
	}
	if c := compareOptionalClass(a.LeftClass, b.LeftClass); c != 0 {
		return c < 0
	}
	if c := compareOptionalClass(a.RightClass, b.RightClass); c != 0 {
		return c < 0
	}
	if a.SourceID != b.SourceID {
		return a.SourceID < b.SourceID
	}
	return a.SourceEntryID < b.SourceEntryID
}

// SortEntries orders entries in place with the canonical stable ordering.
func SortEntries(entries []LexemeRecord) {
	sort.SliceStable(entries, func(i, j int) bool {
		return LessEntry(entries[i], entries[j])
	})
}

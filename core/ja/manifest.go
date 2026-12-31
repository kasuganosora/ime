package ja

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/kasuganosora/ime/internal/fileutil"
	"github.com/kasuganosora/ime/internal/safeint"
)

const (
	PackSchemaVersion = 1
	maxManifestSize   = 16 << 20
)

// PackManifest is the mandatory metadata sidecar for a Sora Japanese data
// pack. Its file hashes bind the binary dictionary and connection matrix to
// the cost, class namespace and decoder parameters that interpret them.
type PackManifest struct {
	SchemaVersion  int             `json:"schema_version"`
	PackID         string          `json:"pack_id"`
	Variant        string          `json:"variant,omitempty"`
	LanguageTag    string          `json:"language_tag"`
	ProfileVersion string          `json:"profile_version"`
	BuilderVersion string          `json:"builder_version"`
	Encoding       PackEncoding    `json:"encoding"`
	Connection     PackConnection  `json:"connection"`
	Costs          PackCosts       `json:"costs"`
	Decoder        PackDecoder     `json:"decoder"`
	Sources        []PackSource    `json:"sources"`
	Files          []PackFile      `json:"files"`
	LicenseFiles   []string        `json:"license_files,omitempty"`
	Capabilities   map[string]bool `json:"capabilities"`
	BuildStats     map[string]any  `json:"build_stats,omitempty"`
	Notes          []string        `json:"notes,omitempty"`
}

type PackEncoding struct {
	JadictVersion int `json:"jadict_version"`
	ConnVersion   int `json:"conn_version"`
}

type PackConnection struct {
	Namespace     string `json:"namespace"`
	MappingSHA256 string `json:"mapping_sha256"`
	Rows          int    `json:"rows"`
	Cols          int    `json:"cols"`
	RowIndex      string `json:"row_index"`
	ColIndex      string `json:"col_index"`
	BOSRid        int    `json:"bos_rid"`
	EOSPolicy     string `json:"eos_policy"`
	EOSLid        int    `json:"eos_lid"`
	InvalidCode   int    `json:"invalid_code"`
}

type PackCosts struct {
	Scale           float64 `json:"scale"`
	Rounding        string  `json:"rounding"`
	WordOffset      int64   `json:"word_offset"`
	ConnOffset      int64   `json:"conn_offset"`
	ConnScale       int64   `json:"conn_scale"`
	SourceDirection string  `json:"source_direction"`
}

type PackDecoder struct {
	BaseEdgePenalty   int64 `json:"base_edge_penalty"`
	RuneLengthPenalty int64 `json:"rune_length_penalty"`
	UnlistedFixed     int64 `json:"unlisted_fixed"`
	UnlistedPerRune   int64 `json:"unlisted_per_rune"`
	ConnUnlistedCost  int64 `json:"conn_unlisted_cost"`
	MaxSegmentRunes   int   `json:"max_segment_runes"`
	MaxFallbackRunes  int   `json:"max_fallback_runes"`
	MaxCandidates     int   `json:"max_candidates"`
	BOSRid            int   `json:"bos_rid"`
	UseEOS            bool  `json:"use_eos"`
	EOSLid            int   `json:"eos_lid"`
	Calibrated        bool  `json:"calibrated"`
}

type PackSource struct {
	ID            string `json:"id"`
	Version       string `json:"version"`
	URL           string `json:"url,omitempty"`
	License       string `json:"license"`
	ArchiveSHA256 string `json:"archive_sha256,omitempty"`
	Role          string `json:"role,omitempty"`
}

type PackFile struct {
	Name   string `json:"name"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

func validSHA256(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func validPackFileName(name string) bool {
	if name == "" || strings.ContainsAny(name, "/\\:\x00") || name == "." || name == ".." {
		return false
	}
	return filepath.Base(name) == name
}

// Validate checks the manifest contract. File contents are checked separately
// by VerifyFiles so a caller can load metadata before I/O or after hashing.
func (m *PackManifest) Validate() error {
	if m == nil {
		return errors.New("nil manifest")
	}
	if m.SchemaVersion != PackSchemaVersion {
		return fmt.Errorf("unsupported schema_version %d", m.SchemaVersion)
	}
	if m.PackID == "" || m.LanguageTag != "ja" || m.ProfileVersion == "" || m.BuilderVersion == "" {
		return errors.New("pack_id, language_tag=ja, profile_version and builder_version are required")
	}
	if m.Encoding.JadictVersion != 1 || m.Encoding.ConnVersion != 1 {
		return fmt.Errorf("unsupported encoding versions %+v", m.Encoding)
	}
	c := m.Connection
	if c.Namespace == "" || !validSHA256(c.MappingSHA256) || c.Rows <= 0 || c.Cols <= 0 ||
		c.RowIndex != "prev_rid" || c.ColIndex != "cur_lid" || c.InvalidCode != 30000 {
		return errors.New("connection namespace/dimensions/direction/invalid-code contract invalid")
	}
	if c.BOSRid < 0 || c.BOSRid >= c.Rows || c.EOSLid < 0 || c.EOSLid >= c.Cols {
		return errors.New("BOS/EOS class outside matrix bounds")
	}
	if c.EOSPolicy != "none" && c.EOSPolicy != "explicit" {
		return fmt.Errorf("unsupported eos_policy %q", c.EOSPolicy)
	}
	if c.EOSPolicy == "none" && m.Decoder.UseEOS {
		return errors.New("eos_policy=none conflicts with decoder.use_eos")
	}
	if c.EOSPolicy == "explicit" && !m.Decoder.UseEOS {
		return errors.New("eos_policy=explicit requires decoder.use_eos")
	}
	cost := m.Costs
	if math.IsNaN(cost.Scale) || math.IsInf(cost.Scale, 0) || cost.Scale <= 0 ||
		cost.Rounding == "" || cost.ConnScale <= 0 || cost.SourceDirection == "" {
		return errors.New("cost transform parameters invalid")
	}
	d := m.Decoder
	if d.MaxSegmentRunes <= 0 || d.MaxSegmentRunes > 256 || d.MaxFallbackRunes <= 0 || d.MaxFallbackRunes > 256 ||
		d.MaxCandidates <= 0 || d.MaxCandidates > 256 || d.BOSRid < 0 || d.BOSRid >= c.Rows ||
		d.EOSLid < 0 || d.EOSLid >= c.Cols {
		return errors.New("decoder parameters invalid or outside matrix bounds")
	}
	if d.BOSRid != c.BOSRid || d.EOSLid != c.EOSLid {
		return errors.New("decoder BOS/EOS classes must match connection metadata")
	}
	if len(m.Sources) == 0 {
		return errors.New("sources provenance is required")
	}
	seenSources := make(map[string]bool)
	for _, s := range m.Sources {
		if s.ID == "" || s.Version == "" || s.License == "" || s.ArchiveSHA256 != "" && !validSHA256(s.ArchiveSHA256) {
			return fmt.Errorf("source provenance %q invalid", s.ID)
		}
		if seenSources[s.ID] {
			return fmt.Errorf("duplicate source %q", s.ID)
		}
		seenSources[s.ID] = true
	}
	if len(m.Files) == 0 {
		return errors.New("files list is empty")
	}
	seenFiles := make(map[string]bool)
	hasDict, hasConn := false, false
	for _, f := range m.Files {
		if !validPackFileName(f.Name) || f.Bytes <= 0 || !validSHA256(f.SHA256) {
			return fmt.Errorf("invalid file record %q", f.Name)
		}
		if seenFiles[f.Name] {
			return fmt.Errorf("duplicate file %q", f.Name)
		}
		seenFiles[f.Name] = true
		hasDict = hasDict || f.Name == "system.jadict"
		hasConn = hasConn || f.Name == "conn.bin"
	}
	if !hasDict || !hasConn {
		return errors.New("files must include system.jadict and conn.bin")
	}
	for _, name := range m.LicenseFiles {
		if !validPackFileName(name) || !seenFiles[name] {
			return fmt.Errorf("license file %q is not in files", name)
		}
	}
	for k := range m.Capabilities {
		if k == "" {
			return errors.New("empty capability name")
		}
	}
	if !m.Capabilities["pos_connection"] {
		return errors.New("pos_connection capability must be declared for this pack")
	}
	return nil
}

// ConverterParams projects manifest decoder settings into the public decoder
// parameters. Connection scaling is applied by conn.LoadWithOptions; the
// converter therefore uses ConnScale=1 to consult the already-scaled matrix,
// and scales ConnUnlistedCost by Costs.ConnScale so unlisted boundaries remain
// in the same profile cost domain.
func (m *PackManifest) ConverterParams() ConverterParams {
	if m == nil {
		return ConverterParams{}
	}
	connUnlisted := m.Decoder.ConnUnlistedCost
	if m.Costs.ConnScale > 1 {
		if scaled, ok := safeint.Mul64(connUnlisted, m.Costs.ConnScale); ok {
			connUnlisted = scaled
		}
	}
	return ConverterParams{
		BaseEdgePenalty:   m.Decoder.BaseEdgePenalty,
		RuneLengthPenalty: m.Decoder.RuneLengthPenalty,
		UnlistedFixed:     m.Decoder.UnlistedFixed,
		UnlistedPerRune:   m.Decoder.UnlistedPerRune,
		ConnScale:         1,
		ConnUnlistedCost:  connUnlisted,
		MaxSegmentRunes:   m.Decoder.MaxSegmentRunes,
		MaxFallbackRunes:  m.Decoder.MaxFallbackRunes,
		MaxCandidates:     m.Decoder.MaxCandidates,
		BOSRid:            m.Decoder.BOSRid,
		UseEOS:            m.Decoder.UseEOS,
		EOSLid:            m.Decoder.EOSLid,
	}
}

func fileDigest(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	if !st.Mode().IsRegular() {
		return "", 0, errors.New("not a regular file")
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func fileDigestExpected(path string, expectedBytes int64) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	if !st.Mode().IsRegular() {
		return "", 0, errors.New("not a regular file")
	}
	if st.Size() != expectedBytes {
		return "", st.Size(), fmt.Errorf("size %d != expected %d", st.Size(), expectedBytes)
	}
	h := sha256.New()
	buf := make([]byte, 256*1024)
	n, err := io.CopyBuffer(h, io.LimitReader(f, expectedBytes+1), buf)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// VerifyFiles checks each declared pack file's size and SHA-256 in parallel.
func (m *PackManifest) VerifyFiles(dir string) error {
	if err := m.Validate(); err != nil {
		return err
	}
	if len(m.Files) <= 1 {
		for _, f := range m.Files {
			sha, size, err := fileDigestExpected(filepath.Join(dir, f.Name), f.Bytes)
			if err != nil {
				return fmt.Errorf("pack file %q: %w", f.Name, err)
			}
			if size != f.Bytes || sha != f.SHA256 {
				return fmt.Errorf("pack file %q size/hash mismatch", f.Name)
			}
		}
		return nil
	}
	errs := make([]error, len(m.Files))
	var wg sync.WaitGroup
	wg.Add(len(m.Files))
	for i, f := range m.Files {
		go func(idx int, pf PackFile) {
			defer wg.Done()
			sha, size, err := fileDigestExpected(filepath.Join(dir, pf.Name), pf.Bytes)
			if err != nil {
				errs[idx] = fmt.Errorf("pack file %q: %w", pf.Name, err)
				return
			}
			if size != pf.Bytes || sha != pf.SHA256 {
				errs[idx] = fmt.Errorf("pack file %q size/hash mismatch", pf.Name)
			}
		}(i, f)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// WriteManifest writes a deterministic JSON manifest.
func WriteManifest(path string, m *PackManifest) error {
	if err := m.Validate(); err != nil {
		return err
	}
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		return err
	}
	return fileutil.WriteAtomic(path, []byte(buf.String()), 0o644, 0o755, false)
}

// ReadManifest decodes and validates a manifest without reading the pack
// binaries. Unknown fields and trailing JSON tokens are rejected so a schema
// change needs a version bump instead of silently dropping semantics.
func ReadManifest(path string) (*PackManifest, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("manifest is not a regular file")
	}
	if st.Size() > maxManifestSize {
		return nil, fmt.Errorf("manifest size %d exceeds limit %d", st.Size(), maxManifestSize)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxManifestSize+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxManifestSize {
		return nil, fmt.Errorf("manifest size exceeds limit %d", maxManifestSize)
	}
	var m PackManifest
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, errors.New("manifest contains trailing JSON data")
		}
		return nil, err
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

// SHA256File is a small helper for compiler manifests and diagnostics.
func SHA256File(path string) (string, int64, error) { return fileDigest(path) }

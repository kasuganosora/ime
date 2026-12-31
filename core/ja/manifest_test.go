package ja

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func validTestManifest(dir string) (*PackManifest, error) {
	dictPath := filepath.Join(dir, "system.jadict")
	connPath := filepath.Join(dir, "conn.bin")
	if err := os.WriteFile(dictPath, []byte("dict"), 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(connPath, []byte("conn"), 0o644); err != nil {
		return nil, err
	}
	dSha, dSize, err := SHA256File(dictPath)
	if err != nil {
		return nil, err
	}
	cSha, cSize, err := SHA256File(connPath)
	if err != nil {
		return nil, err
	}
	mapHash := sha256.Sum256([]byte("map"))
	return &PackManifest{
		SchemaVersion:  PackSchemaVersion,
		PackID:         "test-pack",
		LanguageTag:    "ja",
		ProfileVersion: "v1",
		BuilderVersion: "test",
		Encoding:       PackEncoding{JadictVersion: 1, ConnVersion: 1},
		Connection: PackConnection{
			Namespace:     "test",
			MappingSHA256: hex.EncodeToString(mapHash[:]),
			Rows:          4,
			Cols:          4,
			RowIndex:      "prev_rid",
			ColIndex:      "cur_lid",
			BOSRid:        0,
			EOSPolicy:     "none",
			EOSLid:        1,
			InvalidCode:   30000,
		},
		Costs: PackCosts{
			Scale:           500,
			Rounding:        "round_to_even",
			ConnScale:       1,
			SourceDirection: "higher_is_better",
		},
		Decoder: PackDecoder{
			MaxSegmentRunes:  24,
			MaxFallbackRunes: 32,
			MaxCandidates:    32,
			BOSRid:           0,
			UseEOS:           false,
			EOSLid:           1,
		},
		Sources: []PackSource{{ID: "test", Version: "1", License: "MIT"}},
		Files: []PackFile{
			{Name: "system.jadict", Bytes: dSize, SHA256: dSha},
			{Name: "conn.bin", Bytes: cSize, SHA256: cSha},
		},
		Capabilities: map[string]bool{"pos_connection": true},
	}, nil
}

func TestManifestValidationAndSafety(t *testing.T) {
	var nilManifest *PackManifest
	if p := nilManifest.ConverterParams(); p != (ConverterParams{}) {
		t.Fatalf("nil ConverterParams = %+v, want zero", p)
	}

	dir := t.TempDir()
	m, err := validTestManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.VerifyFiles(dir); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}

	// Decoder BOS/EOS must match Connection BOS/EOS.
	badBOS := *m
	badBOS.Decoder.BOSRid = 2
	if err := badBOS.Validate(); err == nil {
		t.Fatal("mismatched BOSRid accepted")
	}
	badEOS := *m
	badEOS.Decoder.EOSLid = 2
	if err := badEOS.Validate(); err == nil {
		t.Fatal("mismatched EOSLid accepted")
	}

	// Trailing JSON tokens must be rejected by ReadManifest.
	manifestPath := filepath.Join(dir, "manifest.json")
	if err := WriteManifest(manifestPath, m); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadManifest(manifestPath); err != nil {
		t.Fatalf("ReadManifest valid: %v", err)
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	trailingPath := filepath.Join(dir, "trailing.json")
	if err := os.WriteFile(trailingPath, append(raw, []byte(`{"extra":1}`)...), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadManifest(trailingPath); err == nil {
		t.Fatal("ReadManifest accepted trailing JSON object")
	}
	if _, err := ReadManifest(dir); err == nil {
		t.Fatal("ReadManifest accepted directory")
	}

	// VerifyFiles rejects a directory disguised as a pack file and size mismatch.
	dirPack := t.TempDir()
	if err := os.Mkdir(filepath.Join(dirPack, "system.jadict"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirPack, "conn.bin"), []byte("conn"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.VerifyFiles(dirPack); err == nil {
		t.Fatal("VerifyFiles accepted non-regular file")
	}
	if err := os.WriteFile(filepath.Join(dir, "system.jadict"), []byte("dict-longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.VerifyFiles(dir); err == nil {
		t.Fatal("VerifyFiles accepted size mismatch")
	}
}

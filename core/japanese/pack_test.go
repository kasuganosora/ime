package japanese

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/kasuganosora/ime/core/conn"
	"github.com/kasuganosora/ime/core/ja"
	"github.com/kasuganosora/ime/core/jadict"
)

func syntheticPackTokens() ([]jadict.Token, []string) {
	return []jadict.Token{
		{Reading: "にほんご", Surface: "日本語", Cost: 10, Lid: 0, Rid: 0, Kind: 0},
		{Reading: "ほん", Surface: "本", Cost: 1, Lid: 0, Rid: 0, Kind: 0},
		{Reading: "がっこう", Surface: "学校", Cost: 2, Lid: 1, Rid: 1, Kind: 0},
	}, []string{"名詞", "動詞"}
}

func writeSyntheticPack(t *testing.T, dir string, tokens []jadict.Token, pos []string, rows, cols int, cells []uint16, manifestRows, manifestCols int) {
	t.Helper()
	if err := jadict.WriteFile(filepath.Join(dir, "system.jadict"), tokens, pos); err != nil {
		t.Fatalf("jadict.WriteFile: %v", err)
	}
	if err := conn.WriteFile(filepath.Join(dir, "conn.bin"), rows, cols, cells, conn.WriteOptions{}); err != nil {
		t.Fatalf("conn.WriteFile: %v", err)
	}
	h := sha256.Sum256([]byte("synthetic.pos.mapping"))
	var files []ja.PackFile
	for _, name := range []string{"system.jadict", "conn.bin"} {
		sha, size, err := ja.SHA256File(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, ja.PackFile{Name: name, Bytes: size, SHA256: sha})
	}
	m := &ja.PackManifest{
		SchemaVersion:  ja.PackSchemaVersion,
		PackID:         "synthetic-test-pack",
		LanguageTag:    "ja",
		ProfileVersion: "synthetic-profile",
		BuilderVersion: "test",
		Encoding:       ja.PackEncoding{JadictVersion: 1, ConnVersion: 1},
		Connection: ja.PackConnection{
			Namespace: "synthetic", MappingSHA256: hex.EncodeToString(h[:]),
			Rows: manifestRows, Cols: manifestCols,
			RowIndex: "prev_rid", ColIndex: "cur_lid",
			BOSRid: 0, EOSPolicy: "none", EOSLid: 0, InvalidCode: 30000,
		},
		Costs: ja.PackCosts{
			Scale: 500, Rounding: "round_to_even", WordOffset: 0, ConnOffset: 0,
			ConnScale: 1, SourceDirection: "higher_is_better",
		},
		Decoder: ja.PackDecoder{
			UnlistedFixed: 100000, UnlistedPerRune: 1000, ConnUnlistedCost: 10000,
			MaxSegmentRunes: 24, MaxFallbackRunes: 32, MaxCandidates: 32,
			BOSRid: 0, UseEOS: false, EOSLid: 0, Calibrated: false,
		},
		Sources: []ja.PackSource{{ID: "synthetic", Version: "test", License: "test-only"}},
		Files:   files,
		Capabilities: map[string]bool{
			"pos_connection": true,
			"fallback":       true,
		},
	}
	if err := ja.WriteManifest(filepath.Join(dir, "manifest.json"), m); err != nil {
		t.Fatalf("WriteManifest: %v", err)
	}
}

func TestLoadRuntimeSyntheticPackAndSession(t *testing.T) {
	dir := t.TempDir()
	tokens, pos := syntheticPackTokens()
	writeSyntheticPack(t, dir, tokens, pos, 2, 2, []uint16{1, 1, 1, 1}, 2, 2)
	rt, err := LoadRuntime(dir)
	if err != nil {
		t.Fatalf("LoadRuntime: %v", err)
	}
	if rt.PackID() != "synthetic-test-pack" {
		t.Fatalf("pack id = %q", rt.PackID())
	}
	if rt.dict == nil || rt.matrix == nil || rt.manifest == nil {
		t.Fatal("runtime did not retain pack resources")
	}
	s, err := NewSession(rt, SessionOptions{MaxCandidates: 20})
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range []byte("nihongo") {
		if r := s.ProcessKey(uint32(ch), false, false); !r.Handled || r.Done {
			t.Fatalf("key %q result = %+v", ch, r)
		}
	}
	snap := s.Snapshot()
	if len(snap.Candidates) == 0 || snap.Candidates[0].Surface != "日本語" ||
		snap.Candidates[0].Reading != "にほんご" || !snap.Candidates[0].HasCost {
		t.Fatalf("synthetic pack candidates = %+v", snap.Candidates)
	}
	for _, required := range []string{"にほんご", "ニホンゴ"} {
		if _, ok := findCandidateJ(snap.Candidates, required); !ok {
			t.Fatalf("missing kana fallback %q in %v", required, candidateSurfacesJ(snap.Candidates))
		}
	}
	if r := s.ProcessKey(' ', false, false); !r.Handled || r.Done {
		t.Fatalf("Space = %+v", r)
	}
	wantDone(t, s.ProcessKey(keyReturn, false, false), "日本語")
}

func TestLoadRuntimeRejectsBadPacks(t *testing.T) {
	if _, err := LoadRuntime(t.TempDir()); err == nil {
		t.Fatal("empty data directory accepted")
	}
	// File tampering is caught before decoding.
	dir := t.TempDir()
	tokens, pos := syntheticPackTokens()
	writeSyntheticPack(t, dir, tokens, pos, 2, 2, []uint16{1, 1, 1, 1}, 2, 2)
	f, err := os.OpenFile(filepath.Join(dir, "system.jadict"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte{0})
	_ = f.Close()
	if _, err := LoadRuntime(dir); err == nil {
		t.Fatal("tampered pack accepted")
	}
	// Declared dimensions must equal the actual matrix.
	dir = t.TempDir()
	writeSyntheticPack(t, dir, tokens, pos, 2, 2, []uint16{1, 1, 1, 1}, 3, 2)
	if _, err := LoadRuntime(dir); err == nil {
		t.Fatal("dimension mismatch accepted")
	}
	// Every actual token lid/rid must be inside the matrix bounds.
	badTokens := []jadict.Token{
		{Reading: "にほんご", Surface: "日本語", Cost: 10, Lid: 1, Rid: 0, Kind: 0},
	}
	dir = t.TempDir()
	writeSyntheticPack(t, dir, badTokens, pos, 1, 1, []uint16{5}, 1, 1)
	if _, err := LoadRuntime(dir); err == nil {
		t.Fatal("out-of-matrix class id accepted")
	}
}

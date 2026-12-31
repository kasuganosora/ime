// Command ja-fixture writes the tiny synthetic Japanese pack used by the C and
// C++ regression tests. It is test data only and is not a quality sample.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/kasuganosora/ime/core/conn"
	"github.com/kasuganosora/ime/core/ja"
	"github.com/kasuganosora/ime/core/jadict"
)

func main() {
	out := flag.String("out", "", "output fixture directory")
	flag.Parse()
	if *out == "" {
		fmt.Fprintln(os.Stderr, "ja-fixture: -out is required")
		os.Exit(2)
	}
	if err := write(*out); err != nil {
		fmt.Fprintln(os.Stderr, "ja-fixture:", err)
		os.Exit(1)
	}
}

func write(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	pos := []string{"名詞", "動詞"}
	tokens := []jadict.Token{
		{Reading: "にほんご", Surface: "日本語", Cost: 10, Lid: 0, Rid: 0, Kind: 0},
		{Reading: "ほん", Surface: "本", Cost: 1, Lid: 0, Rid: 0, Kind: 0},
		{Reading: "がっこう", Surface: "学校", Cost: 2, Lid: 1, Rid: 1, Kind: 0},
	}
	if err := jadict.WriteFile(filepath.Join(dir, "system.jadict"), tokens, pos); err != nil {
		return err
	}
	if err := conn.WriteFile(filepath.Join(dir, "conn.bin"), 2, 2, []uint16{1, 1, 1, 1}, conn.WriteOptions{}); err != nil {
		return err
	}
	var files []ja.PackFile
	for _, name := range []string{"system.jadict", "conn.bin"} {
		sha, size, err := ja.SHA256File(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		files = append(files, ja.PackFile{Name: name, Bytes: size, SHA256: sha})
	}
	h := sha256.Sum256([]byte("synthetic.pos.mapping"))
	m := &ja.PackManifest{
		SchemaVersion:  ja.PackSchemaVersion,
		PackID:         "ja-synthetic-capi-fixture",
		LanguageTag:    "ja",
		ProfileVersion: "synthetic-profile",
		BuilderVersion: "ja-fixture",
		Encoding:       ja.PackEncoding{JadictVersion: 1, ConnVersion: 1},
		Connection: ja.PackConnection{
			Namespace: "synthetic", MappingSHA256: hex.EncodeToString(h[:]),
			Rows: 2, Cols: 2, RowIndex: "prev_rid", ColIndex: "cur_lid",
			BOSRid: 0, EOSPolicy: "none", EOSLid: 0, InvalidCode: 30000,
		},
		Costs: ja.PackCosts{
			Scale: 500, Rounding: "round_to_even", WordOffset: 0, ConnOffset: 0,
			ConnScale: 1, SourceDirection: "higher_is_better",
		},
		Decoder: ja.PackDecoder{
			UnlistedFixed: 100000, UnlistedPerRune: 1000, ConnUnlistedCost: 10000,
			MaxSegmentRunes: 24, MaxFallbackRunes: 32, MaxCandidates: 32,
			BOSRid: 0, UseEOS: false, EOSLid: 0,
		},
		Sources:      []ja.PackSource{{ID: "synthetic", Version: "fixture", License: "test-only"}},
		Files:        files,
		Capabilities: map[string]bool{"pos_connection": true, "fallback": true},
	}
	if err := ja.WriteManifest(filepath.Join(dir, "manifest.json"), m); err != nil {
		return err
	}
	fmt.Printf("wrote synthetic Japanese fixture to %s\n", dir)
	return nil
}

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/transform"

	"github.com/kasuganosora/ime/core/ja"
	"github.com/kasuganosora/ime/core/jadict"
	"github.com/kasuganosora/ime/tools/lexicon"
)

func TestOptimizeTokensDedupAndDerivedKinds(t *testing.T) {
	tokens := []jadict.Token{
		{Reading: "ほん", Surface: "本", Cost: 50, Lid: 0, Rid: 0},
		{Reading: "ほん", Surface: "本", Cost: 10, Lid: 0, Rid: 0},  // duplicate -> keep min cost 10
		{Reading: "ほん", Surface: "ほん", Cost: 20, Lid: 0, Rid: 0}, // -> kind 1
		{Reading: "ほん", Surface: "ホン", Cost: 30, Lid: 0, Rid: 0}, // -> kind 2
	}
	got, st := optimizeTokens(tokens)
	if st.DeduplicatedTokens != 1 || st.KindHiraganaTokens != 1 || st.KindKatakanaTokens != 1 || len(got) != 3 {
		t.Fatalf("optimize stats=%+v got=%+v", st, got)
	}
	// Verify jadict.Build round-trips compressed tokens cleanly.
	data, err := jadict.Build(got, []string{"名詞"})
	if err != nil {
		t.Fatalf("jadict.Build: %v", err)
	}
	p := filepath.Join(t.TempDir(), "opt.jadict")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := jadict.Load(p)
	if err != nil {
		t.Fatalf("jadict.Load: %v", err)
	}
	defer d.Close()
	if d.Stats().ValueCount != 1 {
		t.Fatalf("ValueCount = %d, want 1 (only 本 stored literally)", d.Stats().ValueCount)
	}
	entries := d.Lookup("ほん")
	if len(entries) != 3 || entries[0].Surface != "本" || entries[0].Cost != 10 {
		t.Fatalf("entries = %+v", entries)
	}
}

func TestCompileAzooKeyIRExportAndSupplements(t *testing.T) {
	root, out := writeSyntheticCompileRoot(t)
	irDir := filepath.Join(t.TempDir(), "ir")
	suppTSV := filepath.Join(t.TempDir(), "extra.tsv")
	writeTestFile(t, suppTSV, []byte("# comment\nそら\t宙\t固有名詞\t1200\nあ\tあ\t名詞\t100\nあ\tア\t名詞\t200\n"))

	cfg := syntheticCompileConfig(root, out)
	cfg.irOut = irDir
	cfg.supplements = []string{suppTSV}
	if err := compileAzooKey(cfg, &bytes.Buffer{}); err != nil {
		t.Fatalf("compileAzooKey with IR+supplement: %v", err)
	}

	// Verify exported IR pack validates strictly and preserves azookey_mid.
	irPack, err := lexicon.ReadPack(irDir)
	if err != nil {
		t.Fatalf("lexicon.ReadPack: %v", err)
	}
	if len(irPack.Entries) != 2 {
		t.Fatalf("IR entries = %d, want 2", len(irPack.Entries))
	}
	if _, ok := irPack.Entries[0].Extensions["azookey_mid"]; !ok {
		t.Fatalf("IR entry missing azookey_mid extension: %+v", irPack.Entries[0])
	}

	// Verify compiled jadict includes supplement entry + derived kinds.
	d, err := jadict.Load(filepath.Join(out, "system.jadict"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if got := d.Lookup("そら"); len(got) != 1 || got[0].Surface != "宙" || got[0].Cost != 1200 {
		t.Fatalf("supplement lookup そら = %+v", got)
	}
	m, err := ja.ReadManifest(filepath.Join(out, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Sources) != 2 {
		t.Fatalf("expected 2 provenance sources (base + supplement), got %+v", m.Sources)
	}
}

func encodeEUCJP(t *testing.T, s string) []byte {
	t.Helper()
	b, _, err := transform.Bytes(japanese.EUCJP.NewEncoder(), []byte(s))
	if err != nil {
		t.Fatalf("encode EUC-JP: %v", err)
	}
	return b
}

func TestCompileNaistDynamicOffsetStarSentinelAndSkipGuard(t *testing.T) {
	src := t.TempDir()
	posDef := "0 BOS/EOS,*,*,*,*,*\n1 名詞,一般,*,*,*,*\n"
	writeTestFile(t, filepath.Join(src, "left-id.def"), encodeEUCJP(t, posDef))
	writeTestFile(t, filepath.Join(src, "right-id.def"), encodeEUCJP(t, posDef))
	writeTestFile(t, filepath.Join(src, "matrix.def"), []byte("2 2\n0 0 -120\n0 1 5\n1 0 10\n1 1 -50\n"))
	writeTestFile(t, filepath.Join(src, "COPYING"), []byte("BSD-3-Clause synthetic"))

	// Includes negative word cost (-300), missing-reading sentinel "*", and bad class id "bad".
	csvText := strings.Join([]string{
		"日本,1,1,-300,名詞,固有名詞,地域,国,*,*,日本,ニホン,ニホン,,",
		"星,1,1,100,名詞,一般,*,*,*,*,星,*,*,,",
		"壊,bad,1,100,名詞,一般,*,*,*,*,壊,コワ,コワ,,",
	}, "\n") + "\n"
	writeTestFile(t, filepath.Join(src, "naist-jdic.csv"), encodeEUCJP(t, csvText))

	// Default maxSkipRatio (0.01) must abort because 2/3 rows were skipped!
	outFail := t.TempDir()
	err := compileNaist(config{
		source: "naist", input: src, out: outFail,
		packID: "naist-test", sourceVersion: "v1", scale: 1,
	}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "skip ratio") {
		t.Fatalf("expected skip-ratio guard failure, got %v", err)
	}

	// Explicitly allowing higher skip ratio compiles with dynamic offsets 300 & 120.
	outOK := t.TempDir()
	irOut := filepath.Join(t.TempDir(), "naist-ir")
	if err := compileNaist(config{
		source: "naist", input: src, out: outOK,
		packID: "naist-test", sourceVersion: "v1", scale: 1,
		maxSkipRatio: 0.9, irOut: irOut,
	}, &bytes.Buffer{}); err != nil {
		t.Fatalf("compileNaist: %v", err)
	}
	m, err := ja.ReadManifest(filepath.Join(outOK, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Costs.WordOffset != 300 || m.Costs.ConnOffset != 120 {
		t.Fatalf("dynamic offsets = word:%d conn:%d, want 300/120", m.Costs.WordOffset, m.Costs.ConnOffset)
	}
	if m.BuildStats["skipped_invalid_reading"] != float64(1) || m.BuildStats["skipped_invalid_class"] != float64(1) {
		t.Fatalf("skip stats = %+v, want reading=1 class=1", m.BuildStats)
	}
	// Verify "*" sentinel was NOT compiled into system.jadict!
	d, err := jadict.LoadWithOptions(filepath.Join(outOK, "system.jadict"), jadict.Options{WordCostOffset: m.Costs.WordOffset})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if got := d.Lookup("*"); len(got) != 0 {
		t.Fatalf("NAIST '*' sentinel leaked into dict: %+v", got)
	}
	if got := d.Lookup("にほん"); len(got) != 1 || got[0].Cost != -300 {
		t.Fatalf("lookup にほん = %+v, want cost -300", got)
	}
	// Verify NAIST IR export validates cleanly.
	if _, err := lexicon.ReadPack(irOut); err != nil {
		t.Fatalf("NAIST IR ReadPack: %v", err)
	}
}

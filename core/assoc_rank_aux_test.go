package imecore

import (
	"crypto/sha256"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// A two-outcome rule tie and an auxiliary score for just the second candidate.
func auxFixture(model []byte, next uint32, score uint16) []byte {
	words := []string{"你", "哈", "好"}
	b := []byte("IMCA")
	for _, v := range []uint32{2, 3, 1, 0, 0, 9, imcaFlagUTF8Sorted} {
		b = binary.LittleEndian.AppendUint32(b, v)
	}
	id := 0
	for i := 0; i <= 256; i++ {
		for id < len(words) && int(words[id][0]) < i {
			id++
		}
		b = binary.LittleEndian.AppendUint32(b, uint32(id+1))
	}
	for _, v := range []uint32{0, 0, 3, 6, 9, 0, 0, 1, 1, 1, 0} {
		b = binary.LittleEndian.AppendUint32(b, v)
	}
	b = binary.LittleEndian.AppendUint32(b, next)
	b = binary.LittleEndian.AppendUint16(b, score)
	b = append(b, "你哈好"...)
	h := binary.LittleEndian.AppendUint32([]byte("IMAX"), 1)
	h = binary.LittleEndian.AppendUint32(h, AssocFeatureVersion)
	a, d := sha256.Sum256(model), sha256.Sum256(b)
	h = append(h, a[:]...)
	h = append(h, d[:]...)
	return append(h, b...)
}

func TestAssocRankAuxiliaryBindingAndFallback(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	write := func(file string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("imecore_dict.bin", buildRichIMCDv1Fixture())
	model := assocRankFixture(1)
	binary.LittleEndian.PutUint32(model[imarHeaderSize+2*4:], 0)
	binary.LittleEndian.PutUint32(model[imarHeaderSize+5*4:], math.Float32bits(1))
	write("imecore_assoc_rank.bin", model)
	e := NewEngine(DefaultConfig())
	defer e.Close()
	load := func() {
		t.Helper()
		if _, err := e.LoadDataDir(dir); err != nil {
			t.Fatal(err)
		}
	}
	load()
	before := e.Associate("你")
	if err := e.SetAssocRankMode(AssocRankEnabled); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(before, e.Associate("你")) {
		t.Fatal("missing sidecar must leave feature zero")
	}
	path := "imecore_assoc_aux.bin"
	valid := auxFixture(model, 3, 65535)
	write(path, valid)
	load()
	if st := e.AssocRankStatus(); !st.AuxLoaded || st.AuxDiagnostic != "" {
		t.Fatal(st)
	}
	got := e.Associate("你")
	if len(got) != 2 || got[0].Word != "好" || got[1].Word != "哈" {
		t.Fatal(got)
	}
	samples := e.ExtractAssocSamples("你")
	if samples[0].Features[5] != 0 || samples[1].Features[5] != 1 || samples[1].ModelScore != 1 || samples[1].Features[4] != 0 {
		t.Fatalf("missing edge or layout error %v", samples)
	}
	if err := e.SetAssocRankMode(AssocRankShadow); err != nil || !slices.Equal(before, e.Associate("你")) {
		t.Fatal("shadow changed visible choices")
	}
	if err := e.SetAssocRankMode(AssocRankEnabled); err != nil {
		t.Fatal(err)
	}
	wrongVersion, corrupt := slices.Clone(valid), slices.Clone(valid)
	wrongVersion[8]++
	corrupt[len(corrupt)-1] ^= 1
	for _, bad := range [][]byte{valid[:30], wrongVersion, corrupt, auxFixture(assocRankFixture(-1), 3, 1),
		auxFixture(model, 3, 0), auxFixture(model, 4, 1024)} {
		write(path, bad)
		load()
		if st := e.AssocRankStatus(); st.AuxLoaded || !st.Loaded || st.AuxDiagnostic == "" {
			t.Fatal(st)
		}
		if !slices.Equal(e.Associate("你"), before) {
			t.Fatal("stale sidecar after reload")
		}
	}
	write(path, valid)
	load()
	if err := e.Close(); err != nil || e.AssocRankStatus().AuxLoaded {
		t.Fatal("stale sidecar after close")
	}
}

func TestAssocRankTopPairOnly(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	for name, data := range map[string][]byte{"imecore_dict.bin": buildRichIMCDv1Fixture(), "imecore_assoc_rank.bin": assocRankFixture(-1)} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	e := NewEngine(DefaultConfig())
	defer e.Close()
	if _, err := e.LoadDataDir(dir); err != nil {
		t.Fatal(err)
	}
	base := e.Associate("你")
	two := e.AssociateWithContext("看", "你")
	if err := e.SetAssocRankMode(AssocRankEnabled); err != nil {
		t.Fatal(err)
	}
	e.SetAssocRankTopPairOnly(true)
	if err := e.SetAssocRankBlend(1e6, 75); err != nil {
		t.Fatal(err)
	}
	got := e.Associate("你")
	if len(got) != 2 || got[0].Word != base[1].Word || got[0].Score != base[1].Score+75 || got[1] != base[0] {
		t.Fatalf("runner-up not promoted correctly: %v", got)
	}
	if !slices.Equal(e.AssociateWithContext("看", "你"), two) {
		t.Fatal("changed dual context")
	}
	// Large gaps skip evaluation altogether. Later candidates can never enter the pair.
	sc := &assocScratch{ranked: []assocScored{{word: "哈", score: 800, cost: -800}, {word: "好", score: 725, cost: -725}, {word: "你", score: 723, cost: -723}}}
	orig := slices.Clone(sc.ranked)
	n := e.AssocRankStatus().ScoredRows
	e.mu.RLock()
	e.scoreAssocRows("你", sc, 0, nil)
	e.mu.RUnlock()
	if e.AssocRankStatus().ScoredRows != n || sc.ranked[0].word != orig[0].word {
		t.Fatal("gap at cap changed the pair")
	}
	sc.ranked[1].score = 740
	sc.ranked[1].cost = -740
	e.mu.RLock()
	e.scoreAssocRows("你", sc, 0, nil)
	e.mu.RUnlock()
	if e.AssocRankStatus().ScoredRows != n+2 || sc.ranked[2].score != orig[2].score || sc.ranked[2].word != orig[2].word || sc.ranked[0].word != "好" {
		t.Fatal("pair limit ignored")
	}
}

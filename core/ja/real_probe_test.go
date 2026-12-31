package ja

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/kasuganosora/ime/core/conn"
	"github.com/kasuganosora/ime/core/jadict"
)

// TestAzooKeyPackProbe is opt-in because the public source data is not
// committed. Set SORA_JA_PACK_DIR to a pack produced by cmd/ja-dict-compile.
func TestAzooKeyPackProbe(t *testing.T) {
	dir := os.Getenv("SORA_JA_PACK_DIR")
	if dir == "" {
		t.Skip("SORA_JA_PACK_DIR not set")
	}
	m, err := ReadManifest(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatalf("ReadManifest: %v", err)
	}
	if err := m.VerifyFiles(dir); err != nil {
		t.Fatalf("VerifyFiles: %v", err)
	}
	d, err := jadict.LoadWithOptions(filepath.Join(dir, "system.jadict"), jadict.Options{WordCostOffset: m.Costs.WordOffset})
	if err != nil {
		t.Fatalf("load jadict: %v", err)
	}
	ds := d.Stats()
	if ds.KeyCount == 0 || ds.EntryCount == 0 {
		t.Fatalf("empty dictionary: %+v", ds)
	}
	mat, err := conn.LoadWithOptions(filepath.Join(dir, "conn.bin"), conn.Options{
		ConnOffset: m.Costs.ConnOffset,
		ConnScale:  m.Costs.ConnScale,
	})
	if err != nil {
		t.Fatalf("load conn: %v", err)
	}
	if r, c := mat.Size(); r != m.Connection.Rows || c != m.Connection.Cols {
		t.Fatalf("matrix dimensions %dx%d != manifest %dx%d", r, c, m.Connection.Rows, m.Connection.Cols)
	}
	lex, err := NewDictLexicon(d)
	if err != nil {
		t.Fatal(err)
	}
	p := m.ConverterParams()
	// The probe baseline has no unknown paths, penalties or EOS: it checks the
	// source dictionary/connection score and direction before fallback design.
	p.BaseEdgePenalty = 0
	p.RuneLengthPenalty = 0
	p.UnlistedFixed = 1_000_000_000
	p.UnlistedPerRune = 0
	p.ConnUnlistedCost = 0
	p.ConnScale = 1
	conv, err := NewConverter(lex, mat, p)
	if err != nil {
		t.Fatalf("NewConverter: %v", err)
	}
	cases := []struct {
		reading string
		want    string
	}{
		{"にほんご", "日本語"},
		{"とうきょうと", "東京都"},
		{"がっこう", "学校"},
		{"のみもの", "飲み物"},
		{"きっぷ", "切符"},
		{"わたし", "私"},
		{"こんにちわ", "こんにちは"},
		{"こんにちは", "こんにちは"},
		{"こんばんわ", "こんばんは"},
		{"ほん", "本"},
		{"ありがとう", "ありがとう"},
		{"ぱそこん", "パソコン"},
		{"しんかんせん", "新幹線"},
		{"にほんばし", "日本橋"},
		{"きょうは", "今日は"},
		{"わたしはがくせいです", "私は学生です"},
		{"きょうはいいてんきです", "今日はいい天気です"},
		{"にほんごをべんきょうします", "日本語を勉強します"},
		{"とうきょうにいきます", "東京に行きます"},
	}
	totals := map[string]int64{
		"にほんご":   5438,
		"とうきょうと": 5716,
		"がっこう":   4637,
	}
	wantSegments := map[string][]string{
		"きょうはいいてんきです": {"今日", "はいい", "天気です"},
	}
	for _, tc := range cases {
		got := conv.Convert(tc.reading)
		if len(got) == 0 {
			t.Errorf("%s: no candidates", tc.reading)
			continue
		}
		if err := CheckInvariants(got[0]); err != nil {
			t.Errorf("%s: %v", tc.reading, err)
		}
		if got[0].Surface != tc.want {
			t.Errorf("%s: top = %q cost %d, want %q", tc.reading, got[0].Surface, got[0].Cost, tc.want)
		}
		if wantCost, ok := totals[tc.reading]; ok && got[0].Cost != wantCost {
			t.Errorf("%s: top cost = %d, want probe total %d", tc.reading, got[0].Cost, wantCost)
		}
		if want, ok := wantSegments[tc.reading]; ok {
			gotSegments := make([]string, len(got[0].Segments))
			for i, seg := range got[0].Segments {
				gotSegments[i] = seg.Surface
			}
			if !reflect.DeepEqual(gotSegments, want) {
				t.Errorf("%s: segments = %v, want %v", tc.reading, gotSegments, want)
			}
		}
		t.Logf("%s -> %s cost=%d segments=%d", tc.reading, got[0].Surface, got[0].Cost, len(got[0].Segments))
	}
	// Default manifest parameters must not change the hard gold top-1 choices.
	defaultConv, err := NewConverter(lex, mat, m.ConverterParams())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		got := defaultConv.Convert(tc.reading)
		if len(got) == 0 {
			t.Errorf("default params %s: no candidates", tc.reading)
			continue
		}
		if got[0].Surface != tc.want {
			t.Errorf("default params %s: top = %q cost %d, want %q", tc.reading, got[0].Surface, got[0].Cost, tc.want)
		}
	}
}

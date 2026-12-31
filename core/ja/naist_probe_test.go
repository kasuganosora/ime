package ja

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kasuganosora/ime/core/conn"
	"github.com/kasuganosora/ime/core/jadict"
)

// TestNAISTPackProbe is opt-in because the public source archive is not
// committed. Set SORA_NAIST_PACK_DIR to a pack from cmd/ja-dict-compile
// -source naist.
func TestNAISTPackProbe(t *testing.T) {
	dir := os.Getenv("SORA_NAIST_PACK_DIR")
	if dir == "" {
		t.Skip("SORA_NAIST_PACK_DIR not set")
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
	mat, err := conn.LoadWithOptions(filepath.Join(dir, "conn.bin"), conn.Options{
		ConnOffset: m.Costs.ConnOffset,
		ConnScale:  m.Costs.ConnScale,
	})
	if err != nil {
		t.Fatalf("load conn: %v", err)
	}
	for _, tc := range []struct {
		prev, lid int
		want      int64
	}{
		{0, 0, -126},
		{0, 2, -1052},
		{2, 0, -396},
	} {
		got, ok := mat.Cost(tc.prev, tc.lid)
		if !ok || got != tc.want {
			t.Fatalf("raw matrix[%d][%d] = %d,%v, want %d", tc.prev, tc.lid, got, ok, tc.want)
		}
	}
	if r, c := mat.Size(); r != m.Connection.Rows || c != m.Connection.Cols {
		t.Fatalf("matrix dimensions %dx%d != manifest %dx%d", r, c, m.Connection.Rows, m.Connection.Cols)
	}
	t.Logf("dictionary stats: %+v", d.Stats())
	lex, err := NewDictLexicon(d)
	if err != nil {
		t.Fatal(err)
	}
	p := m.ConverterParams()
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
		{"とうきょうと", "トウ恭＆"},
		{"がっこう", "学校"},
		{"のみもの", "飲みもの"},
		{"きっぷ", "キップ"},
		{"わたし", "私"},
		{"こんにちわ", "コンニチワ"},
		{"こんにちは", "こんにちは"},
		{"こんばんわ", "こんばんわ"},
		{"ほん", "ホン"},
		{"ありがとう", "アリガトウ"},
		{"ぱそこん", "パソコン"},
		{"しんかんせん", "シンカンセン"},
		{"にほんばし", "日本橋"},
		{"きょうは", "今日は"},
		{"わたしはがくせいです", "私は学生です"},
		{"きょうはいいてんきです", "今日は良い転記です"},
		{"にほんごをべんきょうします", "日本語を勉強します"},
		{"とうきょうにいきます", "東京に行きます"},
	}
	for _, tc := range cases {
		got := conv.Convert(tc.reading)
		if len(got) == 0 {
			t.Errorf("%s: no candidates", tc.reading)
			continue
		}
		if got[0].Surface != tc.want {
			t.Errorf("%s: top = %q cost %d, want %q", tc.reading, got[0].Surface, got[0].Cost, tc.want)
		}
		if err := CheckInvariants(got[0]); err != nil {
			t.Errorf("%s: %v", tc.reading, err)
		}
		t.Logf("%s -> %s cost=%d segments=%d", tc.reading, got[0].Surface, got[0].Cost, len(got[0].Segments))
	}
}

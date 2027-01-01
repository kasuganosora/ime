package imecore

import (
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestExtractRerankSamplesSwitchAndLifetime(t *testing.T) {
	e := testSessionEngine()
	e.AddWord("你好吗", []string{"ni", "hao", "ma"}, 93, SourceSys)
	if _, err := e.ExtractRerankSamples("nihao", ""); err == nil {
		t.Fatal("export without a model succeeded")
	}
	m, err := ParseMLP(buildMinimalIMCM())
	if err != nil {
		t.Fatal(err)
	}
	e.mlp = m
	m.flags = 0
	if _, err := e.ExtractRerankSamples("nihao", ""); err == nil {
		t.Fatal("legacy model accepted as rich IMCM")
	}
	m.flags = imcmFlagRichFeatures
	if got, err := e.ExtractRerankSamples("", ""); err != nil || len(got) != 0 {
		t.Fatalf("empty input: rows=%d err=%v", len(got), err)
	}
	var first []RerankSample
	for _, enabled := range []bool{false, true} {
		e.SetRerankEnabled(enabled)
		before := e.Convert("nihao")
		rows, err := e.ExtractRerankSamples("nihao", "")
		if err != nil || len(rows) == 0 {
			t.Fatalf("enabled=%v rows=%d err=%v", enabled, len(rows), err)
		}
		if got := e.Convert("nihao"); !slices.Equal(got, before) || e.cfg.EnableRerank != enabled {
			t.Fatalf("export changed engine state or output, enabled=%v", enabled)
		}
		if !enabled {
			first = rows
		} else if !slices.Equal(first, rows) {
			t.Fatal("rerank switch changed exported data")
		}
	}
	want := slices.Clone(first)
	for i := range want {
		want[i].Word = strings.Clone(want[i].Word)
		want[i].Pinyin = strings.Clone(want[i].Pinyin)
	}
	for _, keys := range []string{"jintiantianqi", "nihaoma", "jintianhenhao"} {
		if _, err := e.ExtractRerankSamples(keys, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(first, want) {
		t.Fatal("snapshot retained pooled memory")
	}
}

func TestExtractRerankSamplesRuntimeParity(t *testing.T) {
	e := NewEngine(DefaultConfig())
	defer e.Close()
	if _, err := e.LoadDataDir(filepath.Dir(rerankModelFile(t))); err != nil {
		t.Fatal(err)
	}
	layers := map[string]int{}
	for _, tc := range []struct {
		keys, context string
		maxOut        int
	}{
		{"nihao", "", 20},
		{"bei jing da xue", "", 20},
		{"zhongguo", "", 20},
		{"shi", "", 20},
		{"shi", "我们", 100},
	} {
		before := e.ConvertWithContext(tc.keys, tc.context)
		rows, err := e.ExtractRerankSamples(tc.keys, tc.context)
		if err != nil || len(rows) == 0 {
			t.Fatalf("%s: rows=%d err=%v", tc.keys, len(rows), err)
		}
		if got := e.ConvertWithContext(tc.keys, tc.context); !slices.Equal(got, before) {
			t.Fatalf("%s: export changed final candidates", tc.keys)
		}
		// 在生产代码调用 rerankLayer 的切点，按原序独立重算每列和模型分。
		prev, contextLen := resolveConvertContext(e.dict, tc.context)
		cfg := e.cfg
		cfg.MaxCandidates = tc.maxOut
		pos := 0
		convertDecodedRawInspect(tc.keys, prev, contextLen, e.dict, e.user, e.mlp, cfg, false, func(inputs [3]rerankInput) {
			for l, in := range inputs {
				layer := [3]string{"exact", "cont", "prefix"}[l]
				limit := max(40, 2*tc.maxOut)
				if l == 0 {
					limit = max(128, 6*tc.maxOut)
				}
				if len(in.list) > limit || len(in.feats) != len(in.list) {
					t.Fatalf("%s/%s: invalid candidate count %d", tc.keys, layer, len(in.list))
				}
				layers[layer] += len(in.list)
				scores := make(map[string]float64)
				for i, c := range in.list {
					if pos >= len(rows) {
						t.Fatalf("%s/%s: missing rank %d", tc.keys, layer, i)
					}
					row := &rows[pos]
					if row.Layer != layer || row.Rank != i || row.Word != c.Word || row.Pinyin != c.Pinyin ||
						row.Score != c.Score || row.Full != c.Full || row.Aligned != c.Aligned {
						t.Fatalf("%s/%s: metadata differs at rank %d", tc.keys, layer, i)
					}
					var f [MLPInputDim]float32
					buildNativeFeaturesInto(&in.feats[i], c.Score, in.list[0].Score, i, len(in.list), &f)
					if f != row.Features {
						t.Fatalf("%s/%s: feature mismatch for %q", tc.keys, layer, c.Word)
					}
					score, err := e.mlp.Score(f[:])
					if err != nil || score != row.MLPScore || math.IsInf(float64(score), 0) {
						t.Fatalf("%s/%s: model score mismatch for %q", tc.keys, layer, c.Word)
					}
					scores[c.Word] = float64(score)
					pos++
				}
				// 实际保护规则允许重排时，结果中的分数应与导出的原始 IMCM 分一致。
				if rerankLayer(in.list, in.feats, e.mlp) {
					for _, c := range in.list {
						if scores[c.Word] != c.Score {
							t.Fatalf("%s/%s: applied score differs for %q", tc.keys, layer, c.Word)
						}
					}
				}
			}
		})
		if pos != len(rows) {
			t.Fatalf("%s: checked %d rows but exported %d", tc.keys, pos, len(rows))
		}
	}
	for _, layer := range []string{"exact", "cont", "prefix"} {
		if layers[layer] == 0 {
			t.Errorf("did not exercise %s", layer)
		}
	}
	t.Logf("checked all 101 features and model scores: %v", layers)
}

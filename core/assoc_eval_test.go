package imecore

import "testing"

// Open sentence next-word checks. Heads come from Leipzig news, Wikipedia,
// and simplified web counts.
func TestAssociateOpenCommonness(t *testing.T) {
	eng := loadDictsEngine(t)
	cases := []struct {
		prev2, prev string
		wantTop     []string
		wantAny     []string
		rejectTop1  []string
	}{
		{"", "可以", []string{"说", "通过", "在"}, []string{"通过", "在", "用"}, []string{"的", "吗"}},
		{"", "软件", []string{"的", "开发"}, []string{"开发"}, []string{"园"}},
		{"", "我们", []string{"的"}, []string{"的", "要"}, nil},
		{"", "我", []string{"们"}, []string{"们"}, nil},
		{"", "因为", []string{"他们", "我们"}, []string{"他们", "我们"}, nil},
		{"", "数据", []string{"显示", "库"}, []string{"库", "显示"}, nil},
		{"", "今天", []string{"的"}, []string{"的", "上午"}, []string{"有雨"}},
		{"", "公司", []string{"的"}, []string{"的"}, nil},
		{"因为", "我", []string{"们"}, []string{"们"}, []string{"是"}},
		{"数据", "库", []string{"建设", "的", "系统"}, []string{"的", "建设", "系统"}, []string{"存"}},
		{"我们", "可以", []string{"看到", "说", "通过"}, []string{"看到", "通过", "在"}, []string{"的"}},
	}
	for _, tc := range cases {
		var got []Candidate
		if tc.prev2 == "" {
			got = eng.Associate(tc.prev)
		} else {
			got = eng.AssociateWithContext(tc.prev2, tc.prev)
		}
		top := assocWords(got, 8)
		if len(got) == 0 {
			t.Errorf("%s%s returned no candidates", tc.prev2, tc.prev)
			continue
		}
		if len(tc.wantTop) > 0 {
			ok := false
			for _, w := range tc.wantTop {
				if got[0].Word == w {
					ok = true
					break
				}
			}
			if !ok {
				t.Errorf("%s%s top1=%q top8=%v, want one of %v", tc.prev2, tc.prev, got[0].Word, top, tc.wantTop)
			}
		}
		if len(tc.wantAny) > 0 && !assocHasAny(got, 8, tc.wantAny...) {
			t.Errorf("%s%s top8=%v, want one of %v", tc.prev2, tc.prev, top, tc.wantAny)
		}
		for _, bad := range tc.rejectTop1 {
			if got[0].Word == bad {
				t.Errorf("%s%s top1=%q, reject %v", tc.prev2, tc.prev, got[0].Word, tc.rejectTop1)
			}
		}
	}
}

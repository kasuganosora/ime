package imecore

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	realEngOnce sync.Once
	realEng     *Engine
	realEngErr  error
)

func loadRealEngine(t *testing.T) *Engine {
	t.Helper()
	realEngOnce.Do(func() {
		dir := filepath.Join("..", "dicts")
		if _, err := os.Stat(filepath.Join(dir, "imecore_dict.bin")); err != nil {
			realEngErr = err
			return
		}
		eng := NewEngine(DefaultConfig())
		if _, err := eng.LoadDataDir(dir); err != nil {
			realEngErr = err
			return
		}
		realEng = eng
	})
	if realEngErr != nil {
		t.Skipf("dicts not available: %v", realEngErr)
	}
	return realEng
}

func TestNativeDictLoadAndBigramMapping(t *testing.T) {
	eng := loadRealEngine(t)
	st := eng.Stats()
	if st.DictEntries < 500000 {
		t.Fatalf("loaded entries = %d, want >= 500000", st.DictEntries)
	}
	if st.MaxSyl < 8 {
		t.Fatalf("maxSyl = %d, want >= 8", st.MaxSyl)
	}

	bg := eng.Dict().Bigram()
	for _, p := range [][2]string{
		{"中国", "人民"},
		{"人民", "共和国"},
		{"天气", "预报"},
		{"今天", "天气"},
		{"北京", "大学"},
	} {
		if c := bg.BigramCost(p[0], p[1]); c >= DefaultBigramCost {
			t.Errorf("BigramCost(%q, %q) = %v, want cheaper than fallback %v", p[0], p[1], c, DefaultBigramCost)
		}
	}
}

func TestRealDictCoreRegressions(t *testing.T) {
	eng := loadRealEngine(t)
	for _, c := range []struct{ in, want string }{
		{"nihao", "你好"},
		{"zhongguo", "中国"},
		{"jintian", "今天"},
		{"beijingdaxue", "北京大学"},
		{"tianqiyubao", "天气预报"},
		{"rengongzhineng", "人工智能"},
		{"jintiantianqihenhao", "今天天气很好"},
		{"zhongguorenmin", "中国人民"},
		{"chongqing", "重庆"},
	} {
		got := eng.Convert(c.in)
		if len(got) == 0 || got[0].Word != c.want {
			top := ""
			if len(got) > 0 {
				top = got[0].Word
			}
			t.Errorf("Convert(%q) top = %q, want %q", c.in, top, c.want)
		}
	}

	sess := eng.NewSession()
	sess.SetInput("jintiantianqi")
	idx := -1
	for i, c := range sess.AllCandidates() {
		if c.Word == "今天" {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Fatal("real dict session missing prefix candidate 今天")
	}
	r1 := sess.Select(idx)
	if !r1.Handled || r1.Done {
		t.Fatalf("partial select result = %+v", r1)
	}
	st := sess.State()
	if st.CommittedPrefix != "今天" || st.RawKeys != "tianqi" || len(st.Candidates) == 0 || st.Candidates[0].Word != "天气" {
		t.Fatalf("after partial select state = %+v", st)
	}
	r2 := sess.SelectOnPage(0)
	if !r2.Handled || !r2.Done || r2.Committed != "今天天气" {
		t.Fatalf("final commit = %+v, want 今天天气", r2)
	}

	// Single-syllable exact readings must beat un-apostrophized 2-syllable splits,
	// while explicit apostrophes keep selecting the 2-syllable word.
	for _, tc := range []struct{ in, want string }{
		{"tian", "天"},
		{"ti'an", "提案"},
		{"yuan", "元"},
		{"yu'an", "预案"},
		{"yue", "月"},
		{"yu'e", "余额"},
		{"lian", "连"},
		{"jue", "绝"},
		{"tuan", "团"},
		{"zhuai", "拽"},
	} {
		got := eng.Convert(tc.in)
		if len(got) == 0 || got[0].Word != tc.want {
			t.Errorf("single-syllable integrity Convert(%q) = %v, want %s", tc.in, abbrevWords(got, 4), tc.want)
		}
	}
}

func TestCustomDictYAMLOverlayAndLoadDataDir(t *testing.T) {
	tmp := t.TempDir()
	dictPath := filepath.Join(tmp, "imecore_dict.bin")
	if err := os.WriteFile(dictPath, buildMinimalIMCD(), 0o600); err != nil {
		t.Fatal(err)
	}
	yamlContent := "# Rime custom overlay\n---\nname: custom\nversion: \"1\"\n...\n开源输入法\tkai yuan shu ru fa\t240000\n觉悟\tjve wu\t180000\n"
	if err := os.WriteFile(filepath.Join(tmp, "custom.dict.yaml"), []byte(yamlContent), 0o600); err != nil {
		t.Fatal(err)
	}

	xdgCfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdgCfg)
	userDir := filepath.Join(xdgCfg, "imecore")
	if err := os.MkdirAll(userDir, 0o700); err != nil {
		t.Fatal(err)
	}
	userYAML := "用户专名\tyong hu zhuan ming\t220000\n"
	if err := os.WriteFile(filepath.Join(userDir, "custom.dict.yaml"), []byte(userYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	eng := NewEngine(DefaultConfig())
	n, err := eng.LoadDataDir(tmp)
	if err != nil {
		t.Fatalf("LoadDataDir with YAML overlays: %v", err)
	}
	if n < 5 {
		t.Fatalf("loaded count = %d, want >= 5 (2 IMCD + 3 YAML)", n)
	}
	for _, tc := range []struct{ keys, want string }{
		{"nihao", "你好"},
		{"kaiyuanshurufa", "开源输入法"},
		{"kyshrf", "开源输入法"},
		{"juewu", "觉悟"},
		{"jvewu", "觉悟"},
		{"yonghuzhuanming", "用户专名"},
	} {
		got := eng.Convert(tc.keys)
		if len(got) == 0 || got[0].Word != tc.want {
			t.Errorf("YAML overlay Convert(%q) = %v, want %s", tc.keys, abbrevWords(got, 4), tc.want)
		}
	}
}

func TestCustomDictYAMLInlineCommentsHugeAndPercentWeights(t *testing.T) {
	yamlData := strings.Join([]string{
		"# Header comment",
		"---",
		"name: edge_cases",
		"...",
		"双列带注\tshuang lie dai zhu # two-column inline comment",
		"紧贴井号\tjin tie jing hao#no-space comment",
		"三列带注\tsan lie dai zhu\t800000 # three-column inline comment",
		"三列普通\tsan lie dai zhu\t50000",
		"超大权重\tchao da quan zhong\t1e30 # must clamp, not overflow int",
		"普通对照\tchao da quan zhong\t150000",
		"正无穷词\tzheng wu qiong ci\t+Inf",
		"无穷对照\tzheng wu qiong ci\t150000",
		"百分百词\tbai fen ci\t100% # higher percentage beats 10%",
		"百分之十\tbai fen ci\t10%",
	}, "\n")

	d := NewDict()
	n, err := ParseCustomDictYAML([]byte(yamlData), d)
	if err != nil {
		t.Fatalf("ParseCustomDictYAML failed: %v", err)
	}
	if n != 10 {
		t.Fatalf("loaded = %d, want 10", n)
	}

	eng := NewEngine(DefaultConfig())
	eng.dict = d

	for _, tc := range []struct{ keys, wantTop string }{
		{"shuangliedaizhu", "双列带注"},
		{"jintiejinghao", "紧贴井号"},
		{"sanliedaizhu", "三列带注"},
		{"chaodaquanzhong", "超大权重"},
		{"zhengwuqiongci", "正无穷词"},
		{"baifenci", "百分百词"},
		// Also verify 10% weight entered hot indexes (<= maxIndexRawCost) for jianpin/partial lookup:
		{"bfz", "百分之十"},
	} {
		// Check exact / partial / abbrev conversion
		if tc.keys == "bfz" {
			// Partial prefix "baifenc" should include both 100% and 10% entries
			part := eng.Convert("baifenc")
			if candidateRank(part, "百分百词") != 1 || candidateRank(part, "百分之十") != 2 {
				t.Errorf("percentage partial Convert(baifenc) = %v, want [百分百词 百分之十]", abbrevWords(part, 4))
			}
			continue
		}
		got := eng.Convert(tc.keys)
		if len(got) == 0 || got[0].Word != tc.wantTop {
			t.Errorf("Convert(%q) = %v, want top %s", tc.keys, abbrevWords(got, 4), tc.wantTop)
		}
	}

	for _, w := range []string{"超大权重", "正无穷词"} {
		ent, ok := d.LookupWord(w)
		if !ok || ent.RawCost != 454 {
			t.Errorf("LookupWord(%q) = (%+v, %v), want clamped min RawCost=454", w, ent, ok)
		}
	}
	ent10, ok10 := d.LookupWord("百分之十")
	ent100, ok100 := d.LookupWord("百分百词")
	if !ok10 || !ok100 || ent10.RawCost > maxIndexRawCost || ent100.RawCost >= ent10.RawCost {
		t.Errorf("percentage costs: 10%%=%v 100%%=%v, want 100%% < 10%% <= %d", ent10.RawCost, ent100.RawCost, maxIndexRawCost)
	}
}


func buildRichIMCDv1Fixture() []byte {
	syls := []string{"ni", "hao", "ha", "ren", "gong", "zhi", "neng", "bei", "jing", "di", "tie"}
	var buf []byte
	buf = append(buf, []byte("IMCD")...)
	buf = binary.LittleEndian.AppendUint32(buf, 1)
	buf = binary.LittleEndian.AppendUint32(buf, uint32(len(syls)))

	type row struct {
		word    string
		sids    []uint16
		rawCost uint16
		bid     uint32
	}
	rows := []row{
		{"你", []uint16{0}, 500, 1},
		{"好", []uint16{1}, 510, 2},
		{"哈", []uint16{2}, 620, 0},
		{"你好", []uint16{0, 1}, 460, 3},
		{"你哈", []uint16{0, 2}, 540, 0},
		{"人工", []uint16{3, 4}, 520, 4},
		{"智能", []uint16{5, 6}, 530, 5},
		{"人工智能", []uint16{3, 4, 5, 6}, 470, 6},
		{"北京地铁", []uint16{7, 8, 9, 10}, 1850, 0},
	}
	buf = binary.LittleEndian.AppendUint32(buf, uint32(len(rows)))
	for _, s := range syls {
		buf = append(buf, byte(len(s)))
		buf = append(buf, s...)
	}
	for _, r := range rows {
		wb := []byte(r.word)
		buf = append(buf, byte(len(wb)))
		buf = append(buf, wb...)
		buf = append(buf, byte(len(r.sids)))
		for _, sid := range r.sids {
			buf = binary.LittleEndian.AppendUint16(buf, sid)
		}
		buf = binary.LittleEndian.AppendUint16(buf, r.rawCost)
		buf = binary.LittleEndian.AppendUint32(buf, r.bid)
	}
	return buf
}

func assertEntrySliceEqual(t *testing.T, label string, a, b []Entry) {
	t.Helper()
	if len(a) != len(b) {
		t.Fatalf("%s len mismatch: v1=%d (%+v) vs v2=%d (%+v)", label, len(a), a, len(b), b)
	}
	for i := range a {
		if a[i].Word != b[i].Word || a[i].RawCost != b[i].RawCost || a[i].BigramID != b[i].BigramID || !sameSyls(a[i].Syls, b[i].Syls) {
			t.Fatalf("%s[%d] mismatch: v1=%+v vs v2=%+v", label, i, a[i], b[i])
		}
	}
}

func TestIMCDv2DictCompileMmapUnalignedOverlayAndClose(t *testing.T) {
	empty := NewDict()
	if empty.byKey != nil || empty.byWordBest != nil || empty.phrasePrefix != nil || empty.byInitials != nil {
		t.Fatal("NewDict() should leave all dynamic delta maps nil until first addEntry")
	}

	v1Bytes := buildRichIMCDv1Fixture()
	v2Bytes, st, err := CompileIMCDv2(v1Bytes)
	if err != nil {
		t.Fatalf("CompileIMCDv2: %v", err)
	}
	if st.EntryCount != 9 {
		t.Fatalf("CompileIMCDv2 EntryCount = %d, want 9", st.EntryCount)
	}

	d1 := NewDict()
	if _, err := ParseNativeDict(v1Bytes, d1, nil); err != nil {
		t.Fatalf("ParseNativeDict(v1): %v", err)
	}

	tmp := t.TempDir()
	v2Path := filepath.Join(tmp, "dict_v2.bin")
	if err := os.WriteFile(v2Path, v2Bytes, 0o600); err != nil {
		t.Fatal(err)
	}
	d2 := NewDict()
	n, err := LoadNativeDict(v2Path, d2, nil)
	if err != nil {
		t.Fatalf("LoadNativeDict(v2 mmap): %v", err)
	}
	if n != 9 || !d2.hasV2 || !d2.HasStaticBigramIDs() {
		t.Fatalf("v2 state: n=%d hasV2=%v hasStaticBigram=%v", n, d2.hasV2, d2.HasStaticBigramIDs())
	}
	if d2.byKey != nil || d2.byWordBest != nil || d2.phrasePrefix != nil || d2.byInitials != nil {
		t.Fatal("v2 LoadNativeDict + Finalize should allocate 0 delta maps when no dynamic words exist")
	}
	defer d2.Close()

	// Intentionally unaligned sub-slice under -race / checkptr
	unaligned := make([]byte, len(v2Bytes)+1)
	copy(unaligned[1:], v2Bytes)
	dUnaligned := NewDict()
	if nU, err := ParseNativeDict(unaligned[1:], dUnaligned, nil); err != nil || nU != 9 {
		t.Fatalf("ParseNativeDict(unaligned v2) = (%d, %v), want (9, nil)", nU, err)
	}

	assertEntrySliceEqual(t, "LookupExact(ni)", d1.LookupExact([]string{"ni"}), d2.LookupExact([]string{"ni"}))
	assertEntrySliceEqual(t, "LookupExact(ni hao)", d1.LookupExact([]string{"ni", "hao"}), d2.LookupExact([]string{"ni", "hao"}))
	assertEntrySliceEqual(t, "partial(ni + h*)", d1.lookup([]string{"ni", "h"}, true, false), d2.lookup([]string{"ni", "h"}, true, false))
	assertEntrySliceEqual(t, "partial(ni + ha* proper+exact merge)", d1.lookup([]string{"ni", "ha"}, true, false), d2.lookup([]string{"ni", "ha"}, true, false))
	assertEntrySliceEqual(t, "lookupCont(ren gong)", d1.lookupCont([]string{"ren", "gong"}), d2.lookupCont([]string{"ren", "gong"}))
	assertEntrySliceEqual(t, "LookupInitials(rgzn)", d1.LookupInitials("rgzn"), d2.LookupInitials("rgzn"))
	assertEntrySliceEqual(t, "LookupInitials(rg pref)", d1.LookupInitials("rg"), d2.LookupInitials("rg"))
	assertEntrySliceEqual(t, "LookupInitials(bjdt cold tail)", d1.LookupInitials("bjdt"), d2.LookupInitials("bjdt"))
	assertEntrySliceEqual(t, "PhraseSuffixes(人工)", d1.PhraseSuffixes("人工", 20), d2.PhraseSuffixes("人工", 20))

	if bid, ok := d2.LookupWordBigramID("人工智能"); !ok || bid != 6 {
		t.Fatalf("LookupWordBigramID(人工智能) = (%d, %v), want (6, true)", bid, ok)
	}
	if w, ok := d2.LookupWordByBigramID(6); !ok || w != "人工智能" {
		t.Fatalf("LookupWordByBigramID(6) = (%q, %v), want (人工智能, true)", w, ok)
	}
	if rc, src, ok := d2.LookupWordMeta("人工智能"); !ok || rc != 470 || src != SourceSys {
		t.Fatalf("LookupWordMeta(人工智能) = (%d, %d, %v), want (470, 0, true)", rc, src, ok)
	}

	// PROT_READ BigramID backfill onto static mmap entry ("你哈", rawCost=540, bigramID=0) must never SIGSEGV
	prevLen := d2.Len()
	d2.AddSysWord("你哈", []string{"ni", "ha"}, 900, 77)
	d2.Finalize()
	if d2.Len() != prevLen {
		t.Fatalf("BigramID backfill changed Len() from %d to %d", prevLen, d2.Len())
	}
	if bid, ok := d2.LookupWordBigramID("你哈"); !ok || bid != 77 {
		t.Fatalf("after PROT_READ backfill LookupWordBigramID(你哈) = (%d, %v), want (77, true)", bid, ok)
	}
	if es := d2.LookupExact([]string{"ni", "ha"}); len(es) != 1 || es[0].BigramID != 77 || es[0].RawCost != 540 {
		t.Fatalf("after PROT_READ backfill LookupExact(ni ha) = %+v", es)
	}

	// Custom YAML overlay + 2nd LoadNativeDict overlay onto v2 base dict
	if added, err := ParseCustomDictYAML([]byte("人工智能体\tren gong zhi neng ti\t350000\n"), d2); err != nil || added != 1 {
		t.Fatalf("ParseCustomDictYAML on v2: (%d, %v)", added, err)
	}
	if sfx := d2.PhraseSuffixes("人工", 20); len(sfx) < 2 {
		t.Fatalf("PhraseSuffixes(人工) with delta overlay = %+v, want >= 2", sfx)
	}
	if ovN, err := LoadNativeDict(v2Path, d2, nil); err != nil || ovN != 9 {
		t.Fatalf("second LoadNativeDict overlay on v2 = (%d, %v)", ovN, err)
	}

	// Malformed v2 inputs fail cleanly without panicking
	corrupt := append([]byte(nil), v2Bytes...)
	corrupt[48] ^= 0xFF
	if _, err := ParseNativeDict(corrupt, NewDict(), nil); err == nil {
		t.Fatal("expected checksum error for corrupt IMCD v2")
	}
	if _, err := ParseNativeDict(v2Bytes[:100], NewDict(), nil); err == nil {
		t.Fatal("expected error for truncated IMCD v2 header")
	}

	// Close() idempotency & post-Close() safe empty queries (no SIGSEGV)
	if err := d2.Close(); err != nil {
		t.Fatalf("first d2.Close(): %v", err)
	}
	if err := d2.Close(); err != nil {
		t.Fatalf("second idempotent d2.Close(): %v", err)
	}
	if d2.Len() != 0 || len(d2.LookupExact([]string{"ni", "hao"})) != 0 || len(d2.LookupInitials("rgzn")) != 0 || len(d2.PhraseSuffixes("人工", 10)) != 0 {
		t.Fatal("expected empty results after d2.Close()")
	}
	if _, ok := d2.LookupWord("你好"); ok {
		t.Fatal("expected LookupWord miss after d2.Close()")
	}
}

func TestStagedRealIMCDv2DictParityAndFootprint(t *testing.T) {
	const stagedV2 = "/tmp/perf-dicts/imecore_dict.bin"
	fi, err := os.Stat(stagedV2)
	if err != nil {
		t.Skipf("staged IMCD v2 not present at %s: %v", stagedV2, err)
	}
	if fi.Size() >= 95_000_000 {
		t.Fatalf("staged IMCD v2 size = %d B >= 95,000,000 B GitHub constraint", fi.Size())
	}

	runtime.GC()
	var ms0, ms1 runtime.MemStats
	runtime.ReadMemStats(&ms0)
	t0 := time.Now()
	d2 := NewDict()
	n2, err := LoadNativeDict(stagedV2, d2, nil)
	loadDur := time.Since(t0)
	if err != nil {
		t.Fatalf("LoadNativeDict(stagedV2): %v", err)
	}
	defer d2.Close()
	runtime.GC()
	runtime.ReadMemStats(&ms1)

	var heapDelta int64
	if ms1.HeapAlloc > ms0.HeapAlloc {
		heapDelta = int64(ms1.HeapAlloc - ms0.HeapAlloc)
	}
	t.Logf("staged IMCD v2: size=%.2f MiB (%d B), entries=%d, load=%d µs (%.3f ms), LiveHeapΔ=%.2f KB",
		float64(fi.Size())/(1024*1024), fi.Size(), n2,
		loadDur.Microseconds(), float64(loadDur.Nanoseconds())/1e6,
		float64(heapDelta)/1024.0,
	)
	if heapDelta > 1024*1024 {
		t.Fatalf("IMCD v2 LiveHeapΔ = %d B, want < 1 MiB", heapDelta)
	}

	eng1 := loadRealEngine(t)
	d1 := eng1.Dict()
	if n2 != d1.Len() {
		t.Fatalf("entry count mismatch: v2=%d vs v1=%d", n2, d1.Len())
	}

	for _, q := range [][]string{
		{"ni", "hao"}, {"zhong", "guo"}, {"bei", "jing", "da", "xue"},
		{"ren", "gong", "zhi", "neng"}, {"tian"}, {"shi", "si"}, {"hu", "lve"}, {"hu", "lue"},
	} {
		assertEntrySliceEqual(t, "Exact:"+strings.Join(q, "_"), d1.LookupExact(q), d2.LookupExact(q))
	}
	for _, pq := range [][]string{
		{"ni", "h"}, {"ni", "ha"}, {"zhong", "gu"}, {"ren", "gong", "zh"}, {"bei", "ji"}, {"tian", "q"},
	} {
		e1 := d1.lookup(pq, true, false)
		e2 := d2.lookup(pq, true, false)
		if len(e1) != len(e2) {
			t.Fatalf("partial(%v) len mismatch: v1=%d v2=%d", pq, len(e1), len(e2))
		}
		for i := range e1 {
			if e1[i].Word != e2[i].Word || e1[i].RawCost != e2[i].RawCost {
				t.Fatalf("partial(%v)[%d] mismatch: v1=%+v v2=%+v", pq, i, e1[i], e2[i])
			}
		}
	}
	for _, cq := range [][]string{{"ren", "gong"}, {"bei", "jing"}, {"tian", "qi"}, {"zhong"}} {
		assertEntrySliceEqual(t, "Cont:"+strings.Join(cq, "_"), d1.lookupCont(cq), d2.lookupCont(cq))
	}
	for _, ini := range []string{"nh", "zg", "bjdx", "rgzn", "zly", "shrf", "bjdt"} {
		e1 := d1.LookupInitials(ini)
		e2 := d2.LookupInitials(ini)
		if ini == "bjdt" {
			found := false
			for _, e := range e2 {
				if e.Word == "北京地铁" {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("LookupInitials(bjdt) missing 北京地铁: %+v", e2)
			}
			continue
		}
		if len(e1) != len(e2) {
			t.Fatalf("Initials:%s len mismatch: v1=%d v2=%d", ini, len(e1), len(e2))
		}
		m1 := make(map[string]Entry, len(e1))
		for i := range e1 {
			if e1[i].RawCost != e2[i].RawCost {
				t.Fatalf("Initials:%s[%d] RawCost mismatch: v1=%+v vs v2=%+v", ini, i, e1[i], e2[i])
			}
			m1[e1[i].Word] = e1[i]
		}
		for i, got := range e2 {
			want, ok := m1[got.Word]
			if !ok || want.RawCost != got.RawCost || want.BigramID != got.BigramID {
				t.Fatalf("Initials:%s[%d] word/meta mismatch: got=%+v want=%+v (ok=%v)", ini, i, got, want, ok)
			}
		}
	}
	for _, w := range []string{"你好", "中国", "人工智能", "天气预报", "深圳市", "忽略", "北京地铁", "不存在的词"} {
		w1, ok1 := d1.LookupWord(w)
		w2, ok2 := d2.LookupWord(w)
		if ok1 != ok2 || w1.Word != w2.Word || w1.RawCost != w2.RawCost || w1.BigramID != w2.BigramID {
			t.Fatalf("LookupWord(%q) mismatch: v1=(%+v,%v) v2=(%+v,%v)", w, w1, ok1, w2, ok2)
		}
		if ok2 && w2.BigramID > 0 {
			if gotW, ok := d2.LookupWordByBigramID(w2.BigramID); !ok || gotW != w {
				t.Fatalf("LookupWordByBigramID(%d) = (%q, %v), want (%q, true)", w2.BigramID, gotW, ok, w)
			}
		}
	}
	for _, pref := range []string{"中国", "人工", "天气", "在", "是", "今天", "北京"} {
		s1 := d1.PhraseSuffixes(pref, 20)
		s2 := d2.PhraseSuffixes(pref, 20)
		if len(s1) != len(s2) {
			t.Fatalf("PhraseSuffixes(%q) len mismatch: v1=%d v2=%d", pref, len(s1), len(s2))
		}
		for i := range s1 {
			if s1[i].Word != s2[i].Word || s1[i].RawCost != s2[i].RawCost {
				t.Fatalf("PhraseSuffixes(%q)[%d] mismatch: v1=%+v v2=%+v", pref, i, s1[i], s2[i])
			}
		}
	}
}

func resignIMCDv2Header(b []byte) []byte {
	sum := imcdV2HeaderChecksum(b[:imcdV2HeaderSize])
	binary.LittleEndian.PutUint64(b[48:56], sum)
	return b
}

func TestMalformedIMCDv2Resilience(t *testing.T) {
	v2Base, _, err := CompileIMCDv2(buildRichIMCDv1Fixture())
	if err != nil {
		t.Fatalf("CompileIMCDv2: %v", err)
	}

	// Build a v1 Bigram (no static vocab) so parseNativeDictV2 exercises its bg backfill loop.
	buildMinimalV1Bigram := func() *Bigram {
		var raw []byte
		raw = append(raw, "IMCB"...)
		raw = binary.LittleEndian.AppendUint32(raw, 1) // version 1
		raw = binary.LittleEndian.AppendUint32(raw, 6) // maxWordID
		raw = binary.LittleEndian.AppendUint32(raw, 0) // entryCount
		raw = binary.LittleEndian.AppendUint16(raw, 400)
		raw = binary.LittleEndian.AppendUint16(raw, 0)
		raw = binary.LittleEndian.AppendUint32(raw, 0)
		for i := 0; i < 8; i++ {
			raw = binary.LittleEndian.AppendUint32(raw, 0)
		}
		bg, bgErr := ParseBigram(raw)
		if bgErr != nil {
			t.Fatalf("ParseBigram(minimal v1): %v", bgErr)
		}
		return bg
	}

	secOffLen := func(b []byte, secID int) (int, int) {
		off := 64 + secID*16
		return int(binary.LittleEndian.Uint64(b[off : off+8])), int(binary.LittleEndian.Uint32(b[off+8 : off+12]))
	}

	expectRejectEverywhere := func(name string, mut func([]byte)) {
		t.Helper()
		b := append([]byte(nil), v2Base...)
		mut(b)
		resignIMCDv2Header(b)

		// 1) ParseNativeDict with v1 Bigram backfill
		if _, pErr := ParseNativeDict(b, NewDict(), buildMinimalV1Bigram()); pErr == nil {
			t.Fatalf("%s: ParseNativeDict unexpectedly succeeded", name)
		}
		// 2) LoadNativeDict (mmap)
		p := filepath.Join(t.TempDir(), "bad_v2.bin")
		if wErr := os.WriteFile(p, b, 0o600); wErr != nil {
			t.Fatal(wErr)
		}
		dMmap := NewDict()
		if _, lErr := LoadNativeDict(p, dMmap, buildMinimalV1Bigram()); lErr == nil {
			_ = dMmap.Close()
			t.Fatalf("%s: LoadNativeDict unexpectedly succeeded", name)
		}
		_ = dMmap.Close()

		// 3) overlayNativeDictV2 onto an already-loaded base Dict
		baseDict := NewDict()
		if _, bErr := ParseNativeDict(v2Base, baseDict, nil); bErr != nil {
			t.Fatalf("base ParseNativeDict: %v", bErr)
		}
		if _, oErr := ParseNativeDict(b, baseDict, buildMinimalV1Bigram()); oErr == nil {
			t.Fatalf("%s: overlayNativeDictV2 unexpectedly succeeded", name)
		}
	}

	// Case 1 (#41 exact reproducer): entryCnt > 0 with SecWordBlob.length = 0 & valid checksum
	expectRejectEverywhere("empty_WordBlob_with_entries", func(b []byte) {
		off := 64 + secV2WordBlob*16
		binary.LittleEndian.PutUint64(b[off:off+8], 0)
		binary.LittleEndian.PutUint32(b[off+8:off+12], 0)
		binary.LittleEndian.PutUint32(b[off+12:off+16], 0)
	})

	// Case 2: v2Entry wordOff + wordLen out of WordBlob bounds
	expectRejectEverywhere("v2Entry_wordOff_OOB", func(b []byte) {
		eOff, _ := secOffLen(b, secV2Entries)
		// Set wordOff = 0x07FFFFF0, sylLen = 1, wordLen = 32
		bad := packV2Entry(0x07FFFFF0, 0, 1, 500, 32, 1)
		binary.LittleEndian.PutUint32(b[eOff:eOff+4], bad.w0)
		binary.LittleEndian.PutUint32(b[eOff+4:eOff+8], bad.w1)
	})

	// Case 3: 1-syl v2Entry with sylID >= len(sylTable)
	expectRejectEverywhere("v2Entry_1syl_sid_OOB", func(b []byte) {
		eOff, _ := secOffLen(b, secV2Entries)
		bad := packV2Entry(0, 9999, 1, 500, 3, 1)
		binary.LittleEndian.PutUint32(b[eOff:eOff+4], bad.w0)
		binary.LittleEndian.PutUint32(b[eOff+4:eOff+8], bad.w1)
	})

	// Case 4: multi-syl v2Entry with sylOff >= len(v2SylBytes)
	expectRejectEverywhere("v2Entry_multisyl_sylOff_OOB", func(b []byte) {
		eOff, _ := secOffLen(b, secV2Entries)
		bad := packV2Entry(0, 0x00FFFFF0, 1, 500, 3, 2)
		binary.LittleEndian.PutUint32(b[eOff:eOff+4], bad.w0)
		binary.LittleEndian.PutUint32(b[eOff+4:eOff+8], bad.w1)
	})

	// Case 5: multi-syl v2Entry decoding sid >= len(sylTable) via 3-byte 0xFF escape
	expectRejectEverywhere("v2Entry_packed_sid_OOB", func(b []byte) {
		sOff, sLen := secOffLen(b, secV2SylIDs)
		if sLen >= 3 {
			b[sOff] = 255
			b[sOff+1] = 0xFF
			b[sOff+2] = 0x7F // sid = 32767 >= sylCnt
		}
	})

	// Case 6: HashCSR escape span with values[0] = 0xFFFFFFFF (uint32 wraparound reproducer)
	expectRejectEverywhere("v2HashCSR_escape_u32_wraparound", func(b []byte) {
		lpOff, lpLen := secOffLen(b, secV2ByLastPrefix)
		kOff := 64 + secV2ByLastPrefix*16 + 12
		K := int(binary.LittleEndian.Uint32(b[kOff : kOff+4]))
		if K > 0 && lpLen >= (65537+K+1)*4+K*2 {
			// Span 0: bit31=0, cnt=0, start=0 => reads escape length from values[0]
			span0Off := lpOff + 65537*4
			val0Off := lpOff + (65537+K)*4
			binary.LittleEndian.PutUint32(b[span0Off:span0Off+4], 0)
			binary.LittleEndian.PutUint32(b[val0Off:val0Off+4], 0xFFFFFFFF)
		} else {
			// Force inline OOB entryIdx on span 0
			span0Off := lpOff + 65537*4
			binary.LittleEndian.PutUint32(b[span0Off:span0Off+4], 0x80000000|0x007FFFFF)
		}
	})

	// Case 7: HashCSR huge K count overflow check
	expectRejectEverywhere("v2HashCSR_huge_K_overflow", func(b []byte) {
		kOff := 64 + secV2ByLastPrefix*16 + 12
		binary.LittleEndian.PutUint32(b[kOff:kOff+4], 0x7FFFFFFF)
	})

	// Case 8: SecBigramVocab & SecByWordBest out-of-range entryIdx
	expectRejectEverywhere("SecBigramVocab_entryIdx_OOB", func(b []byte) {
		bvOff, bvLen := secOffLen(b, secV2BigramVocab)
		if bvLen >= 8 {
			binary.LittleEndian.PutUint32(b[bvOff+4:bvOff+8], 999999)
		}
	})
	expectRejectEverywhere("SecByWordBest_entryIdx_OOB", func(b []byte) {
		wbOff, _ := secOffLen(b, secV2ByWordBest)
		idx0Off := wbOff + 65537*4
		binary.LittleEndian.PutUint32(b[idx0Off:idx0Off+4], 999999)
	})

	// Case 9: Direct runtime query-time guard verification (simulating corrupt pages inside a >1 MiB mmap file)
	dRuntime := NewDict()
	if _, rErr := ParseNativeDict(v2Base, dRuntime, nil); rErr != nil {
		t.Fatalf("ParseNativeDict(v2Base): %v", rErr)
	}
	// Construct a synthetic corrupted in-memory v2 Dict bypassing parseNativeDictV2 to exercise every query guard directly
	badCSR := v2HashCSR{
		dir:    make([]uint32, 65537),
		spans:  []uint32{0, (5 << 22) | 0, 0x80000000 | 999}, // escape 0xFFFFFFFF wraparound, OOB cnt, OOB inline idx
		values: []uint32{0xFFFFFFFF, 0},
		hashLo: []uint16{uint16(fnv64aStr("人工") >> 32), uint16(fnv64aPrefix([]string{"ni"}, "h") >> 32), uint16(fnv64aStr("nh") >> 32)},
	}
	for i := 0; i <= 65536; i++ {
		badCSR.dir[i] = 3
	}
	badCSR.dir[0] = 0

	badKeyDir := make([]uint32, 65537)
	badKeyDir[fnv64aSyls([]string{"ni"})>>48+1] = 9999 // hi > len(v2Entries)
	badWordDir := make([]uint32, 65537)
	badWordDir[fnv64aStr("你好")>>48+1] = 9999 // hi > len(v2WordBestIdx)

	dCorrupt := &Dict{
		hasV2:          true,
		wordBlob:       "你",
		sylTable:       dRuntime.sylTable,
		sylSingle:      dRuntime.sylSingle,
		sylFirstByte:   dRuntime.sylFirstByte,
		sylToID:        dRuntime.sylToID,
		v2SylBytes:     []byte{255, 0x01}, // truncated 3-byte sid
		v2Entries:      []v2Entry{packV2Entry(100, 9999, 1, 500, 6, 1), packV2Entry(0, 0, 2, 500, 3, 3)},
		v2BigramVocab:  []uint32{0xFFFFFFFF, 0, 999},
		v2KeyDir:       badKeyDir,
		v2WordDir:      badWordDir,
		v2WordBestIdx:  []uint32{0, 999},
		v2LastPrefix:   badCSR,
		v2SylPrefix:    badCSR,
		v2Initials:     badCSR,
		v2InitialsPref: badCSR,
		v2TailInitials: badCSR,
		v2PhrasePrefix: badCSR,
		hasSys:         true,
		maxSyl:         4,
		nEntry:         2,
	}
	var single [1]uint32
	for _, h := range []uint64{fnv64aStr("人工") &^ (uint64(0xFFFF) << 48), (fnv64aPrefix([]string{"ni"}, "h") &^ (uint64(0xFFFF) << 48)), (fnv64aStr("nh") &^ (uint64(0xFFFF) << 48))} {
		_ = badCSR.lookup(h, &single)
	}
	_ = dCorrupt.LookupExact([]string{"ni"})
	_ = dCorrupt.LookupExact([]string{"ni", "hao"})
	_ = dCorrupt.lookup([]string{"ni", "h"}, true, true)
	_ = dCorrupt.lookupCont([]string{"ren", "gong"})
	_, _ = dCorrupt.LookupWord("你好")
	_, _, _ = dCorrupt.LookupWordMeta("你好")
	_, _ = dCorrupt.LookupWordBigramID("你好")
	_, _ = dCorrupt.LookupWordByBigramID(1)
	_, _ = dCorrupt.LookupWordByBigramID(2)
	_ = dCorrupt.LookupInitials("nh")
	_ = dCorrupt.PhraseSuffixes("人工", 10)
	dCorrupt.backfillBigram(buildMinimalV1Bigram())
}

func TestReloadCustomDictHotSwapAndConcurrency(t *testing.T) {
	xdgCfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdgCfg)

	dir := filepath.Join("..", "dicts")
	useReal := true
	if _, err := os.Stat(filepath.Join(dir, "imecore_dict.bin")); err != nil {
		useReal = false
		dir = t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "imecore_dict.bin"), buildMinimalIMCD(), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	eng := NewEngine(DefaultConfig())
	defer eng.Close()
	if _, err := eng.LoadDataDir(dir); err != nil {
		t.Fatalf("LoadDataDir(%q): %v", dir, err)
	}
	baseStats := eng.Stats()

	customPath, err := CustomDictPath()
	if err != nil {
		t.Fatal(err)
	}

	// Verify coined test phrase is absent from the base dictionary before hot-reload.
	for _, c := range eng.Convert("qiongmeizhuanceci") {
		if c.Word == "穹妹专测词" {
			t.Fatalf("unexpectedly found coined test word in base dict")
		}
	}

	// 1. Live add custom entry via SaveCustomDictEntries + ReloadCustomDict (< 15ms even under -race).
	if err := SaveCustomDictEntries(customPath, []CustomDictEntry{
		{Word: "穹妹专测词", Pinyin: "qiong mei zhuan ce ci", Weight: CustomWeightTop},
	}); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	n, err := eng.ReloadCustomDict()
	reloadElapsed := time.Since(t0)
	if err != nil || n != 1 {
		t.Fatalf("ReloadCustomDict after add = (%d, %v), want (1, nil)", n, err)
	}
	if useReal && reloadElapsed > 15*time.Millisecond {
		t.Fatalf("ReloadCustomDict took %v on IMCD v2, expected sub-millisecond zero-copy overlay swap", reloadElapsed)
	}
	cands := eng.Convert("qiongmeizhuanceci")
	if len(cands) == 0 || cands[0].Word != "穹妹专测词" {
		t.Fatalf("expected 穹妹专测词 at rank 1 after ReloadCustomDict, got %v", abbrevWords(cands, 4))
	}
	if abbrev := eng.Convert("qmzcc"); len(abbrev) == 0 || abbrev[0].Word != "穹妹专测词" {
		t.Fatalf("expected abbreviation qmzcc -> 穹妹专测词 after ReloadCustomDict, got %v", abbrevWords(abbrev, 4))
	}

	// 2. Concurrent readers hammering Convert/Associate while ReloadCustomDict modifies & clears overlay.
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			queries := []string{"nihao", "qiongmeizhuanceci", "qmzcc", "suiyinrezaici"}
			i := id
			for {
				select {
				case <-stop:
					return
				default:
					q := queries[i%len(queries)]
					i++
					res := eng.Convert(q)
					if q == "nihao" && (len(res) == 0 || res[0].Word != "你好") {
						t.Errorf("base dict regression during concurrent ReloadCustomDict: %v", res)
						return
					}
					_ = eng.Associate("你好")
				}
			}
		}(g)
	}

	// Modify overlay word list multiple times concurrently with readers.
	for round := 0; round < 5; round++ {
		if err := SaveCustomDictEntries(customPath, []CustomDictEntry{
			{Word: "穗音热载词", Pinyin: "sui yin re zai ci", Weight: CustomWeightTop},
		}); err != nil {
			t.Fatal(err)
		}
		if n, err := eng.ReloadCustomDict(); err != nil || n != 1 {
			t.Fatalf("concurrent ReloadCustomDict modify = (%d, %v)", n, err)
		}
	}
	close(stop)
	wg.Wait()

	// Verify old custom word ("穹妹专测词") was removed and new custom word ("穗音热载词") is active!
	for _, c := range eng.Convert("qiongmeizhuanceci") {
		if c.Word == "穹妹专测词" {
			t.Fatalf("deleted custom word 穹妹专测词 still present after modify reload")
		}
	}
	if got := eng.Convert("suiyinrezaici"); len(got) == 0 || got[0].Word != "穗音热载词" {
		t.Fatalf("expected modified custom word 穗音热载词 at rank 1, got %v", abbrevWords(got, 4))
	}

	// 3. Delete custom.dict.yaml completely -> ReloadCustomDict must clear overlay and restore exact base stats!
	if err := os.Remove(customPath); err != nil {
		t.Fatal(err)
	}
	if n, err := eng.ReloadCustomDict(); err != nil || n != 0 {
		t.Fatalf("ReloadCustomDict after file removal = (%d, %v), want (0, nil)", n, err)
	}
	for _, c := range eng.Convert("suiyinrezaici") {
		if c.Word == "穗音热载词" {
			t.Fatalf("custom word 穗音热载词 still present after removing custom.dict.yaml")
		}
	}
	afterStats := eng.Stats()
	if afterStats.DictEntries != baseStats.DictEntries || afterStats.MaxSyl != baseStats.MaxSyl || afterStats.HasSysDict != baseStats.HasSysDict {
		t.Fatalf("Stats after clearing overlay = %+v, want base %+v", afterStats, baseStats)
	}
}

func TestReloadCustomDictHashWordsAndComments(t *testing.T) {
	xdgCfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdgCfg)

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "imecore_dict.bin"), buildMinimalIMCD(), 0o600); err != nil {
		t.Fatal(err)
	}
	eng := NewEngine(DefaultConfig())
	defer eng.Close()
	if _, err := eng.LoadDataDir(dir); err != nil {
		t.Fatalf("LoadDataDir: %v", err)
	}

	customPath, err := CustomDictPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(customPath), 0o700); err != nil {
		t.Fatal(err)
	}
	rawYAML := strings.Join([]string{
		"# Sora custom dict comment",
		"---",
		"# Header comment\twith\ttab",
		"name: custom",
		"version: \"1.0\"",
		"...",
		"# Body comment line",
		"#热搜\tre sou\t5000000 # trailing comment after weight",
		"Issue #1\tyi xiu yi\t5000000 # word with space-hash",
		"C#编程\txi bian cheng # two-column trailing comment\twith\ttab",
	}, "\n") + "\n"
	if err := os.WriteFile(customPath, []byte(rawYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	n, err := eng.ReloadCustomDict()
	if err != nil || n != 3 {
		t.Fatalf("ReloadCustomDict with '#' words = (%d, %v), want (3, nil)", n, err)
	}

	for _, tc := range []struct {
		keys, want string
	}{
		{"resou", "#热搜"},
		{"yixiuyi", "Issue #1"},
		{"xibiancheng", "C#编程"},
	} {
		got := eng.Convert(tc.keys)
		if len(got) == 0 || got[0].Word != tc.want {
			t.Fatalf("Convert(%q) after '#' custom reload = %v, want top %q", tc.keys, abbrevWords(got, 4), tc.want)
		}
	}
}



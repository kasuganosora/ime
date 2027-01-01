package imecore

import (
	"encoding/binary"
	"testing"
)

func loadDictsEngine(t *testing.T) *Engine {
	t.Helper()
	return loadRealEngine(t)
}

func assocWords(cands []Candidate, n int) []string {
	if n > len(cands) {
		n = len(cands)
	}
	out := make([]string, n)
	for i := 0; i < n; i++ {
		out[i] = cands[i].Word
	}
	return out
}

func assocHasAny(cands []Candidate, n int, want ...string) bool {
	got := assocWords(cands, n)
	for _, w := range want {
		for _, g := range got {
			if g == w {
				return true
			}
		}
	}
	return false
}

func assocHasNone(cands []Candidate, n int, bad ...string) bool {
	got := assocWords(cands, n)
	for _, w := range bad {
		for _, g := range got {
			if g == w {
				return false
			}
		}
	}
	return true
}

func TestAssociateNextWordQuality(t *testing.T) {
	eng := loadDictsEngine(t)

	cases := []struct {
		prev    string
		wantAny []string
		reject  []string
	}{
		{"今天", []string{"的", "上午", "下午", "是"}, []string{"有雨滴", "早上八", "有雨"}},
		{"我们", []string{"的", "要", "可以"}, nil},
		{"中国", []string{"的", "人民", "特色"}, nil},
		{"谢谢", []string{"你", "大家", "你们", "您"}, []string{"谢"}},
		{"你好", []string{"吗", "啊", "呀"}, []string{"大的", "好"}},
		{"会议", []string{"的", "上", "精神"}, nil},
		{"数据", []string{"显示", "库"}, []string{"库的"}},
		{"手机", []string{"的", "短信", "应用"}, nil},
		{"明天", []string{"的"}, []string{"早上八"}},
		{"和", []string{"其他", "发展"}, []string{"谐", "平", "尚"}},
		{"了", []string{"一些", "自己", "许多"}, []string{"解"}},
		{"问题", []string{"的", "是"}, nil},
		{"可以", []string{"通过", "在", "说", "用"}, []string{"吗"}},
		{"软件", []string{"开发", "的"}, []string{"园"}},
		{"晚上", []string{"的", "在"}, nil},
		{"就", []string{"会", "可以", "在", "一定", "进一步"}, []string{"业"}},
		{"都", []string{"是", "有", "非常", "十分"}, nil},
		{"也", []string{"是", "有", "会", "逐渐", "提出"}, nil},
		{"我", []string{"们"}, nil},
	}
	for _, tc := range cases {
		got := eng.Associate(tc.prev)
		if len(got) == 0 {
			t.Errorf("Associate(%q) returned no candidates", tc.prev)
			continue
		}
		if len(tc.wantAny) > 0 && !assocHasAny(got, 8, tc.wantAny...) {
			t.Errorf("Associate(%q) top8=%v, want one of %v", tc.prev, assocWords(got, 8), tc.wantAny)
		}
		if len(tc.reject) > 0 && !assocHasNone(got, 8, tc.reject...) {
			t.Errorf("Associate(%q) top8=%v, reject %v", tc.prev, assocWords(got, 8), tc.reject)
		}
	}
}

func TestAssociateIndependentEval(t *testing.T) {
	eng := loadDictsEngine(t)
	// Independent next-word checks written for this engine.
	items := []struct {
		prev string
		want []string
	}{
		{"今天", []string{"的", "上午", "下午"}},
		{"我们", []string{"的", "要"}},
		{"中国", []string{"的", "人民"}},
		{"谢谢", []string{"你们", "你", "大家"}},
		{"会议", []string{"的", "上"}},
		{"数据", []string{"显示", "库"}},
		{"手机", []string{"的", "短信"}},
		{"天气", []string{"预报", "变化"}},
		{"北京", []string{"市", "大学"}},
		{"上海", []string{"市"}},
		{"项目", []string{"的", "建设"}},
		{"软件", []string{"开发", "的"}},
		{"因为", []string{"他们", "我们"}},
		{"如果", []string{"没有", "我们"}},
		{"可以", []string{"通过", "在", "说", "用"}},
		{"没有", []string{"任何", "什么", "人"}},
		{"我", []string{"们"}},
		{"公司", []string{"的"}},
	}

	tri := eng.AssociateWithContext("今天", "天气")
	if len(tri) == 0 {
		t.Fatal("AssociateWithContext(今天, 天气) returned no candidates")
	}
	if !assocHasAny(tri, 8, "预报", "很好", "好") {
		t.Errorf("今天+天气 top8=%v, want a weather continuation", assocWords(tri, 8))
	}
	if len(tri) > 0 && tri[0].Word != "预报" && tri[0].Word != "很好" {
		t.Errorf("今天+天气 top1=%q, want 预报 or 很好", tri[0].Word)
	}
	ku := eng.AssociateWithContext("数据", "库")
	if !assocHasNone(ku, 8, "尔", "什", "洛") {
		t.Errorf("trigram 数据+库 top8=%v, reject place-name fragments", assocWords(ku, 8))
	}
	if !assocHasAny(ku, 8, "的", "建设", "系统") {
		t.Errorf("数据+库 top8=%v, want a database continuation", assocWords(ku, 8))
	}
	if len(ku) > 0 && ku[0].Word == "存" {
		t.Errorf("数据+库 top1=%q, 存 belongs to 库存 rather than 数据库", ku[0].Word)
	}
	women := eng.AssociateWithContext("因为", "我")
	if len(women) == 0 || women[0].Word != "们" {
		t.Errorf("因为+我 top=%v, want 们 first", assocWords(women, 8))
	}
	soft := eng.Associate("软件")
	dev, park := -1, -1
	for i, c := range soft {
		if c.Word == "开发" {
			dev = i
		}
		if c.Word == "园" {
			park = i
		}
	}
	if dev < 0 || dev >= 8 {
		t.Errorf("软件 top8=%v, want 开发", assocWords(soft, 8))
	}
	if park >= 0 && park < dev {
		t.Errorf("软件 ranked 园 ahead of 开发: %v", assocWords(soft, 8))
	}
	hit5 := 0
	for _, item := range items {
		got := eng.Associate(item.prev)
		if assocHasAny(got, 8, item.want...) {
			hit5++
			continue
		}
		t.Errorf("assoc %q top8=%v, want one of %v", item.prev, assocWords(got, 8), item.want)
	}
	if hit5*100/len(items) < 80 {
		t.Fatalf("association top-8 hit %d/%d, want >= 80%%", hit5, len(items))
	}
}

func TestAssociationLearnsWithinAttestedCandidates(t *testing.T) {
	base := loadDictsEngine(t)
	// Share the immutable dictionary but keep the feedback local to this test.
	e := NewEngine(DefaultConfig())
	e.dict, e.assoc = base.dict, base.assoc
	before := e.Associate("天气")
	if candidateRank(before, "变化") < 2 {
		t.Fatalf("expected 变化 below the first suggestion: %v", assocWords(before, 5))
	}
	for i := 0; i < 10; i++ {
		e.LearnPinyin("变化", "bian hua")
		e.LearnPinyin("自定义测试短语", "zi ding yi ce shi duan yu")
	}
	after := e.Associate("天气")
	if after[0].Word != "变化" || candidateRank(after, "自定义测试短语") != 0 {
		t.Fatalf("unexpected personalized results: %v", assocWords(after, 5))
	}
}

func TestAssociationCleanlinessAndConversationalFunctionWords(t *testing.T) {
	eng := loadDictsEngine(t)
	if !assocHasNone(eng.Associate("你好"), 20, "恶心", "傻逼") {
		t.Errorf("Associate(你好) leaked offensive word: %v", assocWords(eng.Associate("你好"), 10))
	}
	if !assocHasNone(eng.Associate("明天"), 20, "会更", "就可", "不上") {
		t.Errorf("Associate(明天) leaked broken fragment: %v", assocWords(eng.Associate("明天"), 10))
	}
	if !assocHasNone(eng.Associate("在"), 20, "疫情", "新冠") {
		t.Errorf("Associate(在) leaked dated news token: %v", assocWords(eng.Associate("在"), 10))
	}
	for _, tc := range []struct {
		prev    string
		wantAny []string
	}{
		{"在", []string{"一起", "哪里", "家"}},
		{"是", []string{"不是", "的", "什么"}},
		{"了", []string{"吗", "吧", "一些"}},
		{"的", []string{"时候", "话", "人"}},
	} {
		got := eng.Associate(tc.prev)
		if !assocHasAny(got, 5, tc.wantAny...) {
			t.Errorf("Associate(%q) top5=%v, want conversational continuation from %v", tc.prev, assocWords(got, 5), tc.wantAny)
		}
	}
}

func buildMinimalIMCAv2ForTest() []byte {
	// Strictly UTF-8 sorted words: 1="今天" (e4 bb 8a e5 a4 a9), 2="天气" (e5 a4 a9 e6 b0 94), 3="很好" (e5 be 88 e5 a5 bd), 4="预报" (e9 a2 84 e6 8a a5)
	words := []string{"今天", "天气", "很好", "预报"}
	var wordBlob []byte
	wordOffs := make([]uint32, len(words)+2)
	var fbCounts [256]uint32
	for i, w := range words {
		wid := i + 1
		wordOffs[wid] = uint32(len(wordBlob))
		wordBlob = append(wordBlob, w...)
		fbCounts[w[0]]++
	}
	wordOffs[len(words)+1] = uint32(len(wordBlob))

	var fbDir [257]uint32
	curID := uint32(1)
	for b := 0; b < 256; b++ {
		fbDir[b] = curID
		curID += fbCounts[b]
	}
	fbDir[256] = curID

	// Bigrams: 1("今天") -> [(2 "天气", 1800), (3 "很好", 900)], 2("天气") -> [(4 "预报", 2100)]
	biOffs := []uint32{0, 0, 2, 3, 3, 3}
	var biEnt []byte
	for _, e := range [][2]uint32{{2, 1800}, {3, 900}, {4, 2100}} {
		biEnt = binary.LittleEndian.AppendUint32(biEnt, e[0])
		biEnt = binary.LittleEndian.AppendUint16(biEnt, uint16(e[1]))
	}

	// Trigrams: (1 "今天", 2 "天气") -> [(4 "预报", 2500), (3 "很好", 1900)]
	triKeys := []uint64{(uint64(1) << 32) | uint64(2)}
	triOffs := []uint32{0, 2}
	var triEnt []byte
	for _, e := range [][2]uint32{{4, 2500}, {3, 1900}} {
		triEnt = binary.LittleEndian.AppendUint32(triEnt, e[0])
		triEnt = binary.LittleEndian.AppendUint16(triEnt, uint16(e[1]))
	}

	var buf []byte
	buf = append(buf, []byte(imcaMagic)...)
	buf = binary.LittleEndian.AppendUint32(buf, imcaVersion2)
	buf = binary.LittleEndian.AppendUint32(buf, uint32(len(words)))
	buf = binary.LittleEndian.AppendUint32(buf, 3)
	buf = binary.LittleEndian.AppendUint32(buf, 1)
	buf = binary.LittleEndian.AppendUint32(buf, 2)
	buf = binary.LittleEndian.AppendUint32(buf, uint32(len(wordBlob)))
	buf = binary.LittleEndian.AppendUint32(buf, imcaFlagUTF8Sorted)
	for _, k := range triKeys {
		buf = binary.LittleEndian.AppendUint64(buf, k)
	}
	for _, d := range fbDir {
		buf = binary.LittleEndian.AppendUint32(buf, d)
	}
	for _, o := range wordOffs {
		buf = binary.LittleEndian.AppendUint32(buf, o)
	}
	for _, o := range biOffs {
		buf = binary.LittleEndian.AppendUint32(buf, o)
	}
	for _, o := range triOffs {
		buf = binary.LittleEndian.AppendUint32(buf, o)
	}
	buf = append(buf, biEnt...)
	buf = append(buf, triEnt...)
	buf = append(buf, wordBlob...)
	return buf
}

func TestAssocTableV2ZeroAllocAndClose(t *testing.T) {
	raw := buildMinimalIMCAv2ForTest()
	tbl, err := ParseAssocTable(raw)
	if err != nil {
		t.Fatalf("ParseAssocTable(v2): %v", err)
	}
	if sc := tbl.BigramScore("今天", "天气"); sc != 1800 {
		t.Fatalf("BigramScore(今天, 天气) = %d, want 1800", sc)
	}
	if sc := tbl.TrigramScore("今天", "天气", "预报"); sc != 2500 {
		t.Fatalf("TrigramScore(今天, 天气, 预报) = %d, want 2500", sc)
	}
	bi := tbl.Bigrams("今天")
	if len(bi) != 2 || bi[0].Word != "天气" || bi[1].Word != "很好" {
		t.Fatalf("Bigrams(今天) = %+v", bi)
	}
	tri := tbl.Trigrams("今天", "天气")
	if len(tri) != 2 || tri[0].Word != "预报" || tri[1].Word != "很好" {
		t.Fatalf("Trigrams(今天, 天气) = %+v", tri)
	}

	allocs := testing.AllocsPerRun(50, func() {
		_ = tbl.BigramScore("今天", "很好")
		_ = tbl.BigramScore("今天", "不存在")
		_ = tbl.TrigramScore("今天", "天气", "很好")
		tbl.ForEachBigram("今天", func(w string, sc uint16) bool { return true })
		tbl.ForEachTrigram("今天", "天气", func(w string, sc uint16) bool { return true })
	})
	if allocs != 0 {
		t.Fatalf("IMCA v2 query allocs = %v, want 0", allocs)
	}

	if err := tbl.Close(); err != nil {
		t.Fatalf("Close #1: %v", err)
	}
	if err := tbl.Close(); err != nil {
		t.Fatalf("Close #2: %v", err)
	}
	// Heap-cloned Bigrams result before Close remains readable; post-Close lookups return 0/nil.
	if bi[0].Word != "天气" {
		t.Fatalf("Bigrams word mutated after Close: %q", bi[0].Word)
	}
	if tbl.BigramScore("今天", "天气") != 0 || tbl.Bigrams("今天") != nil {
		t.Fatal("expected zero/nil results after AssocTable.Close()")
	}
}

func TestAssocTableStagedV2FullParity(t *testing.T) {
	v1Path := "../dicts/imecore_assoc.bin"
	v2Path := "/tmp/perf-dicts/imecore_assoc.bin"
	t1, err1 := LoadAssocTable(v1Path)
	if err1 != nil {
		t.Skipf("v1 assoc not available: %v", err1)
	}
	defer t1.Close()
	t2, err2 := LoadAssocTable(v2Path)
	if err2 != nil {
		t.Skipf("staged v2 assoc not available: %v", err2)
	}
	defer t2.Close()

	if t1.wordCount != t2.wordCount || t1.biCount != t2.biCount || t1.triKeyCount != t2.triKeyCount {
		t.Fatalf("counts mismatch: v1=(%d,%d,%d) v2=(%d,%d,%d)",
			t1.wordCount, t1.biCount, t1.triKeyCount, t2.wordCount, t2.biCount, t2.triKeyCount)
	}
	for id := 1; id <= t2.wordCount; id += 53 {
		w1, ok1 := t1.wordByIDView(id)
		w2, ok2 := t2.wordByIDView(id)
		if !ok1 || !ok2 || w1 != w2 {
			t.Fatalf("word[%d] mismatch: v1=%q v2=%q", id, w1, w2)
		}
		b1 := t1.Bigrams(w1)
		b2 := t2.Bigrams(w1)
		if len(b1) != len(b2) {
			t.Fatalf("Bigrams(%q) len mismatch: %d vs %d", w1, len(b1), len(b2))
		}
		for i := range b1 {
			if b1[i] != b2[i] {
				t.Fatalf("Bigrams(%q)[%d] mismatch: %+v vs %+v", w1, i, b1[i], b2[i])
			}
			if got := t2.BigramScore(w1, b1[i].Word); got != b1[i].Score {
				t.Fatalf("BigramScore(%q, %q) = %d, want %d", w1, b1[i].Word, got, b1[i].Score)
			}
		}
	}
	checkedTri := 0
	for k := 0; k < t2.triKeyCount; k += 197 {
		key64 := binary.LittleEndian.Uint64(t2.v2TriKeys[k*8:])
		w1, ok1 := t2.wordByIDView(int(key64 >> 32))
		w2, ok2 := t2.wordByIDView(int(uint32(key64)))
		if !ok1 || !ok2 {
			t.Fatalf("invalid trigram key[%d]=(%d,%d)", k, key64>>32, uint32(key64))
		}
		tr1 := t1.Trigrams(w1, w2)
		tr2 := t2.Trigrams(w1, w2)
		if len(tr1) != len(tr2) || len(tr2) == 0 {
			t.Fatalf("Trigrams(%q, %q) len mismatch: v1=%d v2=%d", w1, w2, len(tr1), len(tr2))
		}
		for i := range tr1 {
			if tr1[i] != tr2[i] {
				t.Fatalf("Trigrams(%q, %q)[%d] mismatch: %+v vs %+v", w1, w2, i, tr1[i], tr2[i])
			}
			s1 := t1.TrigramScore(w1, w2, tr1[i].Word)
			s2 := t2.TrigramScore(w1, w2, tr2[i].Word)
			if s1 != s2 || s2 != tr2[i].Score {
				t.Fatalf("TrigramScore(%q, %q, %q) = (v1=%d, v2=%d), want %d", w1, w2, tr1[i].Word, s1, s2, tr2[i].Score)
			}
		}
		checkedTri++
	}
	if checkedTri == 0 {
		t.Fatal("expected non-empty trigram table in staged IMCA v2")
	}
}

func TestAssocTableMalformedHugeCountsNoOOM(t *testing.T) {
	// Exact 38-byte IMCA v1 reproducer with untrusted triCount = 50_000_000 / 0x7FFFFFFF:
	// Header(24B) + 1 word (2B: len=1, 'a') + biOffsets (3*4B = 12B) = 38B.
	make38B := func(wcnt, bicnt, tricnt uint32) []byte {
		var b []byte
		b = append(b, []byte(imcaMagic)...)
		b = binary.LittleEndian.AppendUint32(b, imcaVersion1)
		b = binary.LittleEndian.AppendUint32(b, wcnt)
		b = binary.LittleEndian.AppendUint32(b, bicnt)
		b = binary.LittleEndian.AppendUint32(b, tricnt)
		b = binary.LittleEndian.AppendUint32(b, 0)
		b = append(b, 1, 'a')
		for i := 0; i < 3; i++ {
			b = binary.LittleEndian.AppendUint32(b, 0)
		}
		return b
	}

	malformed := [][]byte{
		nil,
		{},
		[]byte("IM"),
		[]byte("IMCA"),
		make38B(1, 0, 50_000_000),
		make38B(1, 0, 0x7FFFFFFF),
		make38B(0x7FFFFFFF, 0, 0),
		make38B(1, 0x7FFFFFFF, 0),
	}
	// Also test huge counts in a 32-byte IMCA v2 header
	var v2Bad []byte
	v2Bad = append(v2Bad, []byte(imcaMagic)...)
	v2Bad = binary.LittleEndian.AppendUint32(v2Bad, imcaVersion2)
	v2Bad = binary.LittleEndian.AppendUint32(v2Bad, 1_000_000)
	v2Bad = binary.LittleEndian.AppendUint32(v2Bad, 0x7FFFFFFF)
	v2Bad = binary.LittleEndian.AppendUint32(v2Bad, 0x7FFFFFFF)
	v2Bad = binary.LittleEndian.AppendUint32(v2Bad, 0x7FFFFFFF)
	v2Bad = binary.LittleEndian.AppendUint32(v2Bad, 100)
	v2Bad = binary.LittleEndian.AppendUint32(v2Bad, imcaFlagUTF8Sorted)
	malformed = append(malformed, v2Bad)

	for i, buf := range malformed {
		if _, err := ParseAssocTable(buf); err == nil {
			t.Fatalf("case %d: expected error on malformed IMCA input (len=%d)", i, len(buf))
		}
	}

	hugeTri := make38B(1, 0, 0x7FFFFFFF)
	if allocs := testing.AllocsPerRun(20, func() {
		_, _ = ParseAssocTable(hugeTri)
	}); allocs > 5 {
		t.Fatalf("huge triCount error path allocated %v objects, want <= 5 (no pre-alloc)", allocs)
	}
}

func TestAssociateMultiCharSuffixFallbackAndDiversity(t *testing.T) {
	eng := loadDictsEngine(t)

	// Multi-character compound phrases whose full string has only a few phrase
	// suffixes (and 0 direct IMCA hits) should still surface rich suffix-backed
	// continuations instead of starving at 2 candidates.
	oss := eng.Associate("开源项目")
	if len(oss) < 8 {
		t.Fatalf("Associate(开源项目) returned only %d candidates (%v), want >= 8", len(oss), assocWords(oss, len(oss)))
	}
	if !assocHasAny(oss, 10, "的", "建设", "管理", "实施") {
		t.Errorf("Associate(开源项目) top10=%v, want suffix-backed continuations from 项目", assocWords(oss, 10))
	}

	// Domain-specific exact phrase suffixes (机器学习 -> 算法/系统/模型) must remain
	// prioritized over generic suffix fallback continuations.
	ml := eng.Associate("机器学习")
	if len(ml) < 8 || !assocHasAny(ml, 5, "算法", "系统", "模型") {
		t.Fatalf("Associate(机器学习) top8=%v, want domain-specific continuations in top5", assocWords(ml, 8))
	}

	// Unit-test diversifyAssocRanked: preserves top-1 and caps 3rd+ 3-rune clones
	// sharing an identical 2-rune prefix behind distinct continuations.
	ranked := []assocScored{
		{word: "人民政府", score: 6000, cost: -6000},
		{word: "人民代表", score: 5900, cost: -5900},
		{word: "人民群众", score: 5800, cost: -5800},
		{word: "人民银行", score: 5700, cost: -5700},
		{word: "发展战略", score: 5600, cost: -5600},
		{word: "经济建设", score: 5500, cost: -5500},
	}
	diversifyAssocRanked(ranked, 6)
	if ranked[0].word != "人民政府" || ranked[1].word != "人民代表" {
		t.Fatalf("diversifyAssocRanked altered top-2: %+v", ranked)
	}
	if ranked[2].word != "发展战略" || ranked[3].word != "经济建设" {
		t.Fatalf("diversifyAssocRanked did not demote 3rd/4th 人民* clones: %v", []string{ranked[0].word, ranked[1].word, ranked[2].word, ranked[3].word, ranked[4].word, ranked[5].word})
	}
}





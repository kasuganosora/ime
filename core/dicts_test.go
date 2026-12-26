package imecore

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func buildMinimalIMCD() []byte {
	var buf []byte
	buf = append(buf, []byte("IMCD")...)
	buf = binary.LittleEndian.AppendUint32(buf, 1) // version
	buf = binary.LittleEndian.AppendUint32(buf, 2) // sylCount
	buf = binary.LittleEndian.AppendUint32(buf, 2) // entryCount

	// Syllable table: 0="ni", 1="hao"
	buf = append(buf, 2, 'n', 'i')
	buf = append(buf, 3, 'h', 'a', 'o')

	// Entry 0: "你" [0], rawCost=500, bigramID=1
	w0 := []byte("你")
	buf = append(buf, byte(len(w0)))
	buf = append(buf, w0...)
	buf = append(buf, 1)
	buf = binary.LittleEndian.AppendUint16(buf, 0)
	buf = binary.LittleEndian.AppendUint16(buf, 500)
	buf = binary.LittleEndian.AppendUint32(buf, 1)

	// Entry 1: "你好" [0, 1], rawCost=460, bigramID=2
	w1 := []byte("你好")
	buf = append(buf, byte(len(w1)))
	buf = append(buf, w1...)
	buf = append(buf, 2)
	buf = binary.LittleEndian.AppendUint16(buf, 0)
	buf = binary.LittleEndian.AppendUint16(buf, 1)
	buf = binary.LittleEndian.AppendUint16(buf, 460)
	buf = binary.LittleEndian.AppendUint32(buf, 2)
	return buf
}

func buildMinimalIMCB() []byte {
	var buf []byte
	buf = append(buf, []byte("IMCB")...)
	buf = binary.LittleEndian.AppendUint32(buf, 1)   // version
	buf = binary.LittleEndian.AppendUint32(buf, 2)   // maxWordID
	buf = binary.LittleEndian.AppendUint32(buf, 1)   // entryCount
	buf = binary.LittleEndian.AppendUint16(buf, 400) // fallbackCost
	neg50 := int16(-50)
	buf = binary.LittleEndian.AppendUint16(buf, uint16(neg50))
	buf = binary.LittleEndian.AppendUint32(buf, 0) // reserved

	// offsets for maxWordID+2 = 4 buckets: prevID=0 empty, prevID=1 has [0..1), prevID=2 empty
	for _, off := range []uint32{0, 0, 1, 1} {
		buf = binary.LittleEndian.AppendUint32(buf, off)
	}
	// edge: prevID=1 -> curID=2, cost=-50
	buf = binary.LittleEndian.AppendUint32(buf, 2)
	buf = binary.LittleEndian.AppendUint16(buf, uint16(neg50))
	return buf
}

func buildMinimalIMCM() []byte {
	var buf []byte
	buf = append(buf, []byte("IMCM")...)
	buf = binary.LittleEndian.AppendUint32(buf, 1)
	buf = binary.LittleEndian.AppendUint32(buf, MLPInputDim)
	buf = binary.LittleEndian.AppendUint32(buf, mlpHiddenDim)
	buf = binary.LittleEndian.AppendUint32(buf, mlpHiddenDim)
	buf = binary.LittleEndian.AppendUint32(buf, imcmFlagRichFeatures)

	totalFloats := mlpHiddenDim*MLPInputDim + mlpHiddenDim + mlpHiddenDim*mlpHiddenDim + mlpHiddenDim + (mlpHiddenDim + MLPInputDim)
	for i := 0; i < totalFloats; i++ {
		val := float32(0)
		// Put a deterministic weight on the wide feature f[0] (in w2[mlpHiddenDim+0])
		if i == totalFloats-MLPInputDim {
			val = 1.5
		}
		buf = binary.LittleEndian.AppendUint32(buf, math.Float32bits(val))
	}
	return buf
}

func TestNativeBinaryFormatsRoundtripAndMalformed(t *testing.T) {
	// Valid IMCB
	bg, err := ParseBigram(buildMinimalIMCB())
	if err != nil {
		t.Fatalf("ParseBigram(IMCB): %v", err)
	}
	if got := bg.BigramCostByID(1, 2); got != -50 {
		t.Fatalf("bg.BigramCostByID(1,2) = %v, want -50", got)
	}
	if got := bg.BigramCostByID(1, 99); got != 400 {
		t.Fatalf("bg.BigramCostByID(1,99) = %v, want 400", got)
	}
	if bg.minCost != -50 {
		t.Fatalf("bg.minCost = %v, want -50", bg.minCost)
	}

	// Valid IMCD
	d := NewDict()
	d.SetBigram(bg)
	n, err := ParseNativeDict(buildMinimalIMCD(), d, bg)
	if err != nil {
		t.Fatalf("ParseNativeDict: %v", err)
	}
	if n != 2 {
		t.Fatalf("ParseNativeDict loaded %d, want 2", n)
	}
	if id, ok := bg.WordID("你好"); !ok || id != 2 {
		t.Fatalf("WordID(你好) = (%d, %v), want (2, true)", id, ok)
	}
	entries := d.lookup([]string{"ni", "hao"}, false, false)
	if len(entries) != 1 || entries[0].Word != "你好" {
		t.Fatalf("Lookup(ni hao) = %+v, want [你好]", entries)
	}

	// Valid IMCM
	tmp := t.TempDir()
	mlpPath := filepath.Join(tmp, "rerank.bin")
	if err := os.WriteFile(mlpPath, buildMinimalIMCM(), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := LoadMLP(mlpPath)
	if err != nil {
		t.Fatalf("LoadMLP(IMCM): %v", err)
	}
	var feat [MLPInputDim]float32
	feat[0] = 2.0
	if got := m.scoreArray(&feat); math.Abs(float64(got-3.0)) > 1e-5 {
		t.Fatalf("IMCM scoreArray = %v, want 3.0", got)
	}
	if !m.isRichNative() {
		t.Fatalf("expected IMCM flags=1 to enable isRichNative()")
	}

	// Malformed inputs must fail cleanly without panicking
	if _, err := ParseNativeDict([]byte("IMCD"), NewDict(), nil); err == nil {
		t.Fatal("expected error for truncated IMCD")
	}
	if _, err := ParseNativeDict([]byte("BADM0000000000000000"), NewDict(), nil); err == nil {
		t.Fatal("expected error for bad IMCD magic")
	}
	if _, err := ParseBigram([]byte("IMCB\x01\x00\x00\x00short")); err == nil {
		t.Fatal("expected error for truncated IMCB")
	}
	badMlp := filepath.Join(tmp, "bad_mlp.bin")
	_ = os.WriteFile(badMlp, []byte("IMCMtruncated"), 0o644)
	if _, err := LoadMLP(badMlp); err == nil {
		t.Fatal("expected error for truncated IMCM")
	}
}

func TestDictsEndToEndAccuracyAndConcurrency(t *testing.T) {
	eng := loadRealEngine(t)
	n := eng.Stats().DictEntries
	if n < 500000 {
		t.Fatalf("expected >= 500k entries in dicts, got %d", n)
	}
	if !eng.Stats().HasMLP {
		t.Fatalf("expected dicts/imecore_rerank.bin to load and enable MLP")
	}

	cases := []struct {
		pinyin string
		want   string
	}{
		{"nihao", "你好"},
		{"zhongguo", "中国"},
		{"beijingdaxue", "北京大学"},
		{"rengongzhineng", "人工智能"},
		{"jintiantianqihenhao", "今天天气很好"},
		{"hulue", "忽略"},
		{"hulve", "忽略"},
		{"dayuyanmoxing", "大语言模型"},
		{"yunyuansheng", "云原生"},
		{"zhinengti", "智能体"},
		{"wodeshili", "我的实力"},
		{"xianzaijidianzhongle", "现在几点钟了"},
		{"zhidao", "知道"},
		{"zheshi", "这是"},
		{"yizhi", "一直"},
		{"renwu", "任务"},
		{"sishi", "四十"},
		{"shisi", "十四"},
		{"shiba", "是吧"},
		{"shenmo", "什么"},
		{"zenmo", "怎么"},
		{"chengdu", "成都"},
		{"nali", "哪里"},
		{"zaina", "在哪"},
		{"caigou", "采购"},
		{"haoma", "号码"},
		{"wandian", "晚点"},
		{"nizainali", "你在哪里"},
		{"mingtianqubeijing", "明天去北京"},
		{"zongwen", "中文"},
		{"jintianyouyu", "今天有雨"},
		{"womenxianzuoceshi", "我们先做测试"},
		{"mafannibangwokanxia", "麻烦你帮我看下"},
		{"woxiangdingyizhanghuochepiao", "我想订一张火车票"},
		{"chuanyi", "穿衣"},
		{"chuangyi", "创意"},
		{"douyin", "抖音"},
		{"nixian", "你先"},
		{"shifu", "师傅"},
		{"zainali", "在哪里"},
		{"jingdong", "京东"},
		{"danyuan", "单元"},
		{"jinri", "今日"},
		{"xiaosi", "笑死"},
		{"burenshi", "不认识"},
		{"yede", "也得"},
		{"jiude", "就得"},
		{"henjinji", "很紧急"},
		{"zhexian", "折现"},
		{"zhexiang", "这项"},
		{"zhexianggongzuohenjinji", "这项工作很紧急"},
		{"xiayibuwomenduiqi", "下一步我们对齐"},
		{"wangluolianjieshibai", "网络连接失败"},
		{"youbushi", "又不是"},
		{"xianzai", "现在"},
		{"yijing", "已经"},
		{"qita", "其他"},
		{"zhuanpiao", "专票"},
		{"huiyishijian", "会议时间"},
	}

	for _, tc := range cases {
		cands := eng.Convert(tc.pinyin)
		if len(cands) == 0 {
			t.Errorf("Convert(%q) returned 0 candidates", tc.pinyin)
			continue
		}
		if cands[0].Word != tc.want {
			t.Errorf("Convert(%q) top1 = %q, want %q (top3=%q)", tc.pinyin, cands[0].Word, tc.want, topWords(cands, 3))
		}
	}

	// Verify tail ranking cleanliness (no rare CJK-Ext-B characters promoted into top-5)
	for _, q := range []string{"nihao", "zhongguo", "beijingdaxue", "wodeshili"} {
		cands := eng.Convert(q)
		lim := 5
		if len(cands) < lim {
			lim = len(cands)
		}
		for i := 0; i < lim; i++ {
			for _, r := range cands[i].Word {
				if r > 0x9FFF {
					t.Errorf("Convert(%q) rank %d %q contains rare CJK-Ext rune U+%X", q, i+1, cands[i].Word, r)
				}
			}
		}
	}

	// Verify ExtractAlignedSamples aligns with engine decoding
	samples := eng.ExtractAlignedSamples("nihao", 10)
	if len(samples) == 0 || samples[0].Word != "你好" {
		t.Fatalf("ExtractAlignedSamples(nihao) unexpected result: len=%d", len(samples))
	}

	// Concurrent decode safety under -race with MLP enabled
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				tc := cases[(id+i)%len(cases)]
				cands := eng.Convert(tc.pinyin)
				if len(cands) == 0 || cands[0].Word != tc.want {
					t.Errorf("concurrent Convert(%q) mismatch: got %v want %q", tc.pinyin, topWords(cands, 1), tc.want)
				}
			}
		}(g)
	}
	wg.Wait()
}

func topWords(cands []Candidate, k int) []string {
	if len(cands) < k {
		k = len(cands)
	}
	out := make([]string, k)
	for i := 0; i < k; i++ {
		out[i] = cands[i].Word
	}
	return out
}

func TestDictsDec25VocabularySingleSyllableAndMonotonicTail(t *testing.T) {
	eng := loadRealEngineWithMLP(t)
	defer eng.SetRerankEnabled(false)

	top1Cases := []struct {
		pinyin string
		want   string
	}{
		// Single-syllable heads (must never be stolen by 2-syllable splits)
		{"tian", "天"},
		{"lian", "连"},
		{"yuan", "原"},
		{"yue", "越"},
		{"jue", "觉"},
		{"tuan", "团"},
		{"lia", "俩"},
		{"zhuai", "拽"},
		{"rua", "挼"},
		{"chua", "欻"},
		{"hm", "嗯"},
		// Linux / IBus / developer / AI / place / modern supplement
		{"kaiyuan", "开源"},
		{"jianpin", "简拼"},
		{"siyao", "私钥"},
		{"xianliu", "限流"},
		{"yunwei", "运维"},
		{"gaojing", "告警"},
		{"jiemi", "解密"},
		{"xiangliang", "向量"},
		{"zhangliang", "张量"},
		{"chihua", "池化"},
		{"minglinghang", "命令行"},
		{"minglingxing", "命令行"},
		{"dongguanshi", "东莞市"},
		{"gaodeditu", "高德地图"},
		{"lanlvfabu", "蓝绿发布"},
		{"wentibuda", "问题不大"},
		{"xiexiela", "谢谢啦"},
		{"wentibud", "问题不大"},
		{"dongguans", "东莞市"},
		// lu/nu -> lv/nv habit typing
		{"luyou", "路由"},
		{"quluyou", "去旅游"},
		{"luse", "绿色"},
		{"falu", "法律"},
		{"xiaolu", "效率"},
		{"gailu", "概率"},
		{"pinlu", "频率"},
		{"fenbianlu", "分辨率"},
		{"nuhai", "女孩"},
		{"nushi", "女士"},
		{"nuren", "女人"},
		{"nupengyou", "女朋友"},
		{"nusheng", "女生"},
	}
	for _, tc := range top1Cases {
		got := eng.Convert(tc.pinyin)
		if len(got) == 0 || got[0].Word != tc.want {
			t.Errorf("Convert(%q) top1 = %v, want %q", tc.pinyin, topWords(got, 4), tc.want)
		}
	}

	if r := candidateRank(eng.Convert("luyou"), "旅游"); r == 0 || r > 3 {
		t.Errorf("Convert(luyou) 旅游 rank = %d, want 2..3 (top5=%v)", r, topWords(eng.Convert("luyou"), 5))
	}

	// Verify frequency-monotonic MLP tail ordering (common #2/#3 homophones never demoted below rare tail words)
	yc := eng.Convert("yanchi")
	rYanci, rYanchiRare := candidateRank(yc, "言辞"), candidateRank(yc, "妍媸")
	if rYanci == 0 || (rYanchiRare > 0 && rYanci > rYanchiRare) {
		t.Errorf("Convert(yanchi) inverted common 言辞(%d) below rare 妍媸(%d): %v", rYanci, rYanchiRare, topWords(yc, 6))
	}
	if r := candidateRank(eng.Convert("zhishi"), "指示"); r == 0 || r > 5 {
		t.Errorf("Convert(zhishi) 指示 rank = %d, want <= 5 (top5=%v)", r, topWords(eng.Convert("zhishi"), 5))
	}
	if r := candidateRank(eng.Convert("shishi"), "实施"); r == 0 || r > 5 {
		t.Errorf("Convert(shishi) 实施 rank = %d, want <= 5 (top5=%v)", r, topWords(eng.Convert("shishi"), 5))
	}

	// Context disambiguation on >=2-syllable homophones
	for _, ctxTC := range []struct {
		py, ctx, want string
	}{
		{"biancheng", "学习", "编程"},
		{"youyong", "去", "游泳"},
		{"huifu", "数据", "恢复"},
		{"renshi", "公司", "人事"},
	} {
		got := eng.ConvertWithContext(ctxTC.py, ctxTC.ctx)
		if len(got) == 0 || got[0].Word != ctxTC.want {
			t.Errorf("ConvertWithContext(%q, %q) top1 = %v, want %q", ctxTC.py, ctxTC.ctx, topWords(got, 4), ctxTC.want)
		}
	}
}

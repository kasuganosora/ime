package imecore

// features_test.go — 101 维特征提取器的逐维断言。

import (
	"math"
	"testing"
)

// docRankUniform：等距分位折算的通用公式 —— key 在 [lo,hi] 上均匀 N 个分位点中
// 的归一 rank（0..N−1）。与实现不共享任何函数。
func docRankUniform(key, lo, hi, N int) float64 {
	if key < lo {
		key = lo
	}
	if key > hi {
		key = hi
	}
	return float64(key-lo) / float64(hi-lo) * float64(N-1)
}

func docTurnSysFreq(rawCost int) float32 {
	if rawCost < 0 {
		rawCost = 0
	}
	rank := docRankUniform(rawCost, sysFreqLo, sysFreqHi, sysFreqN)
	return float32(1.0 - rank/float64(sysFreqN))
}

// docTurnCorpusFreq 复算 (rank+1)/(N+1)（f[23]/f[92..96]）。
func docTurnCorpusFreq(freq int) float32 {
	if freq <= 0 {
		return 0
	}
	rank := docRankUniform(freq, corpusFreqLo, corpusFreqHi, corpusFreqN)
	return float32((rank + 1) / float64(corpusFreqN+1))
}

// 钳位到值域上界后 rank = n−1 ⇒ 值 = n/(n+1)，不是 1。
func docTurnUserScreenCount(cnt int) float32 {
	if cnt <= 0 {
		return 0
	}
	rank := docRankUniform(cnt, userScreenLo, userScreenHi, userScreenN)
	return float32((rank + 1) / float64(userScreenN+1))
}

// docTurnSylCount 复算 f[24] 表查找：表 {1,2,3,4,5,36} 视作 6 个桶
// rank = key 所落桶的下标（0..5），值 = (rank+1)/(N+1)，N=6；key<=0 → 0
//
//	key=1 → 桶 0 → 1/7；key=2..5 → 精确桶 → 2/7..5/7；
//	key=6..36 → 36 兜底桶（下标 5）→ 6/7；key>36 → 同桶 → 6/7。
//
// 「二分表 → (rank+1)/(N+1)；key==0→0」，未钉死二分变体。若按 upper_bound
// 「1 音节默认 0.286=2/7」即该读法；若按 lower_bound/兜底桶读，key=1 → 1/7。
// 本仓库（features.go rankTable 注释「第一个 > key 的下标 − 1」与 turnSylCount
// 的 36 兜底分支）统一按后者实现；该维为 B 级【推断】维，两种读法单调方向
// 完全一致、仅差一档。测试按实现约定复算，并把该分歧作为开放项写明——
func docTurnSylCount(n int) float32 {
	if n <= 0 {
		return 0
	}
	buckets := []int{1, 2, 3, 4, 5, 36}
	for i, v := range buckets {
		if n <= v {
			return float32(i+1) / 7.0
		}
	}
	return 6.0 / 7.0 // > 36：归入 36 兜底桶
}

// near：浮点比较（1e-9 对公式复算，1e-6 对浮点累加次序敏感的场景）。
func near(a, b float32, tol float64) bool {
	return math.Abs(float64(a-b)) <= tol
}

// --- 1. 维度恒为 101 ---

func TestFeatureDimAlways101(t *testing.T) {
	if featDim != 101 || MLPInputDim != 101 {
		t.Fatalf("featDim=%d MLPInputDim=%d, want 101/101", featDim, MLPInputDim)
	}
	for _, e := range []*FeatEntry{
		{},
		{Word: "你", Pinyin: "ni", RuneCount: 1, SylCount: 1},
		{Word: "今天天气", Pinyin: "jin tian tian qi", Src: 0, RuneCount: 4, SylCount: 4, RawCost: 600, PathCosts: []int{600, 700, 800, 900, 1000}, UserCount: 7},
	} {
		f := buildFeatures(e, &featContext{nCand: 3})
		if len(f) != 101 {
			t.Fatalf("buildFeatures(%+v) dim = %d, want 101", *e, len(f))
		}
	}
	for _, n := range []int{0, 1, 5, 6, 100} {
		f := buildFeatures(&FeatEntry{Word: "你", Pinyin: "ni", RuneCount: 1, SylCount: 1}, &featContext{nCand: n})
		if len(f) != 101 {
			t.Fatalf("nCand=%d dim = %d, want 101", n, len(f))
		}
	}
}

func TestFeatureKeyboardTypeOneHot(t *testing.T) {
	f := buildFeatures(&FeatEntry{Word: "你", Pinyin: "ni", RuneCount: 1, SylCount: 1}, &featContext{})
	if f[0] != 1.0 {
		t.Fatalf("f[0] = %v, want 1.0", f[0])
	}
	if f[1] != 0 {
		t.Fatalf("f[1] = %v, want 0", f[1])
	}
}

func TestFeatureWordLengthDim(t *testing.T) {
	cases := []struct {
		runes int
		want  float32
	}{
		{1, 0.0},   // (1−1)×0.2 = 0
		{2, 0.2},   // (2−1)×0.2
		{3, 0.4},   // (3−1)×0.2
		{6, 1.0},   // (6−1)×0.2 = 1.0（钳位）
		{10, 1.0},  // 钳位
		{100, 1.0}, // 钳位
	}
	for _, c := range cases {
		f := buildFeatures(&FeatEntry{Word: "长词", Pinyin: "chang ci", RuneCount: c.runes, SylCount: 2}, &featContext{})
		got := f[featWordLen]
		if !near(got, c.want, 1e-9) {
			t.Errorf("f[2](RuneCount=%d) = %.9g, want %.9g", c.runes, got, c.want)
		}
	}
	// 负对照：词长 1 与 2 必须给出不同值（防「恒 0」式恒真）。
	a := buildFeatures(&FeatEntry{Word: "你", Pinyin: "ni", RuneCount: 1, SylCount: 1}, &featContext{})
	b := buildFeatures(&FeatEntry{Word: "你好", Pinyin: "ni hao", RuneCount: 2, SylCount: 2}, &featContext{})
	if a[featWordLen] == b[featWordLen] {
		t.Fatalf("f[2] not sensitive to RuneCount: %v == %v", a[featWordLen], b[featWordLen])
	}
}

// 未提供前文时保持 0；外层送入前文后按 rune 长度写入。
func TestFeatureContextLenDefault(t *testing.T) {
	f := buildFeatures(&FeatEntry{Word: "你", Pinyin: "ni", RuneCount: 1, SylCount: 1}, &featContext{})
	if f[featContextN] != 0 {
		t.Fatalf("f[3] = %v, want 0", f[featContextN])
	}
	f = buildFeatures(&FeatEntry{Word: "你", Pinyin: "ni", RuneCount: 1, SylCount: 1, ContextLen: 4}, &featContext{})
	if f[featContextN] != 0.4 {
		t.Fatalf("f[3] = %v, want 0.4 for context length 4", f[featContextN])
	}
}

// 负对照：不同 Src 取值均不得改变该组（Src 若被误映射到 bit，这组就会随 Src 摆动）。
func TestFeatureCandTypeOneHot(t *testing.T) {
	seen := map[float32]bool{}
	for _, src := range []int{0, 1, 2, -1} {
		f := buildFeatures(&FeatEntry{Word: "你", Pinyin: "ni", Src: src, RuneCount: 1, SylCount: 1}, &featContext{})
		for i := featSrcFirst; i < featSrcLast; i++ { // f4..f9
			if f[i] != 0 {
				t.Errorf("Src=%d f[%d] = %v, want 0", src, i, f[i])
			}
		}
		if f[featCandType] != 1.0 {
			t.Errorf("Src=%d f[10] = %v, want 1.0", src, f[featCandType])
		}
		seen[f[4]] = true
	}
	if len(seen) != 1 {
		t.Fatalf("f[4] varied with Src (%v): bit↔Src must stay unmapped", seen)
	}
}

// f[11..14]：用户伪时间。引擎无时间戳 → key=0。
// 负对照：UserCount 不得泄漏进时间戳族。
func TestFeatureUserPseudoTimeDefault(t *testing.T) {
	f := buildFeatures(&FeatEntry{Word: "你", Pinyin: "ni", RuneCount: 1, SylCount: 1, UserCount: 99}, &featContext{})
	for i := featUserTimeFirst; i <= featUserTimeLast; i++ {
		if f[i] != 0 {
			t.Fatalf("f[%d] = %v, want 0", i, f[i])
		}
	}
	f2 := buildFeatures(&FeatEntry{Word: "你", Pinyin: "ni", RuneCount: 1, SylCount: 1, UserCount: 0}, &featContext{})
	for i := featUserTimeFirst; i <= featUserTimeLast; i++ {
		if f[i] != f2[i] {
			t.Fatalf("f[%d] changed with UserCount (%v vs %v): timestamp dims must stay default", i, f[i], f2[i])
		}
	}
}

// 值域 1..131264，(rank+1)/(n+1)）。引擎来源 UserDict 使用次数。
//
//	cnt=1     → rank=0  → 1/388  = 0.0025773195…
//	cnt=131264（值域上界，钳位不改变值）→ rank=386 → 387/388 = 0.9974226…
//	cnt=200000 → 钳到 131264 → 同上 0.9974226…
//	cnt=0/-5  → key==0 → 0.0
//
// ⚠ 上轮锚点错误修正：旧期望「131264/200000 → 1」把值域钳位误当 rank 钳位。
// 表长 n=387 时公式的最大可达值是 (n−1+1)/(n+1)=n/(n+1)≈0.99742，**永不为 1**
// 有依据的行为契约）。
func TestFeatureUserScreenCountGroup(t *testing.T) {
	for _, c := range []struct {
		cnt  int
		want float32
	}{
		{1, float32(1) / 388},
		{2, docTurnUserScreenCount(2)},
		{131264, float32(387) / 388},
		{200000, float32(387) / 388}, // 钳到上界后仍为 n/(n+1)
		{0, 0},
		{-5, 0},
	} {
		f := buildFeatures(&FeatEntry{Word: "你", Pinyin: "ni", RuneCount: 1, SylCount: 1, UserCount: c.cnt}, &featContext{})
		for i := featUserScrBFirst; i <= featUserScrBLast; i++ {
			if !near(f[i], c.want, 1e-9) {
				t.Errorf("UserCount=%d f[%d] = %.9g, want %.9g", c.cnt, i, f[i], c.want)
			}
		}
		for i := featUserScrAFirst; i <= featUserScrALast; i++ {
			if !near(f[i], c.want, 1e-9) {
				t.Errorf("UserCount=%d f[%d] = %.9g, want %.9g", c.cnt, i, f[i], c.want)
			}
		}
	}
	// A/B 两组同源同值：引擎只有一个计数源。跨组对应关系是 f[19+j] ↔ f[15+j]。
	f := buildFeatures(&FeatEntry{Word: "你", Pinyin: "ni", RuneCount: 1, SylCount: 1, UserCount: 7}, &featContext{})
	for j := 0; j < 4; j++ {
		if f[featUserScrBFirst+j] != f[featUserScrAFirst+j] {
			t.Fatalf("f[%d]=%v != f[%d]=%v: A/B groups must share UserCount source",
				featUserScrBFirst+j, f[featUserScrBFirst+j], featUserScrAFirst+j, f[featUserScrAFirst+j])
		}
	}
	// 方向：次数越多分越大（分位方向契约）。
	lo := buildFeatures(&FeatEntry{Word: "a", Pinyin: "a", RuneCount: 1, SylCount: 1, UserCount: 3}, &featContext{})
	hi := buildFeatures(&FeatEntry{Word: "b", Pinyin: "b", RuneCount: 1, SylCount: 1, UserCount: 90000}, &featContext{})
	if !(lo[featUserScrBFirst] < hi[featUserScrBFirst]) {
		t.Fatalf("f[15] direction: cnt3=%v cnt90000=%v, want 3 < 90000", lo[featUserScrBFirst], hi[featUserScrBFirst])
	}
}

// 引擎无词频计数域，features.go 用 RawCost 反折近似（rawCostToFreq）。
//
// ⚠ 上轮锚点错误修正：RawCost=454 期望 0.995934963 是「未经过 rawCostToFreq 折算
// 直接代 freq=57305」的错位值。正确链路：454 → rawCostToFreq → 52673 →
// docTurnCorpusFreq(52673) = 0.9157601。两个公式各自正确，测试按完整链路复算。
func TestFeatureCorpusFreqDim(t *testing.T) {
	cases := []struct {
		rawCost int
		want    float32
	}{
		{454, docTurnCorpusFreq(rawCostToFreq(454))},
		{500, docTurnCorpusFreq(rawCostToFreq(500))},
		{2046, docTurnCorpusFreq(rawCostToFreq(2046))},
		{0, 0},
		{-7, 0}, // RawCost<0 → key==0 → 0（负值折算为「缺失」而非反向高频）
	}
	for _, c := range cases {
		f := buildFeatures(&FeatEntry{Word: "词", Pinyin: "ci", RuneCount: 1, SylCount: 1, RawCost: c.rawCost}, &featContext{})
		if !near(f[featCorpusFreq], c.want, 1e-9) {
			t.Errorf("f[23](RawCost=%d) = %.9g, want %.9g", c.rawCost, f[featCorpusFreq], c.want)
		}
	}
	// 单调方向：RawCost 越小（越常见）→ f23 越大。
	fa := buildFeatures(&FeatEntry{Word: "a", Pinyin: "a", RuneCount: 1, SylCount: 1, RawCost: 454}, &featContext{})
	fb := buildFeatures(&FeatEntry{Word: "b", Pinyin: "b", RuneCount: 1, SylCount: 1, RawCost: 1500}, &featContext{})
	if !(fa[featCorpusFreq] > fb[featCorpusFreq]) {
		t.Fatalf("f[23] direction: cost454=%v cost1500=%v, want cost454 > cost1500", fa[featCorpusFreq], fb[featCorpusFreq])
	}
	// 负对照：f[23] 与 f[25] 是两个不同维（同源不同变换），不能互抄。
	if fa[featCorpusFreq] == fa[featRawCost] {
		t.Fatalf("f[23]==f[25] (%v): corpus freq and raw-cost rank use different formulas", fa[featCorpusFreq])
	}
}

// f[24]：音节数表 {1,2,3,4,5,36}，(rank+1)/(N+1)，N=6（36 为兜底桶）。
// syl=1 → 1/7；syl=2/3/4/5 → 2/7..5/7；syl>=6 → 6/7；syl<=0 → 0。
// SylCount<=0 时按 len(strings.Fields(Pinyin)) 兜底。
func TestFeatureSylCountDim(t *testing.T) {
	for _, c := range []struct {
		syl  int
		want float32
	}{
		{1, float32(1) / 7},
		{2, float32(2) / 7},
		{3, float32(3) / 7},
		{4, float32(4) / 7},
		{5, float32(5) / 7},
		{6, float32(6) / 7},  // 落入 36 兜底桶（下标 5）
		{36, float32(6) / 7}, // 精确命中兜底桶
		{100, float32(6) / 7},
		{0, 0},  // key==0 且无 Pinyin 兜底 → 0（无音节候选无从查表）
		{-3, 0}, // key<0 同型早退
	} {
		// SylCount<=0 且 Pinyin 为空：无任何音节信息 → key==0 早退 → 0。
		// （注意：若 Pinyin 非空，buildFeatures 会按 Fields 兜底计音节数——
		// 该路径在下方单独断言，此处的空 Pinyin 才是纯 key==0 路径。）
		f := buildFeatures(&FeatEntry{Word: "词", Pinyin: "", RuneCount: 1, SylCount: c.syl}, &featContext{})
		if !near(f[featSylCount], c.want, 1e-9) {
			t.Errorf("f[24](SylCount=%d) = %.9g, want %.9g", c.syl, f[featSylCount], c.want)
		}
	}
	// 兜底：SylCount=0 且 Pinyin="jin tian" → 2 音节 → 2/7（不是 key==0 的 0 ——
	// 兜底发生在 key 计算层，验证 Pinyin→音节数的真实转换）。
	f := buildFeatures(&FeatEntry{Word: "今天", Pinyin: "jin tian", RuneCount: 2, SylCount: 0}, &featContext{})
	if !near(f[featSylCount], float32(2)/7, 1e-9) {
		t.Fatalf("f[24] Pinyin fallback = %.9g, want 2/7 (len(Fields(\"jin tian\")))", f[featSylCount])
	}
	// SylCount 优先于 Pinyin：显式 SylCount=3 → 3/7。
	f = buildFeatures(&FeatEntry{Word: "今天", Pinyin: "jin tian", RuneCount: 2, SylCount: 3}, &featContext{})
	if !near(f[featSylCount], float32(3)/7, 1e-9) {
		t.Fatalf("f[24] SylCount priority = %.9g, want 3/7", f[featSylCount])
	}
}

// 锚点：454 → 0.919294894（等距折算下的固定值）；314（值域下界）→ 1.0；
// 2046（上界）→ 1−639/640。
func TestFeatureSysFreq(t *testing.T) {
	for _, c := range []struct {
		rawCost int
		want    float32
	}{
		{454, 0.919294894},
		{314, docTurnSysFreq(314)},           // 值域下界 → 1 − 0/640 = 1.0
		{2046, docTurnSysFreq(2046)},         // 上界 → 1 − 639/640
		{0, docTurnSysFreq(sysFreqSentinel)}, // ≤0 → 2000 哨兵
		{-9, docTurnSysFreq(sysFreqSentinel)},
		{100, docTurnSysFreq(100)}, // 低于值域 → 钳到下界 314 → 1.0
	} {
		f := buildFeatures(&FeatEntry{Word: "词", Pinyin: "ci", RuneCount: 1, SylCount: 1, RawCost: c.rawCost}, &featContext{})
		if !near(f[featRawCost], c.want, 1e-9) {
			t.Errorf("f[25](RawCost=%d) = %.9g, want %.9g", c.rawCost, f[featRawCost], c.want)
		}
	}
	// 方向：越常见（小代价）分越高。
	fa := buildFeatures(&FeatEntry{Word: "a", Pinyin: "a", RuneCount: 1, SylCount: 1, RawCost: 500}, &featContext{})
	fb := buildFeatures(&FeatEntry{Word: "b", Pinyin: "b", RuneCount: 1, SylCount: 1, RawCost: 1900}, &featContext{})
	if !(fa[featRawCost] > fb[featRawCost]) {
		t.Fatalf("f[25] direction: cost500=%v cost1900=%v, want 500 > 1900", fa[featRawCost], fb[featRawCost])
	}
}

// f[26..54]：未确定语义维族（f26/f27/f28/f29/f30/f31..33/f34..46/f47..50/f51..54）。
// 字段误接进这些维（UserCount/RawCost/Src/PathCosts 全部就位），此处即红。
func TestFeatureUndeterminedDimsStayDefault(t *testing.T) {
	var dims []int
	dims = append(dims, featNegScore, featUserCntA, featUserCntB, featCtxRawCost, featSylTab)
	dims = append(dims, featRankA, featRankB, featRankC)
	for i := featScaleA; i <= featScaleK; i++ {
		dims = append(dims, i)
	}
	for i := featCloudCaFirst; i <= featCloudInLast; i++ {
		dims = append(dims, i)
	}
	if len(dims) != 29 {
		t.Fatalf("undetermined dim set size = %d, want 29", len(dims))
	}
	inputs := []*FeatEntry{
		{Word: "你", Pinyin: "ni", RuneCount: 1, SylCount: 1},
		{Word: "今天天气", Pinyin: "jin tian tian qi", Src: 0, RuneCount: 4, SylCount: 4, RawCost: 600, PathCosts: []int{600, 700, 800, 900, 1000}, UserCount: 42},
		{Word: "人工智能", Pinyin: "ren gong zhi neng", Src: 2, RuneCount: 4, SylCount: 4, RawCost: 1, PathCosts: []int{1, 2}, UserCount: 99999},
	}
	for di, e := range inputs {
		f := buildFeatures(e, &featContext{nCand: 7})
		for _, d := range dims {
			if f[d] != 0 {
				t.Errorf("input[%d] f[%d] = %v, want 0", di, d, f[d])
			}
		}
	}
}

func TestFeatureFlagDims(t *testing.T) {
	f := buildFeatures(&FeatEntry{Word: "你", Pinyin: "ni", RuneCount: 1, SylCount: 1}, &featContext{})
	if f[featFlagValid] != 1.0 {
		t.Fatalf("f[55] = %v, want 1.0", f[featFlagValid])
	}
	for i := featFlagFirst + 1; i <= featFlagLast; i++ {
		if f[i] != 0 {
			t.Fatalf("f[%d] = %v, want 0", i, f[i])
		}
	}
}

func TestFeatureCloudCtxDims(t *testing.T) {
	f := buildFeatures(&FeatEntry{Word: "你", Pinyin: "ni", RuneCount: 1, SylCount: 1}, &featContext{})
	if f[featCloudCtxCount] != 0 {
		t.Fatalf("f[60] = %v, want 0", f[featCloudCtxCount])
	}
	for i := featCloudCtxFirst; i <= featCloudCtxLast; i++ {
		if f[i] != 0 {
			t.Fatalf("f[%d] = %v, want 0", i, f[i])
		}
	}
}

// f[66..70]：云时间衰减。无云 → 默认 1.0。
// f[71..75]：其互补，无云 → 默认 0。
func TestFeatureCloudDecayDims(t *testing.T) {
	f := buildFeatures(&FeatEntry{Word: "你", Pinyin: "ni", RuneCount: 1, SylCount: 1}, &featContext{})
	for i := featCloudDecayFirst; i <= featCloudDecayLast; i++ {
		if f[i] != 1.0 {
			t.Fatalf("f[%d] = %v, want 1.0", i, f[i])
		}
	}
	for i := featCloudCompFirst; i <= featCloudCompLast; i++ {
		if f[i] != 0 {
			t.Fatalf("f[%d] = %v, want 0", i, f[i])
		}
	}
	if f[featCloudDecayFirst]+f[featCloudCompFirst] != 1.0 {
		t.Fatalf("f[66]+f[71] = %v, want 1.0", f[featCloudDecayFirst]+f[featCloudCompFirst])
	}
}

func TestFeatureSentCountDim(t *testing.T) {
	for _, c := range []struct{ n, want float64 }{
		{0, 0}, {1, 0.2}, {2, 0.4}, {3, 0.6}, {4, 0.8}, {5, 1.0}, {6, 1.0}, {100, 1.0},
	} {
		f := buildFeatures(&FeatEntry{Word: "你", Pinyin: "ni", RuneCount: 1, SylCount: 1}, &featContext{nCand: int(c.n)})
		if !near(f[featSentCount], float32(c.want), 1e-9) {
			t.Errorf("f[76](nCand=%v) = %.9g, want %.9g", c.n, f[featSentCount], c.want)
		}
	}
	// 边界专测：n=5 → 恰 1.0；n=6 → 仍 1.0（若误实现成 (n−5)/5 则 n=5 → 0）。
	if f := buildFeatures(&FeatEntry{}, &featContext{nCand: 5}); f[featSentCount] != 1.0 {
		t.Fatalf("f[76](n=5) = %v, want 1.0", f[featSentCount])
	}
}

// 负对照：UserCount 就位时也不得泄漏（若误把 UserCount 接进 f[77..81] 即红）。
func TestFeatureSentSrcDims(t *testing.T) {
	f := buildFeatures(&FeatEntry{Word: "你", Pinyin: "ni", RuneCount: 1, SylCount: 1, UserCount: 50000}, &featContext{nCand: 9})
	for i := featSentSrcFirst; i <= featSentSrcLast; i++ {
		if f[i] != 0 {
			t.Fatalf("f[%d] = %v, want 0", i, f[i])
		}
	}
}

func TestFeatureSentCostDims(t *testing.T) {
	// 5 个代价齐全（第 6 个超出前 5 槽，必须被忽略）。
	e := &FeatEntry{Word: "今天天气很好", Pinyin: "jin tian tian qi hen hao", RuneCount: 6, SylCount: 6, RawCost: 600,
		PathCosts: []int{600, 700, 800, 900, 1000, 1100}}
	f := buildFeatures(e, &featContext{})
	for i := 0; i < 5; i++ {
		want := docTurnSysFreq(e.PathCosts[i])
		if !near(f[featSentCostFirst+i], want, 1e-9) {
			t.Errorf("f[%d] = %.9g, want %.9g", featSentCostFirst+i, f[featSentCostFirst+i], want)
		}
	}
	// 第 6 个代价不得进入第 5 槽（槽宽硬约束）。
	if near(f[featSentCostFirst+4], docTurnSysFreq(1100), 1e-9) && !near(docTurnSysFreq(1000), docTurnSysFreq(1100), 1e-9) {
		t.Fatalf("f[86] = %.9g picked up PathCosts[5]=1100, want turnSysFreq(1000)", f[featSentCostFirst+4])
	}
	// PathCosts 为空 → 全 0（尾部补零语义，非哨兵）。
	f = buildFeatures(&FeatEntry{Word: "你", Pinyin: "ni", RuneCount: 1, SylCount: 1}, &featContext{})
	for i := featSentCostFirst; i <= featSentCostLast; i++ {
		if f[i] != 0 {
			t.Fatalf("f[%d] = %v, want 0", i, f[i])
		}
	}
	// 0 → 2000 哨兵路径。
	f = buildFeatures(&FeatEntry{Word: "词", Pinyin: "ci", RuneCount: 1, SylCount: 1, PathCosts: []int{0, 700}}, &featContext{})
	if !near(f[featSentCostFirst], docTurnSysFreq(sysFreqSentinel), 1e-9) {
		t.Fatalf("f[82](pathCost=0) = %.9g, want %.9g", f[featSentCostFirst], docTurnSysFreq(sysFreqSentinel))
	}
	if !near(f[featSentCostFirst+1], docTurnSysFreq(700), 1e-9) {
		t.Fatalf("f[83] = %.9g, want %.9g", f[featSentCostFirst+1], docTurnSysFreq(700))
	}
	// 负对照：f[82]（哨兵 2000）必须低于 f[83]（700，更常见）——同表同方向。
	if !(f[featSentCostFirst] < f[featSentCostFirst+1]) {
		t.Fatalf("f[82]=%v must < f[83]=%v (same cost-rank direction, sentinel 2000 is rare)", f[featSentCostFirst], f[featSentCostFirst+1])
	}
}

func TestFeatureSentScoreFreqDims(t *testing.T) {
	e := &FeatEntry{Word: "今天天气很好", Pinyin: "jin tian tian qi hen hao", RuneCount: 6, SylCount: 6, RawCost: 600,
		PathCosts: []int{600, 700, 800, 900, 1000}}
	f := buildFeatures(e, &featContext{nCand: 20})
	for i := featSentScoreFirst; i <= featSentFreqLast; i++ {
		if f[i] != 0 {
			t.Fatalf("f[%d] = %v, want 0", i, f[i])
		}
	}
}

// f[97..99]：用户最佳候选时间。无时间戳 → key=0 → 0.0。
func TestFeatureBestUserAndReservedDims(t *testing.T) {
	f := buildFeatures(&FeatEntry{Word: "你", Pinyin: "ni", RuneCount: 1, SylCount: 1, UserCount: 77}, &featContext{})
	for i := featBestUsrGapFirst; i <= featBestUsrGapLast; i++ {
		if f[i] != 0 {
			t.Fatalf("f[%d] = %v, want 0", i, f[i])
		}
	}
	if f[featReserved] != 0 {
		t.Fatalf("f[100] = %v, want 0", f[featReserved])
	}
}

// --- 3. 端到端组合断言：满字段输入的整向量核对（含全部非零维） ---

func TestFeatureFullVectorGolden(t *testing.T) {
	e := &FeatEntry{Word: "今天", Pinyin: "jin tian", Src: 0, RuneCount: 2, SylCount: 2,
		RawCost: 500, PathCosts: []int{500, 600}, UserCount: 7}
	ctx := &featContext{nCand: 4}
	f := buildFeatures(e, ctx)

	want := make([]float32, 101)
	want[0] = 1.0                    // 键盘 26 键
	want[2] = 0.2                    // (2−1)×0.2
	want[10] = 1.0                   // 候选类型兜底
	usr := docTurnUserScreenCount(7) // (rank+1)/388
	for i := 15; i <= 18; i++ {      // B 组
		want[i] = usr
	}
	for i := 19; i <= 22; i++ { // A 组
		want[i] = usr
	}
	want[23] = docTurnCorpusFreq(rawCostToFreq(500)) // 语料频次分位
	want[24] = float32(2) / 7                        // 音节表 rank=1 → 2/7
	want[25] = docTurnSysFreq(500)                   // 1−rank/640
	want[55] = 1.0                                   // 有效标志
	for i := 66; i <= 70; i++ {                      // 云衰减默认 1.0
		want[i] = 1.0
	}
	want[76] = float32(4) / 5 // nCand=4 → 0.8
	want[82] = docTurnSysFreq(500)
	want[83] = docTurnSysFreq(600)

	for i := 0; i < 101; i++ {
		if !near(f[i], want[i], 1e-9) {
			t.Errorf("f[%d] = %.9g, want %.9g", i, f[i], want[i])
		}
	}
}

package imecore

// features.go — MLP 重排模型的 101 维输入特征提取器。
// 拓扑见 core/mlp.go：101→168→168，concat 269→1。

import (
	"math"
	"strings"
)

const (
	featDim = MLPInputDim

	featKeyboardType26 = 0

	// 词长/上下文
	featWordLen  = 2
	featContextN = 3
	featCandType = 10
	featSrcFirst = 4
	featSrcLast  = 10

	featUserTimeFirst = 11
	featUserTimeLast  = 14
	featUserScrBFirst = 15
	featUserScrBLast  = 18
	featUserScrAFirst = 19
	featUserScrALast  = 22

	// 词频/代价分位
	featCorpusFreq = 23
	featSylCount   = 24
	featRawCost    = 25
	featNegScore   = 26
	featUserCntA   = 27
	featUserCntB   = 28
	featCtxRawCost = 29

	featSylTab = 30
	featRankA  = 31
	featRankB  = 32
	featRankC  = 33

	featScaleA = 34
	featScaleK = 46

	// 云端字段（引擎无云）
	featCloudCaFirst = 47
	featCloudInLast  = 54

	// 位标志
	featFlagValid = 55
	featFlagFirst = 55 // f[55..59] ← bit0..4
	featFlagLast  = 59

	// 云上下文段
	featCloudCtxCount   = 60
	featCloudCtxFirst   = 61 // f[61..65]：云上下文，无云时为 0
	featCloudCtxLast    = 65
	featCloudDecayFirst = 66 // f[66..70]：云时间衰减，无云时默认 1.0
	featCloudDecayLast  = 70
	featCloudCompFirst  = 71 // f[71..75]：云衰减互补，无云时默认 0
	featCloudCompLast   = 75

	featSentCount      = 76
	featSentSrcFirst   = 77 // f[77..81]：句内用户屏次
	featSentSrcLast    = 81
	featSentCostFirst  = 82 // f[82..86]：路径代价分位，key=0 按 2000 哨兵
	featSentCostLast   = 86
	featSentScoreFirst = 87 // f[87..91]：句内分数分位（i=0 恒 0）
	featSentScoreLast  = 91
	featSentFreqFirst  = 92 // f[92..96]：句内词频分位（i=0 恒 0）
	featSentFreqLast   = 96

	// 用户最佳候选时间间隔
	featBestUsrGapFirst = 97
	featBestUsrGapLast  = 99
	featReserved        = 100
)

const (
	sysFreqN        = 640
	sysFreqLo       = 314  // 值域下界（越常见）
	sysFreqHi       = 2046 // 值域上界（越生僻）
	sysFreqSentinel = 2000
)

const (
	corpusFreqN  = 245
	corpusFreqLo = 1
	corpusFreqHi = 57305
)

const (
	userScreenN  = 387
	userScreenLo = 1
	userScreenHi = 131264
)

var sylCountTable = [6]int{1, 2, 3, 4, 5, 36}

func turnSysFreq(rawCost int) float32 {
	if rawCost < sysFreqLo {
		rawCost = sysFreqLo
	}
	if rawCost > sysFreqHi {
		rawCost = sysFreqHi
	}
	rank := float64(rawCost-sysFreqLo) / float64(sysFreqHi-sysFreqLo) * float64(sysFreqN-1)
	return float32(1.0 - rank/float64(sysFreqN))
}

// turnCorpusFreq 按正向分位公式 (rank+1)/(N+1) 折算语料频次，key==0 → 0。
func turnCorpusFreq(freq int) float32 {
	if freq <= 0 {
		return 0
	}
	if freq > corpusFreqHi {
		freq = corpusFreqHi
	}
	rank := float64(freq-corpusFreqLo) / float64(corpusFreqHi-corpusFreqLo) * float64(corpusFreqN-1)
	return float32((rank + 1) / float64(corpusFreqN+1))
}

func turnUserScreenCount(cnt int) float32 {
	if cnt <= 0 {
		return 0
	}
	if cnt > userScreenHi {
		cnt = userScreenHi
	}
	rank := float64(cnt-userScreenLo) / float64(userScreenHi-userScreenLo) * float64(userScreenN-1)
	return float32((rank + 1) / float64(userScreenN+1))
}

func turnSylCount(n int) float32 {
	if n <= 0 {
		return 0
	}
	for i, v := range sylCountTable {
		if v >= n {
			if v == n {
				return float32(i+1) / float32(len(sylCountTable)+1)
			}
			break
		}
	}
	return float32(len(sylCountTable)) / float32(len(sylCountTable)+1)
}

func clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// ---------- 特征输入：候选 + 引擎上下文 ----------

// FeatEntry 把引擎可得字段打包给 101 维特征提取器。
type FeatEntry struct {
	Word       string
	Pinyin     string // 空格分隔音节串；SylCount<=0 时按 Fields 兜底
	Src        int    // SourceSys / SourcePhrase / SourceUser / SourceRaw
	RuneCount  int    // len([]rune(word)) → f[2]
	SylCount   int    // 音节数 → f[24]
	RawCost    int    // 路径 unigram 代价均值（>0 有效；≤0 时按 2000 哨兵处理）→ f[23]/f[25]
	PathCosts  []int  // 路径各词 RawCost（0=缺失，转 2000 哨兵）→ f[82..86]
	UserCount  int    // UserDict 使用次数（未命中 0）→ f[15..22]
	ContextLen int    // 外层前文长度（rune）；0 表示未提供上下文 → f[3]
}

// featContext 一次重排批次的共享上下文（多个候选复用）。
type featContext struct {
	nCand int // 参与重排的层内候选数 → f[76]
}

// featUser 提供并发安全、零分配的「词 → 衰减后最大使用次数」查询视图。
type featUser struct {
	u *UserDict
}

func newFeatUser(u *UserDict) *featUser {
	return &featUser{u: u}
}

func (fu *featUser) count(word string) int {
	if fu == nil || fu.u == nil {
		return 0
	}
	return fu.u.effectiveCount(word)
}

// ---------- 101 维特征提取主入口 ----------

// buildFeatures 构造 101 维输入向量。
func buildFeatures(e *FeatEntry, ctx *featContext) []float32 {
	var arr [featDim]float32
	buildFeaturesInto(e, ctx, &arr)
	out := make([]float32, featDim)
	copy(out, arr[:])
	return out
}

// buildFeaturesInto 将 101 维输入特征写入调用方栈数组（零堆分配）。
func buildFeaturesInto(e *FeatEntry, ctx *featContext, f *[featDim]float32) {
	*f = [featDim]float32{}

	sylCnt := e.SylCount
	if sylCnt <= 0 {
		sylCnt = len(strings.Fields(e.Pinyin))
	}

	// f[0]/f[1]：键盘类型 one-hot（kt==0 → f0=1.0；kt∈{1,8} → f1=1.0）。
	f[featKeyboardType26] = 1.0

	f[featWordLen] = clamp01((float32(e.RuneCount) - 1.0) * 0.2)

	// 未提供前文时保持 0，避免凭空注入上下文。
	if e.ContextLen > 0 {
		f[featContextN] = clamp01(float32(e.ContextLen) / 10)
	}

	f[featCandType] = 1.0

	// f[15..18]/f[19..22]：用户屏次 B/A 组，共用 turnUserScreenCount(UserCount)。
	if e.UserCount > 0 {
		usrScr := turnUserScreenCount(e.UserCount)
		f[featUserScrBFirst+0] = usrScr
		f[featUserScrBFirst+1] = usrScr
		f[featUserScrBFirst+2] = usrScr
		f[featUserScrBFirst+3] = usrScr
		f[featUserScrAFirst+0] = usrScr
		f[featUserScrAFirst+1] = usrScr
		f[featUserScrAFirst+2] = usrScr
		f[featUserScrAFirst+3] = usrScr
	}

	if e.RawCost > 0 {
		f[featCorpusFreq] = turnCorpusFreq(rawCostToFreq(e.RawCost))
	}

	f[featSylCount] = turnSylCount(sylCnt)

	if e.RawCost > 0 {
		f[featRawCost] = turnSysFreq(e.RawCost)
	} else {
		f[featRawCost] = turnSysFreq(sysFreqSentinel)
	}

	f[featFlagValid] = 1.0

	// f[66..70]：云上下文衰减 pow(0.985, 0) = 1.0。
	f[featCloudDecayFirst+0] = 1.0
	f[featCloudDecayFirst+1] = 1.0
	f[featCloudDecayFirst+2] = 1.0
	f[featCloudDecayFirst+3] = 1.0
	f[featCloudDecayFirst+4] = 1.0

	n := 0
	if ctx != nil {
		n = ctx.nCand
	}
	if n > 5 {
		f[featSentCount] = 1.0
	} else {
		f[featSentCount] = float32(n) / 5.0
	}

	// f[82..86]：逐句候选 unigram 代价（路径前 5 词 RawCost，0→2000 哨兵，不足 5 槽尾部补零）。
	pc := e.PathCosts
	for i := 0; i < 5 && i < len(pc); i++ {
		key := pc[i]
		if key <= 0 {
			key = sysFreqSentinel
		}
		f[featSentCostFirst+i] = turnSysFreq(key)
	}
}

// buildNativeFeaturesInto 为原生开源重排模型（IMCM v1, flags&imcmFlagRichFeatures）构造 101 维零漂移特征。
// 在完全保留 buildFeaturesInto 基础特征的前提下，将传统保留/空槽位填充为精准 Viterbi 路径、Bigram 残差与词段结构信号。
func buildNativeFeaturesInto(e *FeatEntry, score, topScore float64, rank, nCand int, f *[featDim]float32) {
	ctx := featContext{nCand: nCand}
	buildFeaturesInto(e, &ctx, f)

	// f[4..7]：候选来源 one-hot
	switch e.Src {
	case SourceSys:
		f[4] = 1.0
	case SourcePhrase:
		f[5] = 1.0
	case SourceUser:
		f[6] = 1.0
	default:
		f[7] = 1.0
	}

	sylCnt := e.SylCount
	if sylCnt <= 0 {
		sylCnt = len(strings.Fields(e.Pinyin))
	}
	if sylCnt < 1 {
		sylCnt = 1
	}

	clampRange := func(v, lo, hi float64) float32 {
		if v < lo {
			return float32(lo)
		}
		if v > hi {
			return float32(hi)
		}
		return float32(v)
	}

	gap := topScore - score
	if gap < 0 {
		gap = 0
	}

	f[26] = clampRange(score/100.0, -2.0, 2.0)
	f[27] = clampRange(gap/10.0, 0.0, 4.0)
	f[28] = float32(math.Exp(-gap * 0.5))
	f[29] = clampRange((score/float64(sylCnt))/20.0, -2.0, 2.0)
	f[30] = float32(1.0 / float64(rank+1))
	f[31] = float32(1.0 / (1.0 + math.Log1p(float64(rank))))

	nWords := len(e.PathCosts)
	if nWords == 0 {
		nWords = 1
	}
	f[32] = clamp01(float32(nWords) / 6.0)
	if nWords == 1 {
		f[33] = 1.0
	} else if nWords == 2 {
		f[34] = 1.0
	} else {
		f[35] = 1.0
	}
	avgChars := float32(e.RuneCount) / float32(nWords)
	f[36] = clamp01((avgChars - 1.0) * 0.25)

	sumCost := 0
	minCost := sysFreqHi
	maxCost := sysFreqLo
	if len(e.PathCosts) > 0 {
		for _, c := range e.PathCosts {
			if c <= 0 {
				c = sysFreqSentinel
			}
			sumCost += c
			if c < minCost {
				minCost = c
			}
			if c > maxCost {
				maxCost = c
			}
		}
	} else {
		c := e.RawCost
		if c <= 0 {
			c = sysFreqSentinel
		}
		sumCost = c
		minCost = c
		maxCost = c
	}

	f[37] = clamp01(float32(sumCost) / float32(nWords*sysFreqHi))
	minFreq := turnSysFreq(minCost)
	maxFreq := turnSysFreq(maxCost)
	f[38] = minFreq
	f[39] = maxFreq
	f[40] = minFreq - maxFreq

	// Viterbi 分与纯 unigram 预期分之间的残差（反映 bigram 转移收益与模糊音代价）
	uniApprox := float64(sylCnt)*2.0*charReward - float64(sumCost)/costScale + 3.0
	f[41] = clampRange((score-uniApprox)/10.0, -3.0, 3.0)

	if e.UserCount > 0 {
		f[42] = clamp01(float32(math.Log1p(float64(e.UserCount)) / 8.0))
		f[43] = 1.0
	}
	if e.RuneCount == sylCnt {
		f[44] = 1.0
	}
	f[45] = clamp01(float32(nCand) / 24.0)
	if rank < 3 {
		f[46] = 1.0
	}
}

// rawCostToFreq 将负对数代价线性反折到语料频次计数域 [1..57305]（仅 f[23] 近似使用）。
func rawCostToFreq(rawCost int) int {
	if rawCost <= sysFreqLo {
		return corpusFreqHi
	}
	if rawCost >= sysFreqHi {
		return corpusFreqLo
	}
	frac := float64(sysFreqHi-rawCost) / float64(sysFreqHi-sysFreqLo)
	return corpusFreqLo + int(frac*float64(corpusFreqHi-corpusFreqLo))
}

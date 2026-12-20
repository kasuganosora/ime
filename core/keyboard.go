package imecore

// keyboard.go — 键盘纠错。纠错结果不再无条件追加在正常候选之后：
// 候选先按完整的 Viterbi 路径计分、扣除对应编辑的代价，再与原样候选统一排序。
// 默认仍保留“有效的原样首选”；PreferCorrection 打开后，证据足够强的整句纠错
// 可以超过原样首选。两者都受 MaxCandidates 上限约束。

import (
	"sort"
	"strings"
)

// keyNeighbors 是 QWERTY 上的相邻键，含斜向相邻。
var keyNeighbors = [256]string{
	'q': "wa", 'w': "qeasd", 'e': "wrsdf", 'r': "etdfg", 't': "ryfgh",
	'y': "tughj", 'u': "yihjk", 'i': "uojkl", 'o': "ipkl", 'p': "ol",
	'a': "qwszx", 's': "qweadzxc", 'd': "wersfxcv", 'f': "ertdgcvb",
	'g': "rtyfhvbn", 'h': "tyugjbnm", 'j': "yuihknm", 'k': "uiojlm",
	'l': "iopk",
	'z': "asx", 'x': "zasdc", 'c': "xsdfv", 'v': "cdfgb", 'b': "vfghn",
	'n': "bghjm", 'm': "nhjk",
}

// correctionKind 记录候选来自哪一种单键编辑。代价以 ime 负代价 Viterbi 的
// 同一量纲表示，初始值用内置词典上的错键和正常输入样例校准。
type correctionKind uint8

const (
	correctionNone correctionKind = iota
	correctionNeighbor
	correctionTranspose
	correctionExtraKey   // 原串多按了一键，纠正时删去
	correctionRepeat     // 相邻相同按键多按一次
	correctionMissingKey // 原串漏按了一键，纠正时补上
)

func (k correctionKind) penalty() float64 {
	switch k {
	case correctionNeighbor:
		return 1.25
	case correctionTranspose:
		return 1.10
	case correctionMissingKey:
		return 1.20
	case correctionRepeat:
		return 0.8
	case correctionExtraKey:
		return 1.35
	default:
		return 0
	}
}

const (
	maxKeyboardInput          = 32
	maxKeyboardConvert        = 3  // 最多对多少条有希望的编辑串做完整解码
	maxKeyboardContextConvert = 8  // 有前文时多检查一些，交给 bigram 重排发现搭配型纠错
	maxKeyboardSegs           = 8  // 只检查前几个完整切分的词条以估计纠错希望
	maxKeyboardPerEdit        = 4  // 每条编辑串最多接纳多少个完整对齐候选
	maxKeyboardKeep           = 16 // 最多保留多少条去重后的纠错候选供排序/上下文使用
	maxKeyboardShown          = 3  // 正常路径仍有候选时，最多提前展示多少条纠错词
	maxKeyboardInvalid        = 8  // 原样完全不可解时，直接展示的纠错候选上限
	correctionLeadMargin      = 0.40
)

type correctionEdit struct {
	keys string
	kind correctionKind
}

type correctionPromise struct {
	edit  correctionEdit
	score float64
}

func isKeyboardInput(keys string) bool {
	if len(keys) < 2 || len(keys) > maxKeyboardInput {
		return false
	}
	for i := 0; i < len(keys); i++ {
		if keys[i] >= 'a' && keys[i] <= 'z' {
			continue
		}
		if keys[i] != '\'' || i == 0 || i+1 == len(keys) || keys[i-1] == '\'' {
			return false
		}
	}
	return true
}

// isSingleSyllableInput 报告输入是否可按单个完整音节理解。单音节词在
// 上下文重排时需要更大的候选池和更多搭配型纠错；多音节整句继续使用
// 紧凑预算，避免每次按键为上下文付出成倍成本。
func isSingleSyllableInput(keys string, cfg Config) bool {
	for _, seg := range SegmentSyllables(keys, cfg.EnableFuzzy) {
		if !seg.Partial && len(seg.Syls) == 1 {
			return true
		}
	}
	return false
}

// shouldTryTypoCorrection 是一个无损于已知错键样例的廉价门控。原样首选已
// 完整、音节对齐且分数/领先幅度都可靠时，跳过昂贵的编辑枚举；正常输入
// 因此不必为每一次按键支付纠错搜索成本。阈值来自内置词典上的正负样例，
// 不是对词典词条的硬编码。
func shouldTryTypoCorrection(normal []Candidate, keys string) bool {
	if !isKeyboardInput(keys) {
		return false
	}
	if len(normal) == 0 {
		return true
	}
	top := normal[0]
	if top.fromAbbrev {
		// 纯声母输入（bjdx 等）不走键盘枚举；像 zhdiao/laing 这样带完整
		// 韵母的串，仍可能是一个全拼错键，值得检查。
		return strings.ContainsAny(keys, "aeiou")
	}
	if top.rankScore == 0 {
		return true
	}
	if !top.Full || !top.Aligned {
		// 完整词的补全通常是输入中间态，只检查低分的偶然拼词。
		if !top.Full {
			if top.ConsumedChars < 0 || top.ConsumedChars >= len(keys) {
				return false
			}
			// A valid unfinished syllable is still being typed. A broken
			// tail after a decoded prefix may instead contain a transposition.
			tail := strings.TrimLeft(keys[top.ConsumedChars:], "'")
			return len(tail) >= 2 && !sylPrefix[tail]
		}
		if top.rankScore >= 2.0 {
			return false
		}
	}
	perKey := top.rankScore / float64(len(keys))
	if top.rankScore >= 4.5 && perKey >= 0.75 {
		return false
	}
	margin := top.rankScore
	if len(normal) > 1 {
		margin -= normal[1].rankScore
	}
	if top.rankScore >= 8.0 && margin >= 0.75 {
		return false
	}
	// 长句里少量虚词造成的分数抖动很常见；高总分且领先明显时不搜索。
	if top.rankScore >= 10.0 && margin >= 0.40 {
		return false
	}
	return true
}

// keyboardCorrections 返回已经换算到统一路径代价空间的完整纠错候选。
// 不会再按来源使用另一套单字分；所有完整解码都复用正常路径的 Viterbi、
// 词频、bigram 与上下文入口。
func keyboardCorrections(normal []Candidate, keys, prevWord string, contextLen int, dict *Dict, user *UserDict, mlp *RerankMLP, cfg Config, wideContext bool) []Candidate {
	keys = normalizeKeys(keys)
	if !isKeyboardInput(keys) {
		return nil
	}

	// 同一条编辑串可能由多种操作到达（例如相邻交换与删/换在重复字符处）。
	// 记录代价最低的操作，避免“先枚举到的先得”。
	byEdited := make(map[string]correctionKind, len(keys)*20)
	register := func(edited string, kind correctionKind) {
		if edited == keys || !isKeyboardInput(edited) {
			return
		}
		old, ok := byEdited[edited]
		if !ok || kind.penalty() < old.penalty() {
			byEdited[edited] = kind
		}
	}

	buf := []byte(keys)
	for i := 0; i < len(buf); i++ {
		orig := buf[i]
		neighbors := keyNeighbors[orig]
		for j := 0; j < len(neighbors); j++ {
			buf[i] = neighbors[j]
			register(string(buf), correctionNeighbor)
		}
		buf[i] = orig
	}
	for i := 0; i+1 < len(buf); i++ {
		if buf[i] == buf[i+1] || buf[i] == '\'' || buf[i+1] == '\'' {
			continue
		}
		buf[i], buf[i+1] = buf[i+1], buf[i]
		register(string(buf), correctionTranspose)
		buf[i], buf[i+1] = buf[i+1], buf[i]
	}
	for i := 0; i < len(keys); i++ {
		if keys[i] == '\'' {
			continue
		}
		kind := correctionExtraKey
		if i > 0 && keys[i-1] == keys[i] {
			kind = correctionRepeat
		}
		register(keys[:i]+keys[i+1:], kind)
	}
	for i := 0; i <= len(keys); i++ {
		for ch := byte('a'); ch <= 'z'; ch++ {
			register(keys[:i]+string(ch)+keys[i:], correctionMissingKey)
		}
	}

	// 先用“编辑后是否能完整对齐到词条”做便宜的候选筛选，只保留有希望的编辑串。
	// 这一步只决定哪些串值得完整解码，最终排序完全由统一路径分决定。
	promises := make([]correctionPromise, 0, 32)
	for edited, kind := range byEdited {
		edit := correctionEdit{keys: edited, kind: kind}
		if score := correctionPromiseScore(edit, dict, user, cfg); score > 0 {
			promises = append(promises, correctionPromise{edit: edit, score: score})
		}
	}
	sort.SliceStable(promises, func(i, j int) bool {
		if promises[i].score != promises[j].score {
			return promises[i].score > promises[j].score
		}
		pi, pj := promises[i].edit.kind.penalty(), promises[j].edit.kind.penalty()
		if pi != pj {
			return pi < pj
		}
		return promises[i].edit.keys < promises[j].edit.keys
	})

	normalWords := make(map[string]bool, len(normal)+maxKeyboardKeep)
	for _, c := range normal {
		normalWords[c.Word] = c.Full
	}
	seenCorrections := make(map[string]int, maxKeyboardKeep)
	var corrections []Candidate
	decodeLimit := maxKeyboardConvert
	if wideContext {
		decodeLimit = maxKeyboardContextConvert
	}
	processed := 0
	for _, item := range promises {
		if processed >= decodeLimit {
			break
		}
		processed++
		edit := item.edit
		got := convertDecoded(edit.keys, prevWord, contextLen, dict, user, mlp, cfg)
		accepted := 0
		for _, cand := range got {
			if accepted >= maxKeyboardPerEdit {
				break
			}
			if cand.Word == "" || !cand.Full || !cand.Aligned || cand.fromAbbrev {
				continue
			}
			// A repeated final key often leaves the intended word in
			// the prefix list. Let its full correction consume that key.
			if full, exists := normalWords[cand.Word]; exists && (full || edit.kind != correctionRepeat) {
				continue
			}
			if cand.rankScore == 0 {
				continue
			}
			// 统一到原串长度：原样路径的字符奖励按 len(keys) 计算，编辑后
			// 的串不能因为多了一个字符而凭空多拿 charReward。
			unified := cand.rankScore - float64(len(edit.keys)-len(keys))*charReward - edit.kind.penalty()
			cand.rankScore = unified
			cand.correction = true
			cand.correctionKind = edit.kind
			cand.correctionPenalty = edit.kind.penalty()
			cand.ConsumedChars = len(keys)
			cand.Score = unified
			accepted++

			if idx, exists := seenCorrections[cand.Word]; exists {
				old := corrections[idx]
				if betterCorrection(cand, old) {
					corrections[idx] = cand
				}
				continue
			}
			seenCorrections[cand.Word] = len(corrections)
			corrections = append(corrections, cand)
		}
	}

	sort.Slice(corrections, func(i, j int) bool {
		return betterCorrection(corrections[i], corrections[j])
	})
	if len(corrections) > maxKeyboardKeep {
		corrections = corrections[:maxKeyboardKeep]
	}
	return corrections
}

func betterCorrection(a, b Candidate) bool {
	if a.rankScore != b.rankScore {
		return a.rankScore > b.rankScore
	}
	if a.correctionPenalty != b.correctionPenalty {
		return a.correctionPenalty < b.correctionPenalty
	}
	return a.Word < b.Word
}

// correctionPromiseScore 只用于决定优先完整解码哪些编辑串。它不是最终
// 候选分；旧实现直接把这个单字词频分当 Score，正是跨量纲排序的来源。
func correctionPromiseScore(edit correctionEdit, dict *Dict, user *UserDict, cfg Config) float64 {
	segs := SegmentSyllables(edit.keys, cfg.EnableFuzzy)
	if len(segs) == 0 {
		return 0
	}
	if len(segs) > maxKeyboardSegs {
		segs = segs[:maxKeyboardSegs]
	}
	best := 0.0
	for _, seg := range segs {
		if seg.Partial || len(seg.Syls) == 0 {
			continue
		}
		best = max(best, bestEntryScore(seg.Syls, dict, user))
		n := len(seg.Syls)
		if n > 4 {
			best = max(best, bestEntryScore(seg.Syls[n-3:], dict, user))
		}
		// A swapped pair can break a word at the end of a sentence even
		// when the whole sentence and the last three syllables are absent.
		if n > 2 && edit.kind == correctionTranspose {
			best = max(best, bestEntryScore(seg.Syls[n-2:], dict, user))
		}
	}
	return best
}

// Only the maximum is needed for pruning. Avoid copying and sorting entire
// homophone lists for every proposed edit.
func bestEntryScore(syls []string, dict *Dict, user *UserDict) float64 {
	var best float64
	for _, ent := range dict.LookupExact(syls) {
		best = max(best, entryDisplayScore(ent))
	}
	for _, ent := range user.Lookup(syls, false) {
		best = max(best, entryDisplayScore(ent))
	}
	return best
}

func entryDisplayScore(ent Entry) float64 {
	if ent.RawCost > 0 {
		return SysCostToScore(int(ent.RawCost))
	}
	return ent.Score
}

// mergeCorrectionCandidates 把正常路径和纠错路径放进同一个受 MaxCandidates
// 约束的候选池。正常候选之间保留正常的 MLP 层内顺序；纠错候选按统一路径分
// 插入到它应得的位置。默认保守模式至少保留一条有效原样首选的头部位置。
func mergeCorrectionCandidates(normal, corrections []Candidate, cfg Config, showLimit int) []Candidate {
	maxOut := cfg.MaxCandidates
	if maxOut <= 0 {
		maxOut = 20
	}
	if len(normal) > maxOut {
		normal = normal[:maxOut]
	}
	if len(corrections) == 0 {
		return normal
	}

	filtered := make([]Candidate, 0, len(corrections))
	seen := make(map[string]bool, len(normal)+len(corrections))
	for _, c := range normal {
		seen[c.Word] = c.Full
	}
	for _, c := range corrections {
		if c.Word == "" || seen[c.Word] {
			continue
		}
		seen[c.Word] = true
		filtered = append(filtered, c)
	}
	corrections = filtered
	if len(corrections) == 0 {
		return normal
	}
	// 正常输入往往能由多个单键编辑得到很多“也像词”的结果。有原样候选时
	// 只提前展示统一路径分最高的少量纠错，避免把正常候选的尾部全部冲掉；
	// 原样完全不可解时仍保留最多 maxKeyboardInvalid 个纠正候选供翻页选择。
	if len(normal) > 0 {
		if showLimit > len(corrections) {
			showLimit = len(corrections)
		}
		corrections = corrections[:showLimit]
	} else if len(corrections) > maxKeyboardInvalid {
		corrections = corrections[:maxKeyboardInvalid]
	}

	// Replace a matching partial entry only if its complete correction
	// survived the display budget. Keep a genuine full reading intact.
	for _, c := range corrections {
		for i, n := range normal {
			if !n.Full && n.Word == c.Word {
				normal = append(normal[:i:i], normal[i+1:]...)
				break
			}
		}
	}

	// PreferCorrection 只让最有把握的一处整句纠错越过有效的原样首选：
	// 必须不是简拼回退、词长至少两字、并且路径分领先 literal 达到校准后的
	// 最小优势。其余纠错仍排在原样首选之后，避免单字/偶然成词篡改首选。
	lead := -1
	// A prefix with an undecodable tail is not a complete literal reading.
	if len(normal) > 0 && !normal[0].fromAbbrev && (cfg.PreferCorrection || !normal[0].Full) {
		for i, c := range corrections {
			if len([]rune(c.Word)) >= 2 && c.rankScore >= normal[0].rankScore+correctionLeadMargin {
				lead = i
				break
			}
		}
	}

	// bucket[k] 表示插在正常前 k 条之后。对可切分的正常路径，用统一路径分
	// 计算应插入的位置；简拼回退用的是另一套排序，不能与 Viterbi 分直接比，
	// 因此只把纠错放在其首条之后。PreferCorrection 也不能把简拼首选压低。
	buckets := make([][]Candidate, len(normal)+1)
	for i, c := range corrections {
		if i == lead {
			buckets[0] = append(buckets[0], c)
			continue
		}
		k := 0
		if len(normal) > 0 && normal[0].fromAbbrev {
			k = 1
		} else {
			// normal 内部可能被 MLP 重排或由 exact/cont/prefix 分层拼接，
			// rankScore 不一定随下标单调。不能用“更高分的条数”当下标，
			// 而要插在最后一个分数不低于该纠错的正常候选之后；这样才能
			// 保证纠错之后不会再出现路径分更高的正常候选。
			for i, n := range normal {
				if n.rankScore >= c.rankScore {
					k = i + 1
				}
			}
			if k == 0 && len(normal) > 0 {
				k = 1
			}
		}
		if k > len(normal) {
			k = len(normal)
		}
		buckets[k] = append(buckets[k], c)
	}
	for i := range buckets {
		if len(buckets[i]) > 1 {
			sort.Slice(buckets[i], func(a, b int) bool {
				return betterCorrection(buckets[i][a], buckets[i][b])
			})
		}
	}

	out := make([]Candidate, 0, maxOut)
	appendedCorrection := false
	emit := func(list []Candidate, correction bool) {
		for _, c := range list {
			if len(out) >= maxOut {
				return
			}
			out = append(out, c)
			if correction {
				appendedCorrection = true
			}
		}
	}
	emit(buckets[0], true)
	for i, n := range normal {
		if len(out) >= maxOut {
			break
		}
		out = append(out, n)
		if i+1 <= len(normal) {
			emit(buckets[i+1], true)
		}
	}
	if !appendedCorrection {
		return normal
	}

	// 进入统一候选池后，Score 是展示排序分：越大越优且严格递减。源路径
	// 分仍保存在内部 rankScore 中，不能再把 MLP 输出和单字词频分混为同一量纲。
	finalizePresentationScores(out)
	return out
}

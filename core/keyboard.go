package imecore

// keyboard.go — 键盘纠错（含 26^3 音素三元组位图 O(L) 预筛、整句多词 DP 希望度评估、
// 翘舌复辅音声母漏 h 纠错、双错键不交叠区间联合修复、前文搭配加权与统一路径分合并）。

import (
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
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

// retroflexNeighborMap 记录容易误按并同时漏掉 h 的翘舌声母邻键（如 shenzhendi→shenzhenshi）。
var retroflexNeighborMap = [256][]string{
	'a': {"zh", "sh"},
	's': {"zh"},
	'x': {"zh", "ch", "sh"},
	'd': {"ch", "sh"},
	'f': {"ch"},
	'v': {"ch"},
	'w': {"sh"},
	'e': {"sh"},
	'z': {"sh"},
}

// correctionKind 记录候选来自哪一种编辑操作。
type correctionKind uint8

const (
	correctionNone correctionKind = iota
	correctionNeighbor
	correctionTranspose
	correctionExtraKey   // 原串多按了一键，纠正时删去
	correctionRepeat     // 相邻相同按键多按一次
	correctionMissingKey // 原串漏按了一键，纠正时补上
	correctionRetroflex  // 翘舌声母邻键兼漏 h（如 d→sh）
	correctionMultiEdit  // 长句双错键不交叠局部联合修复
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
		return 0.80
	case correctionRetroflex:
		return 1.30
	case correctionExtraKey:
		return 1.35
	case correctionMultiEdit:
		return 2.35
	default:
		return 0
	}
}

const (
	maxKeyboardInput          = 36
	maxKeyboardConvert        = 4  // 无前文时最多对多少条高希望编辑串做完整 Viterbi 解码
	maxKeyboardContextConvert = 8  // 有前文时多解码一些，结合前词搭配发现上下文纠错
	maxKeyboardSegs           = 8  // 只检查前几个完整切分以估计整句词覆盖希望度
	maxKeyboardPerEdit        = 4  // 每条编辑串最多接纳多少个完整对齐候选
	maxKeyboardKeep           = 16 // 最多保留多少条去重后的纠错候选供排序/上下文使用
	maxKeyboardShown          = 3  // 正常路径仍有候选时，最多提前展示多少条纠错词
	maxKeyboardInvalid        = 8  // 原样完全不可解时，直接展示的纠错候选上限
	correctionLeadMargin      = 0.40
	contextCorrectionBonus    = 0.65 // 前文搭配命中而原样未命中（或显著弱于纠错）时的编辑代价抵扣
)

type correctionEdit struct {
	keys    string
	kind    correctionKind
	penalty float64
}

func (e correctionEdit) effectivePenalty() float64 {
	if e.penalty > 0 {
		return e.penalty
	}
	return e.kind.penalty()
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

func isKeyboardInputBytes(keys []byte) bool {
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

func allKeyTrigramsValidBytes(keys []byte, bm *trigramBitmap) bool {
	if len(keys) < 3 {
		return true
	}
	run := 0
	for i := 0; i < len(keys); i++ {
		ch := keys[i]
		if ch == '\'' || ch == ' ' {
			run = 0
			continue
		}
		if ch < 'a' || ch > 'z' {
			return false
		}
		run++
		if run >= 3 && !bm.has(keys[i-2], keys[i-1], ch) {
			return false
		}
	}
	return true
}

func bytesEqualString(b []byte, s string) bool {
	return len(b) == len(s) && string(b) == s
}

func isAsciiVowel(ch byte) bool {
	return ch == 'a' || ch == 'e' || ch == 'i' || ch == 'o' || ch == 'u' || ch == 'v'
}

// isSingleSyllableInput 报告输入是否可按单个完整音节理解（单段无分隔符路径 O(1) 零分配）。
func isSingleSyllableInput(keys string, cfg Config) bool {
	if keys == "" {
		return false
	}
	if !strings.ContainsAny(keys, "' \t\n\r") {
		if len(keys) > 6 {
			return false
		}
		if sylSet[keys] {
			return true
		}
		if ortho := orthographicUmlautOf(keys); ortho != "" && sylSet[ortho] {
			return true
		}
		if !cfg.EnableFuzzy && !cfg.EnableTypoCorrection {
			return false
		}
		maxUnits := maxCostUnitsForMode(cfg.EnableFuzzy, cfg.EnableTypoCorrection)
		maxF := 0
		if cfg.EnableFuzzy {
			maxF = maxFuzzy
		}
		maxP := 0
		if cfg.EnableTypoCorrection || cfg.EnableFuzzy {
			maxP = maxPhonetic
		}
		for _, alt := range getSylAlts(keys, cfg.EnableFuzzy, cfg.EnableTypoCorrection) {
			if alt.costUnits > 0 && sylSet[alt.syl] &&
				int(alt.costUnits) <= maxUnits && int(alt.fuzzyStep) <= maxF && int(alt.phonStep) <= maxP {
				return true
			}
		}
		return false
	}
	found := false
	withFullSegmentations(keys, cfg, 0, func(segs []Seg) {
		for i := range segs {
			if !segs[i].Partial && len(segs[i].Syls) == 1 {
				found = true
				return
			}
		}
	})
	return found
}

// isProtectedAbbrev 区分真正的简拼/混拼（如 bjdx、srf、wcnm、el、zhdiao→摘掉、shrfa→输入法）
// 与全拼错键落入简拼回退产生的多字前缀续写或破碎三段拼凑（如 jintisn→今天是你生日、disnhua→迪士尼幻想号、nihso→你会送）。
func isProtectedAbbrev(top Candidate, keys string) bool {
	if !top.fromAbbrev {
		return false
	}
	if !strings.ContainsAny(keys, "aeiou") {
		return true
	}
	if !top.Aligned {
		return false
	}
	if top.Src == SourceUser || top.abbrevFrags <= 2 {
		return true
	}
	return top.rawCost > 0 && top.rawCost <= 1150
}

func shouldTryTypoCorrection(normal []Candidate, keys string) bool {
	return shouldTryTypoCorrectionWithContext(normal, keys, "", nil)
}

// shouldTryTypoCorrectionWithContext 在无前文时保持廉价门控，在前文未支撑当前字面首选时放行搭配型纠错。
func shouldTryTypoCorrectionWithContext(normal []Candidate, keys, prevWord string, dict *Dict) bool {
	if !isKeyboardInput(keys) {
		return false
	}
	if len(normal) == 0 {
		return true
	}
	top := normal[0]
	if top.fromAbbrev {
		return strings.ContainsAny(keys, "aeiou")
	}
	if top.rankScore == 0 {
		return true
	}
	if !top.Full || !top.Aligned {
		if !top.Full {
			if top.ConsumedChars < 0 || top.ConsumedChars >= len(keys) {
				return false
			}
			tail := strings.TrimLeft(keys[top.ConsumedChars:], "'")
			if len(tail) < 2 {
				return false
			}
			if sylPrefix[tail] {
				return false
			}
			if op := orthographicPrefixOf(tail); op != "" && sylPrefix[op] {
				return false
			}
			return true
		}
		if len(keys) > 0 && top.rankScore >= 2.0 && top.rankScore/float64(len(keys)) >= 0.68 {
			return false
		}
	}

	// 无前文且输入本身即为完整合法标准单音节（如 tian/yuan/zhong/wang/shuang）且已命中常见单字首选时，
	// 无需枚举单键错键（4~6 字母单音节因仅 1 字导致 rankScore ~ 4.0 < 4.5，避免误入全量纠错解码）。
	if prevWord == "" && top.Full && top.Aligned && strings.IndexByte(keys, '\'') < 0 &&
		(sylSet[keys] || orthographicUmlautOf(keys) != "") &&
		(top.Src == SourceUser || (top.rawCost > 0 && top.rawCost <= 1100)) {
		return false
	}

	// 有前文但当前首选与前词无强搭配（如 玩+youxu→有序、很有+yisu→艺术/移速）时，允许尝试搭配型错键。
	if prevWord != "" {
		fb := DefaultBigramCost
		if dict != nil && dict.bigram != nil {
			fb = dict.bigram.fallbackCost()
		}
		topCtxCost, topHasCtx := contextBigramCost(dict, prevWord, top.Word, fb)
		if !topHasCtx || topCtxCost > 200 {
			margin := top.rankScore
			if len(normal) > 1 {
				margin -= normal[1].rankScore
			}
			if top.rankScore >= 11.5 && margin >= 1.0 {
				return false
			}
			return true
		}
	}

	margin := top.rankScore
	if len(normal) > 1 {
		margin -= normal[1].rankScore
	}
	// 若原始输入本身含有非法标准三元组（如 yignwei 中的 ign），说明当前首选仅靠音素/模糊规则兜底（应为），
	// 仍需允许键盘单键编辑探索更高频的真词（如删去多余 g 得到 yinwei→因为）。
	if !allKeyTrigramsValid(keys, false, false) {
		if top.rankScore >= 8.5 && margin >= 1.4 {
			return false
		}
		return true
	}

	perKey := top.rankScore / float64(len(keys))
	if top.rankScore >= 4.5 && perKey >= 0.75 {
		return false
	}
	if top.rankScore >= 8.0 && margin >= 0.75 {
		return false
	}
	if top.rankScore >= 10.0 && margin >= 0.40 {
		return false
	}
	return true
}

func enumerateSingleEditsBytesInRange(keys string, lo, hi int, hasFullNormal bool, visit func(edited []byte, kind correctionKind, pen float64)) {
	if lo < 0 {
		lo = 0
	}
	if hi > len(keys) {
		hi = len(keys)
	}
	var stack [maxKeyboardInput + 4]byte
	n := copy(stack[:], keys)
	buf := stack[:n]

	for i := lo; i < hi; i++ {
		orig := buf[i]
		if orig == '\'' {
			continue
		}
		neighbors := keyNeighbors[orig]
		for j := 0; j < len(neighbors); j++ {
			buf[i] = neighbors[j]
			visit(buf, correctionNeighbor, correctionNeighbor.penalty())
		}
		buf[i] = orig

		// 翘舌声母邻键漏 h：后跟元音且前一字符不构成既有声母时（如 shenzhendi 的 d→sh）
		if i+1 < len(keys) && isAsciiVowel(keys[i+1]) && (i == 0 || isAsciiVowel(keys[i-1]) || keys[i-1] == 'n' || keys[i-1] == 'g' || keys[i-1] == 'r' || keys[i-1] == '\'') {
			var rStack [maxKeyboardInput + 4]byte
			copy(rStack[:i], keys[:i])
			for _, retro := range retroflexNeighborMap[orig] {
				rn := i + copy(rStack[i:], retro)
				rn += copy(rStack[rn:], keys[i+1:])
				visit(rStack[:rn], correctionRetroflex, correctionRetroflex.penalty())
			}
		}
	}
	tLo := lo
	if tLo > 0 {
		tLo--
	}
	for i := tLo; i+1 < len(buf) && i < hi; i++ {
		if buf[i] == buf[i+1] || buf[i] == '\'' || buf[i+1] == '\'' {
			continue
		}
		buf[i], buf[i+1] = buf[i+1], buf[i]
		visit(buf, correctionTranspose, correctionTranspose.penalty())
		buf[i], buf[i+1] = buf[i+1], buf[i]
	}

	var delStack [maxKeyboardInput + 4]byte
	for i := lo; i < hi; i++ {
		if keys[i] == '\'' {
			continue
		}
		kind := correctionExtraKey
		pen := correctionExtraKey.penalty()
		if i > 0 && keys[i-1] == keys[i] {
			kind = correctionRepeat
			pen = correctionRepeat.penalty()
			// 句末重复元音 a/e/o（如 nihaoo、pegnyoumennihaoo）在原串中极易被当成独立语气词“哦/啊”，适当降低重复删除惩罚
			if hasFullNormal && i == len(keys)-1 && (keys[i] == 'a' || keys[i] == 'e' || keys[i] == 'o') {
				pen = 0.35
			}
		}
		dn := copy(delStack[:i], keys[:i])
		dn += copy(delStack[dn:], keys[i+1:])
		visit(delStack[:dn], kind, pen)
	}

	insHi := hi
	if insHi < len(keys) {
		insHi++
	}
	var insStack [maxKeyboardInput + 4]byte
	for i := lo; i <= insHi && i <= len(keys); i++ {
		palatalBeforeA := i > 0 && i < len(keys) && (keys[i-1] == 'j' || keys[i-1] == 'q' || keys[i-1] == 'x') && keys[i] == 'a'
		copy(insStack[:i], keys[:i])
		copy(insStack[i+1:], keys[i:])
		insLen := len(keys) + 1
		for ch := byte('a'); ch <= 'z'; ch++ {
			pen := correctionMissingKey.penalty()
			// 舌面音 j/q/x 后接 a 漏打介音 i（如 shuijao→shuijiao 睡觉、bijao→bijiao 比较）是极高频漏键
			if palatalBeforeA && ch == 'i' {
				pen = 1.05
			}
			insStack[i] = ch
			visit(insStack[:insLen], correctionMissingKey, pen)
		}
	}
}

func enumerateSingleEditsInRange(keys string, lo, hi int, hasFullNormal bool, visit func(edited string, kind correctionKind, pen float64)) {
	enumerateSingleEditsBytesInRange(keys, lo, hi, hasFullNormal, func(edited []byte, kind correctionKind, pen float64) {
		visit(string(edited), kind, pen)
	})
}

// localWindowTrigramsValidBytes 仅检查编辑点附近的 3 字母窗口是否已消除非法三元组，用于双错键第一处零分配局部剪枝。
func localWindowTrigramsValidBytes(s []byte, checkLo, checkHi int, bm *trigramBitmap) bool {
	if checkLo < 0 {
		checkLo = 0
	}
	if checkHi > len(s) {
		checkHi = len(s)
	}
	run := 0
	for i := checkLo; i < checkHi; i++ {
		ch := s[i]
		if ch == '\'' || ch == ' ' {
			run = 0
			continue
		}
		if ch < 'a' || ch > 'z' {
			return false
		}
		run++
		if run >= 3 && !bm.has(s[i-2], s[i-1], ch) {
			return false
		}
	}
	return true
}

func localWindowTrigramsValid(s string, checkLo, checkHi int, bm *trigramBitmap) bool {
	if checkLo < 0 {
		checkLo = 0
	}
	if checkHi > len(s) {
		checkHi = len(s)
	}
	run := 0
	for i := checkLo; i < checkHi; i++ {
		ch := s[i]
		if ch == '\'' || ch == ' ' {
			run = 0
			continue
		}
		if ch < 'a' || ch > 'z' {
			return false
		}
		run++
		if run >= 3 && !bm.has(s[i-2], s[i-1], ch) {
			return false
		}
	}
	return true
}

// collectMultiTypoEdits 利用 26^3 三元组异常跨度定位长句中的两处独立错键（如 nihsoxiexiw、wozaishenzhendhichifna），
// 或单音节双邻键同错（如 zaijosn→zaijian），将原本 O(N^2 * 26^2) 的盲搜收敛到十余条合法候选。
func collectMultiTypoEdits(keys string, cfg Config, registerBytes func(edited []byte, kind correctionKind, pen float64)) {
	if len(keys) < 6 {
		return
	}
	spans := findInvalidTrigramSpans(keys, cfg.EnableFuzzy, cfg.EnableTypoCorrection)
	bm := selectTrigramBitmap(cfg.EnableFuzzy, cfg.EnableTypoCorrection)

	if len(spans) == 2 {
		s0, s1 := spans[0], spans[1]
		lo0 := max(0, s0.minIdx-1)
		hi0 := min(len(keys), s0.maxIdx+3)

		type step1 struct {
			s   string
			pen float64
		}
		seen1 := make(map[string]float64, 16)
		var step1List []step1
		enumerateSingleEditsBytesInRange(keys, lo0, hi0, false, func(ed1 []byte, _ correctionKind, pen1 float64) {
			if bytesEqualString(ed1, keys) || !isKeyboardInputBytes(ed1) {
				return
			}
			delta := len(ed1) - len(keys)
			winLo := max(0, s0.minIdx-2)
			winHi := min(len(ed1), s1.minIdx+delta)
			if !localWindowTrigramsValidBytes(ed1, winLo, winHi, bm) {
				return
			}
			if old, ok := seen1[string(ed1)]; !ok || pen1 < old {
				seen1[string(ed1)] = pen1
			}
		})
		for s, pen := range seen1 {
			step1List = append(step1List, step1{s: s, pen: pen})
			if len(step1List) >= 24 {
				break
			}
		}

		for _, st1 := range step1List {
			delta := len(st1.s) - len(keys)
			lo1 := max(0, s1.minIdx+delta-1)
			hi1 := min(len(st1.s), s1.maxIdx+delta+3)
			enumerateSingleEditsBytesInRange(st1.s, lo1, hi1, false, func(ed2 []byte, _ correctionKind, pen2 float64) {
				if !allKeyTrigramsValidBytes(ed2, bm) {
					return
				}
				registerBytes(ed2, correctionMultiEdit, st1.pen+pen2)
			})
		}
		return
	}

	// 单异常簇但在 1-edit 下无解（如 zaijosn→zaijian 同一音节连续两个邻键偏移）
	if len(spans) == 1 && len(keys) <= 14 && spans[0].maxIdx-spans[0].minIdx <= 3 {
		lo := max(0, spans[0].minIdx)
		hi := min(len(keys), spans[0].maxIdx+3)
		var stack [20]byte
		n := copy(stack[:], keys)
		buf := stack[:n]
		for i := lo; i < hi; i++ {
			origI := buf[i]
			if origI == '\'' {
				continue
			}
			nbI := keyNeighbors[origI]
			for a := 0; a < len(nbI); a++ {
				buf[i] = nbI[a]
				for j := i + 1; j < hi; j++ {
					origJ := buf[j]
					if origJ == '\'' {
						continue
					}
					nbJ := keyNeighbors[origJ]
					for b := 0; b < len(nbJ); b++ {
						buf[j] = nbJ[b]
						if allKeyTrigramsValidBytes(buf, bm) {
							registerBytes(buf, correctionMultiEdit, correctionNeighbor.penalty()*2)
						}
					}
					buf[j] = origJ
				}
			}
			buf[i] = origI
		}
	}
}

type keyboardScratch struct {
	byEdited        map[string]correctionEdit
	promises        []correctionPromise
	normalWords     map[string]bool
	seenCorrections map[string]int
	entryBuf        []Entry
	sylArena        []string
}

var keyboardScratchPool = sync.Pool{
	New: func() any {
		return &keyboardScratch{
			byEdited:        make(map[string]correctionEdit, 256),
			promises:        make([]correctionPromise, 0, 64),
			normalWords:     make(map[string]bool, 48),
			seenCorrections: make(map[string]int, maxKeyboardKeep),
			entryBuf:        make([]Entry, 0, 16),
			sylArena:        make([]string, 0, 32),
		}
	},
}

func acquireKeyboardScratch() *keyboardScratch {
	return keyboardScratchPool.Get().(*keyboardScratch)
}

func releaseKeyboardScratch(sc *keyboardScratch) {
	if len(sc.byEdited) > 2048 {
		sc.byEdited = make(map[string]correctionEdit, 256)
	} else {
		clear(sc.byEdited)
	}
	if cap(sc.promises) > 512 {
		sc.promises = make([]correctionPromise, 0, 64)
	} else {
		clear(sc.promises)
		sc.promises = sc.promises[:0]
	}
	if len(sc.normalWords) > 512 {
		sc.normalWords = make(map[string]bool, 48)
	} else {
		clear(sc.normalWords)
	}
	if len(sc.seenCorrections) > 256 {
		sc.seenCorrections = make(map[string]int, maxKeyboardKeep)
	} else {
		clear(sc.seenCorrections)
	}
	if cap(sc.entryBuf) > 128 {
		sc.entryBuf = make([]Entry, 0, 16)
	} else {
		clear(sc.entryBuf)
		sc.entryBuf = sc.entryBuf[:0]
	}
	if cap(sc.sylArena) > 256 {
		sc.sylArena = make([]string, 0, 32)
	} else {
		clear(sc.sylArena)
		sc.sylArena = sc.sylArena[:0]
	}
	keyboardScratchPool.Put(sc)
}

// keyboardCorrections 返回已经换算到统一路径代价空间的完整纠错候选。
func keyboardCorrections(normal []Candidate, keys, prevWord string, contextLen int, dict *Dict, user *UserDict, mlp *RerankMLP, cfg Config, wideContext bool) []Candidate {
	keys = normalizeKeys(keys)
	if !isKeyboardInput(keys) {
		return nil
	}

	ksc := acquireKeyboardScratch()
	defer releaseKeyboardScratch(ksc)

	hasFullNormal := len(normal) > 0 && normal[0].Full && normal[0].Aligned && !normal[0].fromAbbrev
	bm := selectTrigramBitmap(cfg.EnableFuzzy, cfg.EnableTypoCorrection)
	strictBm := selectTrigramBitmap(cfg.EnableFuzzy, false)

	byEdited := ksc.byEdited
	registerBytes := func(edited []byte, kind correctionKind, pen float64) {
		if bytesEqualString(edited, keys) || !isKeyboardInputBytes(edited) {
			return
		}
		// 26^3 音素三元组位图 O(L) 栈上零分配预筛：含不可能三元组的编辑串不产生任何 string 堆分配
		if !allKeyTrigramsValidBytes(edited, bm) {
			return
		}
		// 当原串已能完整对齐解码（如 liouge→留个/六个）时，删键不应再叠加另一条非标准音素规则（如删 l 得 iouge→有个），
		// 但删去误触键回到纯净标准拼音（如 yignwei 删 g 得 yinwei→因为）仍正常放行。
		if hasFullNormal && kind == correctionExtraKey && !allKeyTrigramsValidBytes(edited, strictBm) {
			return
		}
		if old, ok := byEdited[string(edited)]; ok {
			if pen < old.effectivePenalty() {
				byEdited[old.keys] = correctionEdit{keys: old.keys, kind: kind, penalty: pen}
			}
			return
		}
		edStr := string(edited)
		byEdited[edStr] = correctionEdit{keys: edStr, kind: kind, penalty: pen}
	}

	enumerateSingleEditsBytesInRange(keys, 0, len(keys), hasFullNormal, registerBytes)

	promises := ksc.promises[:0]
	for _, edit := range byEdited {
		if score := correctionPromiseScoreScratch(edit, prevWord, dict, user, cfg, ksc); score > 0 {
			promises = append(promises, correctionPromise{edit: edit, score: score})
		}
	}

	// 单键编辑完全无解时，启用三元组跨度引导的双错键局部联合修复
	if len(promises) == 0 && len(keys) >= 6 {
		clear(byEdited)
		collectMultiTypoEdits(keys, cfg, registerBytes)
		for _, edit := range byEdited {
			if score := correctionPromiseScoreScratch(edit, prevWord, dict, user, cfg, ksc); score > 0 {
				promises = append(promises, correctionPromise{edit: edit, score: score})
			}
		}
	}
	ksc.promises = promises
	if len(promises) == 0 {
		return nil
	}

	sort.SliceStable(promises, func(i, j int) bool {
		if promises[i].score != promises[j].score {
			return promises[i].score > promises[j].score
		}
		pi, pj := promises[i].edit.effectivePenalty(), promises[j].edit.effectivePenalty()
		if pi != pj {
			return pi < pj
		}
		return promises[i].edit.keys < promises[j].edit.keys
	})

	// 仅把已完整且音节对齐的原样候选（或保守模式下被固定保留的首选 normal[0]）视作已覆盖
	normalWords := ksc.normalWords
	for idx, c := range normal {
		if c.Full && (c.Aligned || (idx == 0 && !cfg.PreferCorrection)) {
			normalWords[c.Word] = true
		}
	}
	fb := DefaultBigramCost
	if dict != nil && dict.bigram != nil {
		fb = dict.bigram.fallbackCost()
	}
	normalTopCtxCost, normalTopHasCtx := fb, false
	if prevWord != "" && len(normal) > 0 {
		normalTopCtxCost, normalTopHasCtx = contextBigramCost(dict, prevWord, normal[0].Word, fb)
	}

	seenCorrections := ksc.seenCorrections
	var corrections []Candidate
	decodeLimit := maxKeyboardConvert
	if wideContext || prevWord != "" {
		decodeLimit = maxKeyboardContextConvert
	}
	processed := 0
	for _, item := range promises {
		if processed >= decodeLimit {
			break
		}
		processed++
		edit := item.edit
		pen := edit.effectivePenalty()
		got := convertDecodedAlignedOnly(edit.keys, prevWord, contextLen, dict, user, mlp, cfg)
		accepted := 0
		for _, cand := range got {
			if accepted >= maxKeyboardPerEdit {
				break
			}
			if cand.Word == "" || !cand.Full || !cand.Aligned || cand.fromAbbrev {
				continue
			}
			if normalWords[cand.Word] && edit.kind != correctionRepeat {
				continue
			}
			if cand.rankScore == 0 {
				continue
			}
			unified := cand.rankScore - float64(len(edit.keys)-len(keys))*charReward - pen
			// 前词搭配命中而字面首选无搭配（或搭配显著弱于纠错）时抵扣部分错键惩罚
			if prevWord != "" {
				candCtxCost, candHasCtx := contextBigramCost(dict, prevWord, cand.Word, fb)
				if (candHasCtx && (!normalTopHasCtx || normalTopCtxCost-candCtxCost >= 120)) || (!normalTopHasCtx && hasContextBigramHit(dict, prevWord, cand.Word)) {
					unified += contextCorrectionBonus
				}
			}
			cand.rankScore = unified
			cand.correction = true
			cand.correctionKind = edit.kind
			cand.correctionPenalty = pen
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

// correctionPromiseScore 用栈上 O(N) 多词覆盖 DP + 零分配完整切分缓冲评估编辑串在整句词库及前词搭配下的成词质量，
// 解决长句中间/首尾错键（如 woqushenzhem、wpmenqushenzhen）无法整串单次 LookupExact 的盲区。
func correctionPromiseScore(edit correctionEdit, prevWord string, dict *Dict, user *UserDict, cfg Config) float64 {
	ksc := acquireKeyboardScratch()
	defer releaseKeyboardScratch(ksc)
	return correctionPromiseScoreScratch(edit, prevWord, dict, user, cfg, ksc)
}

func correctionPromiseScoreScratch(edit correctionEdit, prevWord string, dict *Dict, user *UserDict, cfg Config, ksc *keyboardScratch) float64 {
	if !allKeyTrigramsValid(edit.keys, cfg.EnableFuzzy, cfg.EnableTypoCorrection) {
		return 0
	}
	maxSpan := 6
	if dict != nil && dict.maxSyl > maxSpan {
		maxSpan = min(dict.maxSyl, 8)
	}

	best := 0.0
	withFullSegmentations(edit.keys, cfg, maxKeyboardSegs, func(segs []Seg) {
		var dp [40]float64
		for _, seg := range segs {
			if seg.Partial || len(seg.Syls) == 0 || len(seg.Syls) >= len(dp) {
				continue
			}
			n := len(seg.Syls)
			for i := 1; i <= n; i++ {
				dp[i] = -1e12
			}
			dp[0] = 0

			for i := 0; i < n; i++ {
				if dp[i] < -1e11 {
					continue
				}
				limL := min(maxSpan, n-i)
				for L := 1; L <= limL; L++ {
					span := seg.Syls[i : i+L]
					s, topWord := bestEntryScoreAndWordScratch(span, prevWord, i == 0, dict, user, ksc)
					if s <= 0 {
						continue
					}
					spanScore := s * float64(L)
					if i > 0 {
						// Penalize extra word splits rather than inflating L>=2 over 1-syllable
						// transpositions (so laing→liang "两" is not drowned by 2-syllable insertions).
						spanScore -= 240.0
					}
					if i == 0 && prevWord != "" && topWord != "" && hasContextBigramHit(dict, prevWord, topWord) {
						spanScore += 520.0 * float64(L)
					}
					fUnits := sumU8(seg.Fuzzy, i, i+L)
					if fUnits > 0 {
						spanScore -= 70.0 * float64(fUnits)
					}
					if cand := dp[i] + spanScore; cand > dp[i+L] {
						dp[i+L] = cand
					}
				}
			}
			if dp[n] > 0 {
				avg := dp[n]/float64(n) - edit.effectivePenalty()*20.0
				if avg > best {
					best = avg
				}
			}
		}
	})
	return best
}

func bestEntryScoreAndWord(syls []string, prevWord string, atStart bool, dict *Dict, user *UserDict) (float64, string) {
	ksc := acquireKeyboardScratch()
	defer releaseKeyboardScratch(ksc)
	return bestEntryScoreAndWordScratch(syls, prevWord, atStart, dict, user, ksc)
}

func bestEntryScoreAndWordScratch(syls []string, prevWord string, atStart bool, dict *Dict, user *UserDict, ksc *keyboardScratch) (float64, string) {
	var best float64
	var bestWord string
	if dict != nil {
		lim := 1
		if atStart && prevWord != "" {
			lim = 4
		}
		ksc.entryBuf = ksc.entryBuf[:0]
		ksc.sylArena = ksc.sylArena[:0]
		es := dict.appendExactLimitInto(ksc.entryBuf, syls, lim, &ksc.sylArena)
		ksc.entryBuf = es
		for i := range es {
			sc := entryDisplayScore(es[i])
			if atStart && prevWord != "" && hasContextBigramHit(dict, prevWord, es[i].Word) {
				if sc+400 > best {
					best = sc
					bestWord = es[i].Word
				}
				continue
			}
			if sc > best {
				best = sc
				if bestWord == "" {
					bestWord = es[i].Word
				}
			}
		}
	}
	if user != nil {
		for _, ent := range user.Lookup(syls, false) {
			sc := entryDisplayScore(ent)
			if sc > best {
				best = sc
				bestWord = ent.Word
			}
		}
	}
	return best, bestWord
}

func entryDisplayScore(ent Entry) float64 {
	if ent.RawCost > 0 {
		return SysCostToScore(int(ent.RawCost))
	}
	if ent.Score > 0 && ent.Score < 200 {
		// Synthetic test dicts added via AddWord(..., score<=100) have RawCost==0;
		// map them onto the same positive range so promise scoring stays > 0.
		return 400 + ent.Score*10
	}
	return ent.Score
}

func mergeCorrectionCandidates(normal, corrections []Candidate, cfg Config, showLimit int) []Candidate {
	return mergeCorrectionCandidatesWithKeys(normal, corrections, cfg, showLimit, "")
}

// mergeCorrectionCandidatesWithKeys 把正常路径和纠错路径放进同一个受 MaxCandidates
// 约束的候选池。正常候选之间保留正常的 MLP 层内顺序；纠错候选按统一路径分插入应得位置。
func mergeCorrectionCandidatesWithKeys(normal, corrections []Candidate, cfg Config, showLimit int, keys string) []Candidate {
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
	for idx, c := range normal {
		if c.Full && (c.Aligned || (idx == 0 && !cfg.PreferCorrection)) {
			seen[c.Word] = true
		}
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

	if len(normal) > 0 {
		if showLimit > len(corrections) {
			showLimit = len(corrections)
		}
		corrections = corrections[:showLimit]
	} else if len(corrections) > maxKeyboardInvalid {
		corrections = corrections[:maxKeyboardInvalid]
	}

	// Replace a matching partial entry, or a non-leading unaligned prefix-completion
	// entry (e.g. peng+yo*→朋友 at rank #9), when its complete aligned correction
	// survived the display budget. Never delete normal[0] when it is already a full
	// conservative literal head (such as shenem→神恶魔 when PreferCorrection is false).
	for _, c := range corrections {
		for i, n := range normal {
			if n.Word != c.Word {
				continue
			}
			if !n.Full || (!n.Aligned && (i > 0 || cfg.PreferCorrection)) {
				normal = append(normal[:i:i], normal[i+1:]...)
				break
			}
		}
	}

	protectAbbrev := len(normal) > 0 && isProtectedAbbrev(normal[0], keys)

	lead := -1
	if len(normal) > 0 && !protectAbbrev && (cfg.PreferCorrection || !normal[0].Full || normal[0].Src == SourceRaw || (normal[0].fromAbbrev && !normal[0].Aligned)) {
		for i, c := range corrections {
			if utf8.RuneCountInString(c.Word) < 2 {
				continue
			}
			if normal[0].fromAbbrev {
				// 简拼回退分与 Viterbi 路径分不同量纲：未对齐的长串续写（如 jintisn→今天是你生日）
				// 只需纠错本身足够成词；已对齐的三段弱拼凑（如 nihso→你会送）则要求高单键置信度，避免拉近压过来南宫。
				perKey := 0.0
				if len(keys) > 0 {
					perKey = c.rankScore / float64(len(keys))
				}
				if (!normal[0].Aligned && c.rankScore >= 3.6) || (cfg.PreferCorrection && c.rankScore >= 3.8 && perKey >= 0.65) {
					lead = i
					break
				}
				continue
			}
			if normal[0].Src == SourceRaw || c.rankScore >= normal[0].rankScore+correctionLeadMargin {
				lead = i
				break
			}
		}
	}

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

	finalizePresentationScores(out)
	return out
}

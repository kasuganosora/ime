package imecore

// vmode.go — v 前缀部件拆字拼音、通俗偏旁别名、h/s/p/n/z 笔顺（含 ? 通配）与部首+笔画混合查字引擎。

import (
	"cmp"
	"slices"
	"strings"
	"unicode/utf8"
)

type vmodeKind uint8

const (
	vmodeNone      vmodeKind = 0
	vmodeComponent vmodeKind = 1
	vmodeStroke    vmodeKind = 2
)

const vmodeBareGuideHint = "拆字/笔画: 部件拼音(如 vhuohuo→炎) · 笔画hspnz(如 vszszh→凹, ?通配)"

type radicalAliasSpec struct {
	tagMask    uint64
	primarySyl string
}

// radGenericPenalty Synchronized with RADICAL_SPECS[tag][3] in tools/dicts/build_radical.py.
var radGenericPenalty = [33]int{
	0:  0,
	1:  80,  // 氵
	2:  220, // 扌 (distinguishes 扌 from literal 手 so vshoufen -> 掰 #1, vtishoufen -> 扮 #1)
	3:  60,  // 亻
	4:  40,  // 艹
	5:  60,  // 忄
	6:  0,   // 辶
	7:  0,   // 阝
	8:  40,  // 犭
	9:  0,   // 宀
	10: 40,  // 纟
	11: 40,  // 钅
	12: 40,  // 讠
	13: 40,  // 饣
	14: 20,  // 礻
	15: 40,  // 衤
	16: 20,  // ⺮
	17: 0,   // 疒
	18: 60,  // 灬
	19: 40,  // 刂
	20: 160, // 冫 (ranks behind 氵 on generic "shui", #1 on "liangdian"/"bing")
	21: 0,   // 攵
	22: 0,   // 冖
	23: 40,  // 囗
	24: 0,   // 冂
	25: 0,   // 匚
	26: 60,  // 彳
	27: 0,   // 爫
	28: 0,   // 罒
	29: 20,  // 𤣩
	30: 20,  // 𧾷
	31: 0,   // ⺼
	32: 0,   // 卩
}

var radTagAliases = [33][]string{
	1:  {"sanshui", "sandianshui"},
	2:  {"tishou", "tishoupang"},
	3:  {"danren", "danrenpang"},
	4:  {"caotou", "caozitou"},
	5:  {"shuxin", "shuxinpang"},
	6:  {"zhichuo", "zouzhi"},
	7:  {"erdao", "shuanger"},
	8:  {"fanquan", "quanpang"},
	9:  {"baogai", "baogaitou"},
	10: {"jiaosi", "jiaosipang"},
	11: {"jinzi", "jinzipang"},
	12: {"yanzi", "yanzipang"},
	13: {"shizi", "shizipang"},
	14: {"shizi", "shizipang"},
	15: {"yizi", "yizipang"},
	16: {"zhutou", "zhuzitou"},
	17: {"bingzi", "bingzitou"},
	18: {"sidian", "sidianhuo"},
	19: {"lidao", "lidaopang"},
	20: {"liangdian", "liangdianshui"},
	21: {"fanwen", "fanwenpang"},
	22: {"tubao", "pingbao"},
	23: {"fangkuang", "guozikuang"},
	24: {"tongkuang", "tongzikuang"},
	25: {"sankuang"},
	26: {"shuangren", "shuangrenpang"},
	27: {"zhaozitou"},
	28: {"sizitou"},
	29: {"xiewang", "wangzipang"},
	30: {"zuzi", "zuzipang"},
	31: {"rouzi", "yuezipang"},
	32: {"daner", "danerpang"},
}

var radTagPrimarySyl = [33]string{
	1: "shui", 2: "shou", 3: "ren", 4: "cao", 5: "xin", 6: "zou", 7: "er", 8: "quan",
	9: "bao", 10: "si", 11: "jin", 12: "yan", 13: "shi", 14: "shi", 15: "yi", 16: "zhu",
	17: "bing", 18: "huo", 19: "dao", 20: "bing", 21: "wen", 22: "mi", 23: "wei", 24: "tong",
	25: "kuang", 26: "chi", 27: "zhao", 28: "si", 29: "wang", 30: "zu", 31: "yue", 32: "er",
}

var (
	colloquialAliasMap   map[string]radicalAliasSpec
	colloquialAliasNames []string
	maxVModeTokenLen     int
)

func init() {
	colloquialAliasMap = make(map[string]radicalAliasSpec, 64)
	maxVModeTokenLen = 6
	for tag := 1; tag < len(radTagAliases); tag++ {
		ps := radTagPrimarySyl[tag]
		for _, a := range radTagAliases[tag] {
			prev, exists := colloquialAliasMap[a]
			if !exists {
				colloquialAliasNames = append(colloquialAliasNames, a)
				prev.primarySyl = ps
			}
			prev.tagMask |= uint64(1) << uint(tag)
			colloquialAliasMap[a] = prev
			if len(a) > maxVModeTokenLen {
				maxVModeTokenLen = len(a)
			}
		}
	}
	slices.Sort(colloquialAliasNames)
}

func formatStrokeGlyphs(strokes string) string {
	if strokes == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(strokes) * 3)
	for i := 0; i < len(strokes); i++ {
		switch strokes[i] {
		case 'h':
			b.WriteString("一")
		case 's':
			b.WriteString("丨")
		case 'p':
			b.WriteString("丿")
		case 'n':
			b.WriteString("丶")
		case 'z':
			b.WriteString("𠃍")
		case '?':
			b.WriteByte('?')
		}
	}
	return b.String()
}

func isStrokeOrWildcardByte(ch byte) bool {
	return ch == 'h' || ch == 's' || ch == 'p' || ch == 'n' || ch == 'z' || ch == '?'
}

func isAllStrokeOrWildcard(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isStrokeOrWildcardByte(s[i]) {
			return false
		}
	}
	return true
}

func normalizeVModeInput(keys string) string {
	s := strings.ToLower(strings.TrimSpace(keys))
	s = strings.ReplaceAll(s, "ü", "v")
	s = strings.ReplaceAll(s, "u:", "v")
	return s
}

func isVModeTrigger(keys string, cfg Config) bool {
	if cfg.DisableVMode || len(keys) == 0 {
		return false
	}
	ch0 := keys[0]
	return ch0 == 'v' || ch0 == 'V'
}

type vmodeTokenParse struct {
	fullToks     []string
	trailPref    string
	trailStrokes string
}

func canonicalVToken(tok string, rd *RadicalDict) (string, bool) {
	if _, ok := colloquialAliasMap[tok]; ok {
		return tok, true
	}
	if _, ok := rd.lookupSylID(tok); ok {
		return tok, true
	}
	if ortho := orthographicUmlautOf(tok); ortho != "" {
		if _, ok := rd.lookupSylID(ortho); ok {
			return ortho, true
		}
	}
	return "", false
}

func hasAnyVTokenPrefix(pref string, rd *RadicalDict) bool {
	if pref == "" || len(pref) > maxVModeTokenLen {
		return false
	}
	if rd.hasSylWithPrefix(pref) {
		return true
	}
	if op := orthographicPrefixOf(pref); op != "" && rd.hasSylWithPrefix(op) {
		return true
	}
	for _, a := range colloquialAliasNames {
		if len(a) > len(pref) && strings.HasPrefix(a, pref) {
			return true
		}
	}
	return false
}

const (
	maxVModeParses     = 32
	maxVModeComponents = 12
	maxVModeDFSSteps   = 2048
)

func isValidVModeBodyByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || b == '?' || b == '\'' || b == ' ' || b == '\t'
}

func segmentVModeBody(body string, rd *RadicalDict) []vmodeTokenParse {
	if body == "" {
		return nil
	}
	for i := 0; i < len(body); i++ {
		if !isValidVModeBodyByte(body[i]) {
			return nil
		}
	}
	rawChunks := strings.FieldsFunc(body, func(r rune) bool {
		return r == '\'' || r == ' ' || r == '\t'
	})
	if len(rawChunks) == 0 || len(rawChunks) > maxVModeComponents {
		return nil
	}

	var out []vmodeTokenParse
	cur := make([]string, 0, maxVModeComponents)
	dead := make(map[uint32]struct{}, 64)
	steps := 0

	var dfsChunk func(chunkIdx, pos int)
	dfsChunk = func(chunkIdx, pos int) {
		if len(out) >= maxVModeParses || steps >= maxVModeDFSSteps {
			return
		}
		if chunkIdx == len(rawChunks) {
			if len(cur) >= 2 {
				out = append(out, vmodeTokenParse{
					fullToks: append([]string(nil), cur...),
				})
			}
			return
		}
		chunk := rawChunks[chunkIdx]
		if pos == len(chunk) {
			dfsChunk(chunkIdx+1, 0)
			return
		}

		depth := len(cur)
		stateKey := (uint32(chunkIdx) << 20) | (uint32(pos) << 4) | uint32(depth)
		if _, isDead := dead[stateKey]; isDead {
			return
		}
		beforeOut := len(out)
		steps++

		rem := chunk[pos:]
		atLastChunk := chunkIdx == len(rawChunks)-1

		if depth < maxVModeComponents {
			maxL := maxVModeTokenLen
			if maxL > len(rem) {
				maxL = len(rem)
			}
			for L := maxL; L >= 1; L-- {
				if canon, ok := canonicalVToken(rem[:L], rd); ok {
					cur = append(cur, canon)
					dfsChunk(chunkIdx, pos+L)
					cur = cur[:len(cur)-1]
					if len(out) >= maxVModeParses || steps >= maxVModeDFSSteps {
						return
					}
				}
			}
		}

		if atLastChunk && depth >= 1 && depth < maxVModeComponents {
			if isAllStrokeOrWildcard(rem) {
				out = append(out, vmodeTokenParse{
					fullToks:     append([]string(nil), cur...),
					trailStrokes: rem,
				})
			}
			if len(rem) <= 6 && hasAnyVTokenPrefix(rem, rd) {
				out = append(out, vmodeTokenParse{
					fullToks:  append([]string(nil), cur...),
					trailPref: rem,
				})
			}
		}

		if len(out) == beforeOut && len(out) < maxVModeParses && steps < maxVModeDFSSteps {
			dead[stateKey] = struct{}{}
		}
	}

	dfsChunk(0, 0)
	return out
}

func (rd *RadicalDict) matchTokenToComp(tok string, comp *imcrComp) (int, bool) {
	if spec, isAlias := colloquialAliasMap[tok]; isAlias {
		if comp.radTag != 0 && (spec.tagMask&(uint64(1)<<uint(comp.radTag))) != 0 {
			return 0, true
		}
		return 0, false
	}
	sid, ok := rd.lookupSylID(tok)
	if !ok {
		return 0, false
	}
	var idx int
	switch {
	case comp.primarySyl == sid:
		idx = 0
	case comp.altSyl1 == sid:
		idx = 1
	case comp.altSyl2 == sid:
		idx = 2
	default:
		return 0, false
	}
	pen := idx * 40
	if int(comp.radTag) < len(radGenericPenalty) {
		pen += radGenericPenalty[comp.radTag]
	}
	return pen, true
}

func (rd *RadicalDict) matchPrefixToComp(pref string, comp *imcrComp) (int, bool) {
	if int(comp.radTag) > 0 && int(comp.radTag) < len(radTagAliases) {
		for _, a := range radTagAliases[comp.radTag] {
			if strings.HasPrefix(a, pref) {
				return 20, true
			}
		}
	}
	op := orthographicPrefixOf(pref)
	sids := [3]uint16{comp.primarySyl, comp.altSyl1, comp.altSyl2}
	for idx, sid := range sids {
		if sid == imcrNoSyl {
			continue
		}
		sy := rd.sylString(sid)
		if strings.HasPrefix(sy, pref) || (op != "" && strings.HasPrefix(sy, op)) {
			pen := 30 + idx*40
			if int(comp.radTag) < len(radGenericPenalty) {
				pen += radGenericPenalty[comp.radTag]
			}
			return pen, true
		}
	}
	return 0, false
}

func (rd *RadicalDict) matchBagRecursive(toks []string, compIDs []uint16, usedMask uint16, idx int, accPen int, bestPen *int) {
	if idx == len(toks) {
		if accPen < *bestPen {
			*bestPen = accPen
		}
		return
	}
	if accPen >= *bestPen {
		return
	}
	tok := toks[idx]
	for j, cid := range compIDs {
		bit := uint16(1) << uint(j)
		if usedMask&bit != 0 {
			continue
		}
		if mp, ok := rd.matchTokenToComp(tok, &rd.comps[cid]); ok {
			rd.matchBagRecursive(toks, compIDs, usedMask|bit, idx+1, accPen+mp, bestPen)
		}
	}
}

func strokeMatchesPattern(s, pat string, exactOnly bool) bool {
	if exactOnly && len(s) != len(pat) {
		return false
	}
	if len(s) < len(pat) {
		return false
	}
	for i := 0; i < len(pat); i++ {
		if pat[i] != '?' && s[i] != pat[i] {
			return false
		}
	}
	return true
}

var sortedStrokeAlphabet = [5]byte{'h', 'n', 'p', 's', 'z'}

func isAllWildcardSuffix(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != '?' {
			return false
		}
	}
	return len(s) > 0
}

// searchStrokeIndex traverses the lexicographically sorted StrokeIndex using O(log N) range narrowing,
// switching to a strokeLen-filtered linear scan once the candidate range is small (<= 128) or the remaining tail is all '?' wildcards.
func (rd *RadicalDict) searchStrokeIndex(pat string, visit func(se *imcrStrokeEntry, s string, exact bool)) {
	n := len(rd.strokeIndex)
	if n == 0 || pat == "" {
		return
	}
	// Maximum stroke length stored in imcrStrokeEntry is 127.
	if len(pat) > 127 {
		return
	}
	const (
		maxPrefixVisitPerLeaf = 96
		linearScanThreshold   = 128
	)
	patLen := len(pat)

	var rec func(pos, lo, hi int)
	rec = func(pos, lo, hi int) {
		if lo >= hi {
			return
		}
		if pos == patLen {
			prefCount := 0
			for i := lo; i < hi; i++ {
				se := &rd.strokeIndex[i]
				slen := int(se.strokeLen())
				if slen < patLen {
					continue
				}
				if slen == patLen {
					visit(se, rd.strokeEntryString(se), true)
				} else if prefCount < maxPrefixVisitPerLeaf {
					visit(se, rd.strokeEntryString(se), false)
					prefCount++
				}
			}
			return
		}

		// Fast path 1: remaining pattern suffix is 3+ pure '?' wildcards — every entry in [lo, hi)
		// already matched pat[:pos], so length >= patLen is both necessary and sufficient.
		if patLen-pos >= 3 && isAllWildcardSuffix(pat[pos:]) {
			prefCount := 0
			for i := lo; i < hi; i++ {
				se := &rd.strokeIndex[i]
				slen := int(se.strokeLen())
				if slen < patLen {
					continue
				}
				if slen == patLen {
					visit(se, rd.strokeEntryString(se), true)
				} else if prefCount < maxPrefixVisitPerLeaf*2 {
					visit(se, rd.strokeEntryString(se), false)
					prefCount++
				}
			}
			return
		}

		// Fast path 2: range is already small (<= 128) or starts with 3+ consecutive '?' wildcards
		// (where 5^3 = 125 binary-search branches would cover the entire [lo, hi) slice anyway) —
		// linearly scan with packed strokeLen pre-filtering.
		if hi-lo <= linearScanThreshold || (patLen-pos >= 3 && pat[pos] == '?' && pat[pos+1] == '?' && pat[pos+2] == '?') {
			tailPat := pat[pos:]
			prefCount := 0
			for i := lo; i < hi; i++ {
				se := &rd.strokeIndex[i]
				slen := int(se.strokeLen())
				if slen < patLen {
					continue
				}
				s := rd.strokeEntryString(se)
				if len(s) < patLen || !strokeMatchesPattern(s[pos:], tailPat, false) {
					continue
				}
				if slen == patLen {
					visit(se, s, true)
				} else if prefCount < maxPrefixVisitPerLeaf {
					visit(se, s, false)
					prefCount++
				}
			}
			return
		}

		narrow := func(ch byte) (int, int) {
			// Skip entries shorter than pos+1 (which sort before any entry of length >= pos+1 sharing prefix pat[:pos])
			l, r := lo, hi
			for l < r {
				mid := int(uint(l+r) >> 1)
				s := rd.strokeEntryString(&rd.strokeIndex[mid])
				if len(s) <= pos || s[pos] < ch {
					l = mid + 1
				} else {
					r = mid
				}
			}
			subLo := l
			r = hi
			for l < r {
				mid := int(uint(l+r) >> 1)
				s := rd.strokeEntryString(&rd.strokeIndex[mid])
				if len(s) <= pos || s[pos] <= ch {
					l = mid + 1
				} else {
					r = mid
				}
			}
			return subLo, l
		}

		if pat[pos] == '?' {
			for _, ch := range sortedStrokeAlphabet {
				subLo, subHi := narrow(ch)
				rec(pos+1, subLo, subHi)
			}
			return
		}
		subLo, subHi := narrow(pat[pos])
		rec(pos+1, subLo, subHi)
	}

	rec(0, 0, n)
}

type vmodeHit struct {
	charIdx uint32
	cost    int
	kind    vmodeKind
	strokes string
}

// Query 执行 v 模式拆字、笔画、? 通配及部首+笔画混合查询，返回按综合代价升序排列的候选。
// 若输入不是合法的多部件或笔画查询（如 vhi、vhifan、viannao），返回 nil 以便上层无缝回退到首键纠错。
func (rd *RadicalDict) Query(rawKeys string, maxOut int) []Candidate {
	if rd == nil {
		return nil
	}
	norm := normalizeVModeInput(rawKeys)
	if len(norm) < 2 || norm[0] != 'v' {
		return nil
	}
	body := norm[1:]
	if maxOut <= 0 {
		maxOut = 20
	}

	rd.mu.RLock()
	defer rd.mu.RUnlock()
	if len(rd.chars) == 0 {
		return nil
	}

	bestByChar := make(map[uint32]vmodeHit, 64)
	recordHit := func(cidx uint32, cost int, kind vmodeKind, strokes string) {
		if prev, exists := bestByChar[cidx]; !exists || cost < prev.cost || (cost == prev.cost && kind == vmodeStroke && prev.kind != vmodeStroke) {
			bestByChar[cidx] = vmodeHit{
				charIdx: cidx,
				cost:    cost,
				kind:    kind,
				strokes: strokes,
			}
		}
	}

	pureStroke := !strings.ContainsAny(body, "' \t") && isAllStrokeOrWildcard(body)

	// 1. 纯笔画查字（精确匹配 + 前缀匹配 + ? 单笔画通配）
	if pureStroke {
		rd.searchStrokeIndex(body, func(se *imcrStrokeEntry, s string, exact bool) {
			if se.charIdx >= uint32(len(rd.chars)) || s == "" {
				return
			}
			ch := &rd.chars[se.charIdx]
			eff := int(ch.rawCost)
			if !ch.in8105() {
				eff += 600
			}
			if len(s) >= 3 && ch.isStrokeTarget() {
				eff -= 740
			}
			if se.isVariant() {
				eff += 350
			}
			if exact {
				recordHit(se.charIdx, eff, vmodeStroke, s)
			} else {
				extraLen := len(s) - len(body)
				recordHit(se.charIdx, eff+450+extraLen*90, vmodeStroke, s)
			}
		})
	}

	// 2. 2..4 部件声母首字母简拼（如 vhhh->焱, vmmm->森/毳/骉, vjjj->鑫）
	cleanLetters := true
	allSameLetter := len(body) >= 2
	for i := 0; i < len(body); i++ {
		if body[i] < 'a' || body[i] > 'z' {
			cleanLetters = false
			break
		}
		if body[i] != body[0] {
			allSameLetter = false
		}
	}
	if cleanLetters && len(body) >= 2 && len(body) <= 4 && (!pureStroke || allSameLetter) {
		var single [1]uint32
		var initKey [4]byte
		copy(initKey[:], body)
		h64 := fnv64aBytes(initKey[:len(body)])
		for _, didx := range rd.byInitHash.lookup(h64, &single) {
			if uint64(didx) >= uint64(len(rd.decomps)) {
				continue
			}
			dc := &rd.decomps[didx]
			cidx := dc.charIdx()
			clen := int(dc.compLen())
			if clen != len(body) || cidx >= uint32(len(rd.chars)) || uint64(dc.compOff)+uint64(clen) > uint64(len(rd.compStream)) {
				continue
			}
			compIDs := rd.compStream[dc.compOff : int(dc.compOff)+clen]
			allRawStroke := true
			allSameComp := true
			initMatch := true
			for k := 0; k < clen; k++ {
				if int(compIDs[k]) >= len(rd.comps) {
					initMatch = false
					break
				}
				comp := &rd.comps[compIDs[k]]
				if !comp.isRawStroke() {
					allRawStroke = false
				}
				if compIDs[k] != compIDs[0] {
					allSameComp = false
				}
				b := body[k]
				okInit := false
				for _, sid := range [3]uint16{comp.primarySyl, comp.altSyl1, comp.altSyl2} {
					if sid != imcrNoSyl {
						sy := rd.sylString(sid)
						if len(sy) > 0 && sy[0] == b {
							okInit = true
							break
						}
					}
				}
				if !okInit {
					initMatch = false
					break
				}
			}
			if !initMatch || allRawStroke {
				continue
			}
			ch := &rd.chars[cidx]
			c := int(ch.rawCost) + dc.basePenalty()
			if !ch.in8105() {
				c += 600
			}
			if allSameLetter && allSameComp {
				c -= 900
			} else {
				c += 380
			}
			recordHit(cidx, c, vmodeComponent, "")
		}
	}

	// 3. 部件拼音（有序精确、有序前缀、无序部件袋、末部件拼音前缀、以及部首+笔画混合查字）
	parses := segmentVModeBody(body, rd)
	var single [1]uint32
	for _, p := range parses {
		firstTok := p.fullToks[0]
		var seedSylStr string
		if spec, isAlias := colloquialAliasMap[firstTok]; isAlias {
			seedSylStr = spec.primarySyl
		} else {
			seedSylStr = firstTok
		}
		firstSID, hasFirstSID := rd.lookupSylID(seedSylStr)

		evalDecomp := func(didx uint32, allowBag bool) {
			if uint64(didx) >= uint64(len(rd.decomps)) {
				return
			}
			dc := &rd.decomps[didx]
			cidx := dc.charIdx()
			clen := int(dc.compLen())
			if clen < 2 || cidx >= uint32(len(rd.chars)) || uint64(dc.compOff)+uint64(clen) > uint64(len(rd.compStream)) {
				return
			}
			compIDs := rd.compStream[dc.compOff : int(dc.compOff)+clen]
			for _, cid := range compIDs {
				if int(cid) >= len(rd.comps) {
					return
				}
			}
			ch := &rd.chars[cidx]
			baseCost := int(ch.rawCost) + dc.basePenalty()
			if !ch.in8105() {
				baseCost += 550
			}

			if p.trailStrokes != "" {
				k := len(p.fullToks)
				if clen <= k {
					return
				}
				mpen := 0
				usedStrokes := 0
				for i := 0; i < k; i++ {
					comp := &rd.comps[compIDs[i]]
					mp, ok := rd.matchTokenToComp(p.fullToks[i], comp)
					if !ok {
						return
					}
					mpen += mp
					usedStrokes += comp.strokeLen()
				}
				chStrk := rd.charStroke(ch)
				if usedStrokes <= 0 || len(chStrk) <= usedStrokes {
					return
				}
				remStrk := chStrk[usedStrokes:]
				if strokeMatchesPattern(remStrk, p.trailStrokes, true) {
					recordHit(cidx, baseCost+mpen, vmodeComponent, "")
				} else if strokeMatchesPattern(remStrk, p.trailStrokes, false) {
					extra := len(remStrk) - len(p.trailStrokes)
					recordHit(cidx, baseCost+mpen+180+extra*50, vmodeComponent, "")
				}
				return
			}

			needLen := len(p.fullToks)
			if p.trailPref != "" {
				needLen++
			}
			if clen >= needLen {
				mpen := 0
				okOrd := true
				for i, tok := range p.fullToks {
					mp, ok := rd.matchTokenToComp(tok, &rd.comps[compIDs[i]])
					if !ok {
						okOrd = false
						break
					}
					mpen += mp
				}
				if okOrd && p.trailPref != "" {
					mp, ok := rd.matchPrefixToComp(p.trailPref, &rd.comps[compIDs[len(p.fullToks)]])
					if !ok {
						okOrd = false
					} else {
						mpen += mp
					}
				}
				if okOrd {
					extraComps := clen - needLen
					cost := baseCost + mpen
					if extraComps > 0 || p.trailPref != "" {
						cost += 260 + extraComps*180
					}
					recordHit(cidx, cost, vmodeComponent, "")
					return
				}
			}

			if allowBag && p.trailPref == "" && clen == len(p.fullToks) && clen <= 6 {
				const infPen = 1 << 29
				bestBag := infPen
				rd.matchBagRecursive(p.fullToks, compIDs, 0, 0, 0, &bestBag)
				if bestBag < infPen {
					recordHit(cidx, baseCost+bestBag+220, vmodeComponent, "")
				}
			}
		}

		// 3a. O(1) exact ordered & unordered bag lookup via pre-indexed HashCSR
		if p.trailPref == "" && p.trailStrokes == "" && len(p.fullToks) <= 12 {
			var sidBuf [12]uint16
			allHaveSID := true
			for i, tok := range p.fullToks {
				sName := tok
				if spec, isAlias := colloquialAliasMap[tok]; isAlias {
					sName = spec.primarySyl
				}
				sid, ok := rd.lookupSylID(sName)
				if !ok {
					allHaveSID = false
					break
				}
				sidBuf[i] = sid
			}
			if allHaveSID {
				sids := sidBuf[:len(p.fullToks)]
				for _, didx := range rd.byOrdSyl.lookup(fnv64aU16Slice(sids), &single) {
					evalDecomp(didx, false)
				}
				slices.Sort(sids)
				for _, didx := range rd.byBagSyl.lookup(fnv64aU16Slice(sids), &single) {
					evalDecomp(didx, true)
				}
			}
		}

		// 3b. First-syllable CSR scan for multi-component prefix, trailing syllable prefix, and radical+stroke mixed queries
		if hasFirstSID && int(firstSID)+1 < len(rd.fsOffsets) {
			lo := rd.fsOffsets[firstSID]
			hi := rd.fsOffsets[firstSID+1]
			if lo <= hi && uint64(hi) <= uint64(len(rd.fsValues)) {
				for _, didx := range rd.fsValues[lo:hi] {
					evalDecomp(didx, false)
				}
			}
		}
	}

	if len(bestByChar) == 0 {
		return nil
	}

	hits := make([]vmodeHit, 0, len(bestByChar))
	for _, h := range bestByChar {
		hits = append(hits, h)
	}
	slices.SortFunc(hits, func(a, b vmodeHit) int {
		if a.cost != b.cost {
			return cmp.Compare(a.cost, b.cost)
		}
		ca, cb := &rd.chars[a.charIdx], &rd.chars[b.charIdx]
		if ca.rawCost != cb.rawCost {
			return cmp.Compare(ca.rawCost, cb.rawCost)
		}
		return cmp.Compare(ca.runeVal, cb.runeVal)
	})
	if len(hits) > maxOut {
		hits = hits[:maxOut]
	}

	out := make([]Candidate, len(hits))
	var utf8Buf [4]byte
	for i, h := range hits {
		ch := &rd.chars[h.charIdx]
		wLen := utf8.EncodeRune(utf8Buf[:], rune(ch.runeVal))
		word := string(utf8Buf[:wLen])
		py := rd.sylString(ch.learnSylID)
		tone := rd.charTone(ch)
		rawRank := 20.0 - float64(h.cost)/400.0
		out[i] = Candidate{
			Word:              word,
			Pinyin:            py,
			ReadingAnnotation: tone,
			Score:             rawRank,
			Src:               SourceSys,
			ConsumedChars:     len(rawKeys),
			Full:              true,
			Aligned:           true,
			rankScore:         rawRank,
			rawCost:           int(ch.rawCost),
			vmodeKind:         h.kind,
			vmodeStrokes:      h.strokes,
		}
	}
	finalizePresentationScores(out)
	return cloneCandidatesToHeap(out)
}

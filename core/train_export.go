package imecore

// train_export.go — 导出与线上完全同构的候选及其 101 维 MLP 输入特征（供离线重排模型训练，避免训练/推理特征漂移）。

import (
	"errors"
	"strings"
)

// RerankSample 是一次普通解码中、层内重排前的候选快照。
// Layer 为 exact、cont 或 prefix，Rank 从 0 开始，Score 为原始路径分。
// MLPScore 是已加载 IMCM 的原始输出，尚未做换首保护或展示分转换。
type RerankSample struct {
	Layer    string
	Rank     int
	Word     string
	Pinyin   string
	Score    float64
	Full     bool
	Aligned  bool
	Features [MLPInputDim]float32
	MLPScore float32
}

type rerankInput struct {
	layer string
	list  []Candidate
	feats []FeatEntry
}

// ExtractRerankSamples 导出已去重、排序、裁剪的三个重排层，包含单候选层。
// 需要已加载 rich IMCM，临时启用特征提取，不修改引擎开关或候选顺序。
// 有前文时取带前文的解码分支，不包含额外的无前文对照和键盘纠错探针。
func (e *Engine) ExtractRerankSamples(keys, prevWord string) ([]RerankSample, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if !e.mlp.isRichNative() {
		return nil, errors.New("rerank sample export requires a loaded rich IMCM model")
	}
	cfg, user := e.cfg, e.user
	cfg.EnableRerank = true
	if cfg.DisablePersonalization {
		user = nil
	}
	if e.radical != nil && isVModeTrigger(keys, cfg) && len(e.radical.Query(keys, cfg.MaxCandidates)) != 0 {
		return nil, nil
	}
	prev, contextLen := resolveConvertContext(e.dict, prevWord)
	if prev != "" && isSingleSyllableInput(normalizeKeys(keys), cfg) {
		cfg.MaxCandidates = 100 // 同 ConvertWithContext 的单音节扩池
	}
	var rows []RerankSample
	convertDecodedRawInspect(keys, prev, contextLen, e.dict, user, e.mlp, cfg, false, func(inputs [3]rerankInput) {
		total := 0
		for _, in := range inputs {
			total += len(in.list)
		}
		rows = make([]RerankSample, total)
		pos := 0
		for _, in := range inputs {
			// 池化字符串和 mmap 视图都不能逃逸到调用方。
			for i, c := range cloneCandidatesToHeap(in.list) {
				row := &rows[pos]
				row.Layer, row.Rank = in.layer, i
				row.Word, row.Pinyin = c.Word, c.Pinyin
				row.Score, row.Full, row.Aligned = c.Score, c.Full, c.Aligned
				buildNativeFeaturesInto(&in.feats[i], c.Score, in.list[0].Score, i, len(in.list), &row.Features)
				row.MLPScore = e.mlp.scoreArray(&row.Features)
				pos++
			}
		}
	})
	return rows, nil
}

// CandidateSample 表示单条候选及其对应的精确 101 维特征向量。
type CandidateSample struct {
	Word     string
	Pinyin   string
	Score    float64
	Full     bool
	Aligned  bool
	Features [MLPInputDim]float32
}

// ExtractAlignedSamples 返回给定拼音在基线解码（关闭 MLP 重排）下的对齐全句候选及其精确 101 维特征向量。
func (e *Engine) ExtractAlignedSamples(keys string, maxSamples int) []CandidateSample {
	e.mu.RLock()
	dict := e.dict
	user := e.user
	cfg := e.cfg
	e.mu.RUnlock()

	if maxSamples <= 0 {
		maxSamples = 32
	}
	syls := normalizeKeys(keys)
	if syls == "" {
		return nil
	}
	segmentations := segmentSyllablesForConfig(syls, cfg)
	if len(segmentations) == 0 {
		return nil
	}

	isExactSingleSyl := !strings.ContainsAny(keys, "' \t") && (sylSet[syls] || orthographicUmlautOf(syls) != "")
	// 临时构造一次关闭重排但收集特征的候选提取
	hasSys := dict != nil && dict.hasSys
	var bg *Bigram
	if dict != nil {
		bg = dict.bigram
	}
	minTrans := 0.0
	fallbackCost := DefaultBigramCost
	fallbackTrans := 1.0
	if bg != nil {
		fallbackCost = bg.fallbackCost()
		fallbackTrans = fallbackCost / costScale
		minTrans = bg.minCost / costScale
		if minTrans > fallbackTrans {
			minTrans = fallbackTrans
		}
	} else if dict.hasWords() {
		minTrans = 0.2
	}

	sc := acquireConvertScratch()
	defer releaseConvertScratch(sc)

	merged := sc.merged
	maxL := 0
	if dict != nil && dict.maxSyl > maxL {
		maxL = dict.maxSyl
	}
	if user != nil {
		if uMax := user.MaxSyl(); uMax > maxL {
			maxL = uMax
		}
	}
	hasUserWords := user != nil && user.Len() > 0

	for _, seg := range segmentations {
		toks := seg.Syls
		n := len(toks)
		sc.arena = sc.arena[:0]
		if cap(sc.layers) < n+1 {
			sc.layers = make([][]int32, n+1)
		} else {
			sc.layers = sc.layers[:n+1]
		}
		for i := 0; i <= n; i++ {
			sc.layers[i] = sc.layers[i][:0]
		}
		sc.arena = append(sc.arena, node{backptr: -1, bestCost: 0})
		sc.layers[0] = append(sc.layers[0], 0)

		for i := 0; i < n; i++ {
			leaves := false
			for L := 1; L <= maxL && i+L <= n; L++ {
				span := toks[i : i+L]
				atTail := i+L == n
				partial := seg.Partial && atTail
				fCost := int32(sumU8(seg.Fuzzy, i, i+L))
				lim := maxSpanNodes
				if i == 0 && L == n {
					lim = maxFullNodes
				}
				addEs := func(es []Entry, limit int) {
					if len(es) == 0 {
						return
					}
					leaves = true
					if limit > 0 && len(es) > limit {
						es = es[:limit]
					}
					dst := i + L
					for idx := range es {
						ent := es[idx]
						bid := int32(ent.BigramID)
						if bid == 0 && bg != nil {
							if id, ok := bg.WordID(ent.Word); ok {
								bid = int32(id)
							}
						}
						nodeID := int32(len(sc.arena))
						sc.arena = append(sc.arena, node{
							entry: ent, start: int32(i), end: int32(dst),
							fuzzy: fCost, bigramID: bid, backptr: -1, bestCost: 1e18,
						})
						sc.layers[dst] = append(sc.layers[dst], nodeID)
					}
				}
				if hasUserWords {
					addEs(user.lookupOptsLimit(span, partial, cfg.EnableFuzzy, cfg.EnableTypoCorrection, lim), lim)
				}
				if dict != nil {
					addEs(dict.lookupOptsLimit(span, partial, cfg.EnableFuzzy, cfg.EnableTypoCorrection, lim), lim)
				}
			}
			if !leaves && i+1 <= n {
				syl := toks[i : i+1]
				ent := Entry{Word: syl[0], Syls: syl, Score: 0.05, Src: SourceRaw}
				nodeID := int32(len(sc.arena))
				sc.arena = append(sc.arena, node{
					entry: ent, start: int32(i), end: int32(i + 1),
					fuzzy: int32(sumU8(seg.Fuzzy, i, i+1)), backptr: -1, bestCost: 1e18,
				})
				sc.layers[i+1] = append(sc.layers[i+1], nodeID)
			}
		}
		if len(sc.layers[n]) == 0 {
			continue
		}
		arena := sc.arena
		bosBaseCost := 1.0
		if hasSys {
			bosBaseCost = 0.0
		}
		for end := 1; end <= n; end++ {
			layer := sc.layers[end]
			for _, curIdx := range layer {
				cur := &arena[curIdx]
				prevLayer := sc.layers[cur.start]
				if len(prevLayer) == 0 {
					continue
				}
				nCost := nodeCost(cur.entry, hasSys) + float64(cur.fuzzy)*fuzzyUnitCost
				if cur.start == 0 {
					cur.bestCost = nCost + bosBaseCost
					cur.backptr = 0
					continue
				}
				if bg != nil && cur.bigramID == 0 && len(cur.entry.Word) < 7 {
					p0 := prevLayer[0]
					if arena[p0].bestCost < 1e18 {
						cur.bestCost = arena[p0].bestCost + nCost + fallbackTrans
						cur.backptr = p0
					}
					continue
				}
				best := 1e18
				bestPrev := int32(-1)
				cID := int(cur.bigramID)
				curWord := cur.entry.Word
				for _, prevIdx := range prevLayer {
					prev := &arena[prevIdx]
					pCost := prev.bestCost
					if pCost >= 1e18 || pCost+nCost+minTrans >= best {
						break
					}
					tc := 1.0
					if bg != nil {
						if bi, ok := findBigramWithBackoff(bg, int(prev.bigramID), prev.entry.Word, cID, curWord, fallbackCost); ok {
							tc = bi / costScale
						} else {
							tc = fallbackTrans
						}
					}
					if c := pCost + nCost + tc; c < best {
						best = c
						bestPrev = prevIdx
					}
				}
				cur.bestCost = best
				cur.backptr = bestPrev
			}
			if len(layer) > 1 {
				for a := 1; a < len(layer); a++ {
					key := layer[a]
					kc := arena[key].bestCost
					b := a - 1
					for b >= 0 && arena[layer[b]].bestCost > kc {
						layer[b+1] = layer[b]
						b--
					}
					layer[b+1] = key
				}
			}
			if end < n && len(layer) > beamWidth {
				sc.layers[end] = layer[:beamWidth]
			} else if end == n && len(layer) > 160 {
				sc.layers[end] = layer[:160]
			}
		}

		for _, ndIdx := range sc.layers[n] {
			nd := &arena[ndIdx]
			if nd.bestCost >= 1e18 {
				continue
			}
			path := sc.pathBuf[:0]
			for cur := ndIdx; cur >= 0; {
				cnd := &arena[cur]
				if cnd.start == cnd.end {
					break
				}
				path = append(path, cur)
				cur = cnd.backptr
			}
			sc.pathBuf = path
			if len(path) == 0 {
				continue
			}
			wordBuf := sc.wordBuf[:0]
			sylCnt := 0
			literal := false
			src := SourceSys
			for i := len(path) - 1; i >= 0; i-- {
				ent := &arena[path[i]].entry
				wordBuf = append(wordBuf, ent.Word...)
				sylCnt += len(ent.Syls)
				if ent.Src < 0 {
					literal = true
				} else if ent.Src == SourceUser {
					src = SourceUser
				}
			}
			sc.wordBuf = wordBuf
			if literal || len(wordBuf) == 0 || sylCnt != n || pathExtends(nd, seg) {
				continue
			}
			consumedKeys := sumU8(seg.RawLen, 0, n)
			if consumedKeys == 0 {
				consumedKeys = n * 2
			}
			score := float64(consumedKeys)*charReward - nd.bestCost + 3.0
			if isExactSingleSyl && len(seg.Syls) >= 2 {
				score -= singleSylSplitPenalty
			}
			oldIdx, exists := merged[string(wordBuf)]
			if exists && score <= sc.recs[oldIdx].c.Score {
				continue
			}
			pyBuf := sc.pyBuf[:0]
			first := true
			for i := len(path) - 1; i >= 0; i-- {
				for _, sy := range arena[path[i]].entry.Syls {
					if !first {
						pyBuf = append(pyBuf, ' ')
					}
					first = false
					pyBuf = append(pyBuf, sy...)
				}
			}
			sc.pyBuf = pyBuf
			var rec *candRec
			if exists {
				rec = &sc.recs[oldIdx]
				rec.c.Pinyin = string(pyBuf)
				rec.c.Score = score
				rec.c.Src = src
				rec.feat = featInput{}
			} else {
				w := string(wordBuf)
				idx := int32(len(sc.recs))
				sc.recs = append(sc.recs, candRec{
					c:       Candidate{Word: w, Pinyin: string(pyBuf), Score: score, Src: src, Full: true, Aligned: true},
					full:    true,
					aligned: true,
				})
				merged[w] = idx
				rec = &sc.recs[idx]
			}
			collectFeatInputPath(arena, path, &rec.feat)
		}
	}

	if len(sc.recs) == 0 {
		return nil
	}
	fu := newFeatUser(user)
	exact := sc.exact[:0]
	exactF := sc.exactF[:0]
	for i := range sc.recs {
		rec := &sc.recs[i]
		exact = append(exact, rec.c)
		exactF = append(exactF, rec.feat.featEntry(&rec.c, fu, 0))
	}
	sc.exact, sc.exactF = exact, exactF
	sortCandsWithFeats(exact, exactF)
	if len(exact) > maxSamples {
		exact = exact[:maxSamples]
		exactF = exactF[:maxSamples]
	}

	topScore := exact[0].Score
	out := make([]CandidateSample, len(exact))
	for i := range exact {
		out[i] = CandidateSample{
			Word:    exact[i].Word,
			Pinyin:  exact[i].Pinyin,
			Score:   exact[i].Score,
			Full:    exact[i].Full,
			Aligned: exact[i].Aligned,
		}
		buildNativeFeaturesInto(&exactF[i], exact[i].Score, topScore, i, len(exact), &out[i].Features)
	}
	return out
}

package imecore

// rerank.go — 无全局状态、并发安全的 MLP 层内重排器（复用 Engine.mlp 实例）。
//
//  1. MLP 输出直接写入 Candidate.Score，大分在前。
//  2. 同分时保持原相对顺序。
//  3. 模型为空或候选少于 2 条时原样返回。
//  4. 任一条打分失败时整层恢复原顺序与原分数。
//  5. 若重排后首选词变化，整层回退基线，避免改写已经正确的首选。

import "slices"

type featSrc func(i int) FeatEntry

// rerankCandidates 在同一结构层内执行 MLP 重排；返回是否实际生效。
func rerankCandidates(list []Candidate, src featSrc, m *RerankMLP) bool {
	if m == nil || len(list) < 2 {
		return false
	}

	var origStack [128]Candidate
	var orig []Candidate
	if len(list) <= len(origStack) {
		orig = origStack[:len(list)]
	} else {
		orig = make([]Candidate, len(list))
	}
	copy(orig, list)

	ctx := &featContext{nCand: len(list)}
	rich := m.isRichNative()
	topScore := orig[0].Score
	var fBuf [MLPInputDim]float32
	for i := range list {
		fe := src(i)
		if rich {
			buildNativeFeaturesInto(&fe, orig[i].Score, topScore, i, len(list), &fBuf)
		} else {
			buildFeaturesInto(&fe, ctx, &fBuf)
		}
		list[i].Score = float64(m.scoreArray(&fBuf))
	}

	stableSortByMLPDesc(list)

	// Protect clear Viterbi winners, while allowing MLP to break genuine
	// near-ties (gap <= 0.35) when the promoted candidate agrees with
	// positive corpus frequency or user selection quality.
	if list[0].Word != orig[0].Word {
		allowSwap := false
		newIdx := -1
		for i := range orig {
			if orig[i].Word == list[0].Word {
				newIdx = i
				break
			}
		}
		if newIdx > 0 && orig[0].Aligned && list[0].Aligned && orig[0].Src != SourceUser && orig[0].Score-orig[newIdx].Score <= 0.35 {
			feOld := src(0)
			feNew := src(newIdx)
			// Only break ties among equally clean readings (never overthrow an exact
			// reading with a fuzzy/unaligned alternative such as shenem: 神恶魔 vs 射了吗).
			if feNew.Pinyin == feOld.Pinyin {
				if list[0].Src == SourceUser && feNew.UserCount > feOld.UserCount {
					allowSwap = true
				} else if feNew.RawCost > 0 && feOld.RawCost > 0 && feNew.RawCost <= 1150 && feNew.RawCost <= feOld.RawCost {
					allowSwap = true
				}
			}
		}
		if !allowSwap {
			copy(list, orig)
			return false
		}
	}
	return true
}

func stableSortByMLPDesc(list []Candidate) {
	slices.SortStableFunc(list, func(a, b Candidate) int {
		if a.Score > b.Score {
			return -1
		}
		if a.Score < b.Score {
			return 1
		}
		return 0
	})
}

// rerankLayer 是 Convert 主链路各结构层（exact/cont/prefix）的统一重排入口。
func rerankLayer(list []Candidate, feats []FeatEntry, m *RerankMLP) bool {
	if m == nil || len(list) < 2 || len(feats) != len(list) {
		return false
	}
	return rerankCandidates(list, func(i int) FeatEntry { return feats[i] }, m)
}

package memory

// fusion.go 注入阶段的三路加权融合：事实、情景、原话。
// 按 query 意图调权重：回溯旧事偏原话，问属性偏事实，其余默认均衡。

import "sort"

// injectionFusionWeights 返回三路权重：[事实, 情景, 原话]。
func injectionFusionWeights(query string) [3]float64 {
	switch {
	case containsAny(query, recallCues):
		return [3]float64{0.3, 0.2, 0.5}
	case containsAny(query, attributeWords):
		return [3]float64{0.5, 0.3, 0.2}
	default:
		return [3]float64{0.4, 0.3, 0.3}
	}
}

// fuseInjectionChannels 按加权 RRF 合并三路结果；同一条只保留一次。
func fuseInjectionChannels(facts, episodes, raws []RecallItem, weights [3]float64, k int) []RecallItem {
	if k <= 0 {
		k = 60
	}
	channels := [3][]RecallItem{facts, episodes, raws}
	scores := make(map[[2]int64]float64)
	best := make(map[[2]int64]RecallItem)

	for ch, items := range channels {
		ordered := append([]RecallItem(nil), items...)
		sort.SliceStable(ordered, func(i, j int) bool {
			if ordered[i].Rank != ordered[j].Rank {
				return ordered[i].Rank > ordered[j].Rank
			}
			return ordered[i].EventTS > ordered[j].EventTS
		})
		seen := make(map[[2]int64]bool, len(ordered))
		rank := 0
		for _, item := range ordered {
			key := itemKey(item)
			if seen[key] {
				continue
			}
			seen[key] = true
			scores[key] += weights[ch] * float64(k+1) / float64(k+rank+1)
			if prev, ok := best[key]; !ok || item.Rank > prev.Rank {
				best[key] = item
			}
			rank++
		}
	}

	out := make([]RecallItem, 0, len(scores))
	for key, score := range scores {
		item := best[key]
		item.Rank = float32(score)
		item.Score = float32(score)
		item.MatchedBy = "fusion"
		out = append(out, item)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Rank != out[j].Rank {
			return out[i].Rank > out[j].Rank
		}
		return out[i].EventTS > out[j].EventTS
	})
	return out
}

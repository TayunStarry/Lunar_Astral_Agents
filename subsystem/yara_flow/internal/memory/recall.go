package memory

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"YaraFlow/internal/logger"
)

// Recall 召回记忆条目。
//
// 唯一主路径是语义召回：查询向量 → HNSW → cosine 打分。
// 只有嵌入不可用（未配置 / 调用失败 / 熔断 / 索引尚未回填）时才降级到
// messages_fts；FTS 也没有可用证据时，最后按置信度取最近条目，保证不失忆。
// 不做多路融合，也不对两路结果重新排分。
func (m *Memory) Recall(ctx context.Context, req RecallRequest) ([]RecallItem, error) {
	scopes, err := m.resolveScopes(ctx, req)
	if err != nil {
		return nil, err
	}
	if len(req.Kinds) == 0 {
		req.Kinds = []Kind{KindFact, KindEpisode}
	}
	topK := req.TopK
	if topK <= 0 {
		topK = m.cfg.Recall.TopK
	}
	fromMS, toMS := timeRangeMS(req.From, req.To)
	cand := topK * recallCandidateMultiplier
	if cand < topK {
		cand = topK
	}
	// 原文是独立通道：只读 messages + messages_fts，不参与事实/情景的语义融合。
	if len(req.Kinds) == 1 && req.Kinds[0] == KindRaw {
		return m.recallRaw(ctx, req, scopes, topK, fromMS, toMS)
	}

	var items []RecallItem
	for _, scope := range scopes {
		got, err := m.recallScope(ctx, req, scope.String(), cand, fromMS, toMS)
		if err != nil {
			return nil, err
		}
		items = append(items, got...)
	}

	applyRank(items, time.Now(), float64(m.cfg.Recall.EpisodeDecayDays))
	sortItems(items)
	items = dedupeItems(items)
	items = clipItems(items, topK)
	if req.BudgetChars > 0 {
		items = fitChars(items, req.BudgetChars)
	}
	return items, nil
}

// resolveScopes 归一化请求作用域：AllScopes 时枚举库里所有出现过记忆的 scope。
func (m *Memory) resolveScopes(ctx context.Context, req RecallRequest) ([]Scope, error) {
	if !req.AllScopes {
		if req.Scope.String() == "" {
			return nil, ErrNoScope
		}
		return []Scope{req.Scope}, nil
	}
	rows, err := m.db.QueryContext(ctx, `
		SELECT scope_id FROM mem_facts WHERE valid_to IS NULL
		UNION
		SELECT scope_id FROM mem_episodes`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Scope
	for rows.Next() {
		var scopeID string
		if err := rows.Scan(&scopeID); err != nil {
			return nil, err
		}
		kind, id, ok := strings.Cut(scopeID, ":")
		if !ok || id == "" {
			continue
		}
		out = append(out, Scope{Kind: kind, ID: id})
	}
	return out, rows.Err()
}

// recallScope 在单个作用域内召回。
// 主路径是语义；语义不可用、没有结果或最高分不足时补跑 FTS，
// 两路都有结果时按加权 RRF 融合。
func (m *Memory) recallScope(ctx context.Context, req RecallRequest, scopeID string,
	cand int, fromMS, toMS int64) ([]RecallItem, error) {
	var vectorItems []RecallItem
	if m.emb != nil && m.hasVectors() && strings.TrimSpace(req.Query) != "" {
		vec, err := m.embedQuery(ctx, req.Query)
		if err != nil {
			logger.Sugar.Debugw("[记忆] 查询向量不可用，降级到 FTS", "error", err)
		} else {
			recalled, rerr := m.semanticRecall(ctx, req, scopeID, vec, cand, fromMS, toMS)
			if rerr != nil {
				return nil, rerr
			}
			vectorItems = recalled
			// 语义最高分够高时不再跑稀疏通道，避免关键词噪声稀释语义排序。
			if len(vectorItems) > 0 && maxRawScore(vectorItems) >= m.cfg.Recall.SparseTriggerScore {
				return vectorItems, nil
			}
		}
	}

	keywordItems, err := m.keywordRecall(ctx, req, scopeID, cand, fromMS, toMS)
	if err != nil {
		logger.Sugar.Warnw("[记忆] FTS 召回失败", "error", err)
	}
	switch {
	case len(vectorItems) > 0 && len(keywordItems) > 0:
		return m.fuseRecall(vectorItems, keywordItems), nil
	case len(vectorItems) > 0:
		return vectorItems, nil
	}

	items := keywordItems
	if len(items) == 0 && !req.NoRecentFallback {
		topK := req.TopK
		if topK <= 0 {
			topK = m.cfg.Recall.TopK
		}
		items, err = m.recentRecall(ctx, req, scopeID, topK, fromMS, toMS)
		if err != nil {
			return nil, err
		}
	}
	return items, nil
}

// maxRawScore 返回候选里的最高原始分，用于判断是否触发稀疏通道。
func maxRawScore(items []RecallItem) float32 {
	var max float32
	for _, it := range items {
		if it.Score > max {
			max = it.Score
		}
	}
	return max
}

// fuseRecall 语义 + FTS 两路按加权 RRF 融合。
// 每路按名次给 (k+1)/(k+rank) 分，再乘通道权重求和。
func (m *Memory) fuseRecall(vectorItems, keywordItems []RecallItem) []RecallItem {
	cfg := m.cfg.Recall.Fusion
	k := float64(cfg.RRFK)
	weights := []float64{cfg.VectorWeight, cfg.BM25Weight}
	channels := [][]RecallItem{vectorItems, keywordItems}

	scores := make(map[[2]int64]float64)
	best := make(map[[2]int64]RecallItem)
	for ch, items := range channels {
		ordered := append([]RecallItem(nil), items...)
		sort.SliceStable(ordered, func(i, j int) bool {
			return ordered[i].Score > ordered[j].Score
		})
		seen := make(map[[2]int64]bool, len(ordered))
		rank := 0
		for _, it := range ordered {
			key := itemKey(it)
			if seen[key] {
				continue
			}
			seen[key] = true
			scores[key] += weights[ch] * (k + 1) / (k + float64(rank+1))
			if prev, ok := best[key]; !ok || it.Score > prev.Score {
				best[key] = it
			}
			rank++
		}
	}

	out := make([]RecallItem, 0, len(scores))
	for key, score := range scores {
		it := best[key]
		it.Score = float32(score)
		it.MatchedBy = "fusion"
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].EventTS > out[j].EventTS
	})
	return out
}

// allowRecentFallback 只有 query 明确指向旧事时才用最近条目兜底，
// 避免语义/FTS 没命中时把不相关的最近记忆塞进上下文。
func allowRecentFallback(query string) bool {
	return containsAny(strings.TrimSpace(query), recallCues)
}

// hasVectors 索引里是否有可检索的向量。老库未回填时直接跳过嵌入调用。
func (m *Memory) hasVectors() bool {
	return m.indexFacts.size()+m.indexEpisodes.size() > 0
}

// semanticRecall 向量召回：索引只给候选 id，回读数据库后用 cosine 打分，
// 同时完成 scope / 人 / 时间 / live 状态与来源 scope 的二次校验。
func (m *Memory) semanticRecall(ctx context.Context, req RecallRequest, scopeID string, vec []float32,
	cand int, fromMS, toMS int64) ([]RecallItem, error) {
	minScore := req.MinScore
	if minScore <= 0 {
		minScore = m.cfg.Recall.MinScore
	}

	var out []RecallItem
	for _, kind := range req.Kinds {
		switch kind {
		case KindFact:
			ids := m.indexFacts.search(vec, cand, 0)
			if len(ids) == 0 {
				continue
			}
			rows, err := m.factsByIDs(ctx, scopeID, ids)
			if err != nil {
				return nil, err
			}
			for _, f := range rows {
				if req.PersonID != "" && f.PersonID != req.PersonID {
					continue
				}
				if len(f.Embedding) == 0 {
					continue
				}
				if !m.sourceScopeOK(ctx, scopeID, f.SourceMsgIDs) {
					continue
				}
				score := float32(cosine(vec, f.Embedding))
				if score < minScore {
					continue
				}
				out = append(out, factItem(f, score, "semantic"))
			}
		case KindEpisode:
			ids := m.indexEpisodes.search(vec, cand, 0)
			if len(ids) == 0 {
				continue
			}
			rows, err := m.episodesByIDs(ctx, scopeID, ids)
			if err != nil {
				return nil, err
			}
			for _, e := range rows {
				if req.PersonID != "" && e.OwnerPersonID != "" && e.OwnerPersonID != req.PersonID {
					continue
				}
				if fromMS > 0 && e.EventTS < fromMS || toMS > 0 && e.EventTS > toMS {
					continue
				}
				if len(e.Embedding) == 0 {
					continue
				}
				if !m.sourceScopeOK(ctx, scopeID, e.MsgIDs) {
					continue
				}
				score := float32(cosine(vec, e.Embedding))
				if score < minScore {
					continue
				}
				out = append(out, episodeItem(e, score, "semantic"))
			}
		}
	}
	return out, nil
}

// recentFallbackScore 兜底条目的分数。必须低于正常语义分（默认 MinScore 0.35），
// 否则高置信度的无关事实会把真正相关的结果挤出上下文。
const recentFallbackScore float32 = 0.1

// recentRecall 最后兜底：嵌入与 FTS 都不可用时，按置信度/重要度取最近条目。
func (m *Memory) recentRecall(ctx context.Context, req RecallRequest, scopeID string,
	topK int, fromMS, toMS int64) ([]RecallItem, error) {
	var items []RecallItem
	for _, kind := range req.Kinds {
		switch kind {
		case KindFact:
			rows, err := m.liveFacts(ctx, scopeID, personFilter(req.PersonID), topK)
			if err != nil {
				return nil, err
			}
			for _, f := range rows {
				if !m.sourceScopeOK(ctx, scopeID, f.SourceMsgIDs) {
					continue
				}
				items = append(items, factItem(f, recentFallbackScore, "recent"))
			}
		case KindEpisode:
			rows, err := m.episodes(ctx, scopeID, req.PersonID, fromMS, toMS, topK)
			if err != nil {
				return nil, err
			}
			for _, e := range rows {
				if !m.sourceScopeOK(ctx, scopeID, e.MsgIDs) {
					continue
				}
				items = append(items, episodeItem(e, recentFallbackScore, "recent"))
			}
		}
	}
	return items, nil
}

// cosine 计算两个向量的余弦相似度；维度不一致或零向量返回 0。
func cosine(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		x, y := float64(a[i]), float64(b[i])
		dot += x * y
		na += x * x
		nb += y * y
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / math.Sqrt(na*nb)
}

// factItem 把事实行转成统一召回条目。
func factItem(f factRow, score float32, matchedBy string) RecallItem {
	return RecallItem{
		Kind:       KindFact,
		ID:         f.ID,
		PersonID:   f.PersonID,
		ScopeID:    f.ScopeID,
		Text:       fmt.Sprintf("%s：%s", displayFactKey(f.Key), f.Value),
		Score:      score,
		Confidence: f.Confidence,
		EventTS:    f.ValidFrom,
		MsgIDs:     f.SourceMsgIDs,
		Label:      labelForRole(f.SubjectRole),
		MatchedBy:  matchedBy,
	}
}

// episodeItem 把情景行转成统一召回条目。
func episodeItem(e episodeRow, score float32, matchedBy string) RecallItem {
	return RecallItem{
		Kind:       KindEpisode,
		ID:         e.ID,
		PersonID:   e.OwnerPersonID,
		ScopeID:    e.ScopeID,
		Text:       e.Summary,
		Score:      score,
		Confidence: e.Importance,
		EventTS:    e.EventTS,
		RankTS:     e.LastSeenTS,
		MsgIDs:     e.MsgIDs,
		Label:      labelForRole(e.SubjectRole),
		MatchedBy:  matchedBy,
	}
}

// applyRank 在原始召回分上叠加鲜活度/重要度：
// 经历越久越淡，重要度越高越靠前；事实按置信度微调。
func applyRank(items []RecallItem, now time.Time, halfLifeDays float64) {
	if halfLifeDays <= 0 {
		halfLifeDays = 30
	}
	for i := range items {
		it := &items[i]
		it.Rank = it.Score
		switch it.Kind {
		case KindEpisode:
			ts := it.RankTS
			if ts <= 0 {
				ts = it.EventTS
			}
			freshness := 0.0
			if ts > 0 {
				days := now.Sub(time.UnixMilli(ts)).Hours() / 24
				if days < 0 {
					days = 0
				}
				freshness = math.Exp(-math.Ln2 * days / halfLifeDays)
			}
			importance := it.Confidence
			if importance < 0 {
				importance = 0
			}
			if importance > 1 {
				importance = 1
			}
			it.Rank = float32(float64(it.Score) * (0.7 + 0.2*freshness + 0.1*importance))
		case KindFact:
			it.Rank = float32(float64(it.Score) * (0.9 + 0.1*it.Confidence))
		}
	}
}

// sortItems 按排序分降序，同分按事件时间降序。
func sortItems(items []RecallItem) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i].Rank, items[j].Rank
		if a != b {
			return a > b
		}
		return items[i].EventTS > items[j].EventTS
	})
}

// labelForRole 把 subject_role 映射为注入文本里的人类可读标签。
func labelForRole(role string) string {
	switch role {
	case "bot":
		return "AI人格"
	case "system":
		return "系统"
	default:
		return "真人"
	}
}

// personFilter 单人过滤复用 IN 查询，空串表示不过滤。
func personFilter(personID string) []string {
	if personID == "" {
		return nil
	}
	return []string{personID}
}

func timeRangeMS(from, to time.Time) (int64, int64) {
	var fromMS, toMS int64
	if !from.IsZero() {
		fromMS = from.UnixMilli()
	}
	if !to.IsZero() {
		toMS = to.UnixMilli()
	}
	return fromMS, toMS
}

// itemKey 事实与情景的自增 id 各自独立，去重键必须带 kind。
func itemKey(it RecallItem) [2]int64 {
	return [2]int64{int64(it.Kind), it.ID}
}

// dedupeItems 按 (kind, id) 去重，避免同一事实经多条通道重复进入上下文。
func dedupeItems(items []RecallItem) []RecallItem {
	seen := make(map[[2]int64]bool, len(items))
	out := items[:0]
	for _, it := range items {
		key := itemKey(it)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, it)
	}
	return out
}

// clipItems 截断到 topK；截断发生在排序之后、渲染之前。
func clipItems(items []RecallItem, topK int) []RecallItem {
	if topK > 0 && len(items) > topK {
		return items[:topK]
	}
	return items
}

// fitChars 按总字符预算贪心装入，超预算时整条丢弃，不截断单条导致语义残缺。
func fitChars(items []RecallItem, maxChars int) []RecallItem {
	out := make([]RecallItem, 0, len(items))
	used := 0
	for _, it := range items {
		n := len([]rune(it.Text))
		if used+n > maxChars {
			break
		}
		used += n
		out = append(out, it)
	}
	return out
}

package memory

// raw.go 原文召回：用 messages_fts 找回某 scope 下的原话片段。
// 与事实/情景分开召回，由注入层决定预算；不改写入，也不复制消息。

import (
	"context"
	"sort"
	"strings"
)

// recallRaw 只召回原文片段（KindRaw）。
func (m *Memory) recallRaw(ctx context.Context, req RecallRequest, scopes []Scope, topK int, fromMS, toMS int64) ([]RecallItem, error) {
	var items []RecallItem
	for _, scope := range scopes {
		got, err := m.rawRecall(ctx, req, scope.String(), topK*recallCandidateMultiplier, fromMS, toMS)
		if err != nil {
			return nil, err
		}
		items = append(items, got...)
	}
	applyRank(items, m.now(), float64(m.cfg.Recall.EpisodeDecayDays))
	sortItems(items)
	items = dedupeItems(items)
	items = clipItems(items, topK)
	if req.BudgetChars > 0 {
		items = fitChars(items, req.BudgetChars)
	}
	return items, nil
}

// rawRecall 在单个 scope 内用 FTS 找回原话。
func (m *Memory) rawRecall(ctx context.Context, req RecallRequest, scopeID string, cand int, fromMS, toMS int64) ([]RecallItem, error) {
	if strings.TrimSpace(req.Query) == "" {
		return nil, nil
	}
	hits, available, err := m.ftsMessageIDs(ctx, scopeID, req.Query, fromMS, toMS)
	if err != nil || !available || len(hits) == 0 {
		return nil, err
	}

	ranks := make(map[int64]int, len(hits))
	ordered := make([]int64, 0, len(hits))
	for _, id := range hits {
		if _, ok := ranks[id]; ok {
			continue
		}
		ranks[id] = len(ordered)
		ordered = append(ordered, id)
		if cand > 0 && len(ordered) >= cand {
			break
		}
	}
	if len(ordered) == 0 {
		return nil, nil
	}

	args := make([]any, 0, len(ordered))
	for _, id := range ordered {
		args = append(args, id)
	}
	rows, err := m.db.QueryContext(ctx, `
		SELECT id, COALESCE(sender_id,''), COALESCE(sender_name,''), COALESCE(content,''), COALESCE(timestamp,0)
		FROM messages WHERE id IN (`+placeholders(len(ordered))+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byID := make(map[int64]RecallItem, len(ordered))
	for rows.Next() {
		var (
			id         int64
			ts         int64
			senderID   string
			senderName string
			content    string
		)
		if err := rows.Scan(&id, &senderID, &senderName, &content, &ts); err != nil {
			return nil, err
		}
		text := truncateRunes(strings.TrimSpace(content), 160)
		if text == "" {
			continue
		}
		byID[id] = RecallItem{
			Kind:      KindRaw,
			ID:        id,
			PersonID:  senderID,
			ScopeID:   scopeID,
			Text:      text,
			Score:     float32(rankScore(ranks[id])),
			EventTS:   ts,
			MsgIDs:    []int64{id},
			Label:     labelForRole(m.roleFor(senderID, senderName)),
			MatchedBy: "raw",
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]RecallItem, 0, len(byID))
	for _, id := range ordered {
		if item, ok := byID[id]; ok {
			out = append(out, item)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Score > out[j].Score
	})
	return out, nil
}

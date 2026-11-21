package memory

import (
	"context"
	"strings"
	"unicode"
)

// keyword.go 是嵌入不可用时的降级通道：messages_fts(trigram) 找原文命中，
// 再把命中消息映射回 mem_facts / mem_episodes 的 source_msg_ids / msg_ids。
// 只保留这一条短链路，不与语义结果融合、不参与多路打分。

const (
	// ftsMaxGrams 单次 MATCH 的 trigram 窗口上限，防止长问句拼出超大 OR 表达式。
	ftsMaxGrams = 24
	// ftsScanLimit 兜底通道最多回看多少条原文命中。
	ftsScanLimit = 60
)

// ftsStopGrams 高频虚词片段：命中它们对区分证据没有帮助，只会拉大召回面。
var ftsStopGrams = []string{
	"什么", "怎么", "这个", "那个", "我们", "你们", "他们", "她们", "就是",
	"但是", "因为", "所以", "然后", "还是", "可以", "已经", "现在", "今天",
	"昨天", "一个", "自己", "如果", "不是", "没有", "这样", "那样",
	"干嘛", "为何", "到底", "究竟", "请问", "说的",
}

// keywordRecall 关键词兜底召回。返回空表示没有命中，不代表故障。
func (m *Memory) keywordRecall(ctx context.Context, req RecallRequest, scopeID string,
	cand int, fromMS, toMS int64) ([]RecallItem, error) {
	hits, available, err := m.ftsMessageIDs(ctx, scopeID, req.Query, fromMS, toMS)
	if err != nil {
		return nil, err
	}
	if !available || len(hits) == 0 {
		return nil, nil
	}
	ranks := make(map[int64]int, len(hits))
	for i, id := range hits {
		if _, exists := ranks[id]; !exists {
			ranks[id] = i
		}
	}

	// 兜底通道不做全表扫描：按候选规模给一个上限，FTS 命中集本身已经很小。
	limit := cand * 20
	if limit < 200 {
		limit = 200
	}
	if limit > 2000 {
		limit = 2000
	}

	var out []RecallItem
	for _, kind := range req.Kinds {
		switch kind {
		case KindFact:
			rows, err := m.liveFacts(ctx, scopeID, personFilter(req.PersonID), limit)
			if err != nil {
				return nil, err
			}
			for _, f := range rows {
				rank, ok := bestHitRank(f.SourceMsgIDs, ranks)
				if !ok {
					continue
				}
				if !m.sourceScopeOK(ctx, scopeID, f.SourceMsgIDs) {
					continue
				}
				out = append(out, factItem(f, float32(rankScore(rank)), "keyword"))
			}
		case KindEpisode:
			rows, err := m.episodes(ctx, scopeID, req.PersonID, fromMS, toMS, limit)
			if err != nil {
				return nil, err
			}
			for _, e := range rows {
				rank, ok := bestHitRank(e.MsgIDs, ranks)
				if !ok {
					continue
				}
				if !m.sourceScopeOK(ctx, scopeID, e.MsgIDs) {
					continue
				}
				out = append(out, episodeItem(e, float32(rankScore(rank)), "keyword"))
			}
		}
	}
	return out, nil
}

// ftsMessageIDs 在指定 scope 内用 trigram 窗口检索原文，返回按 bm25 排序的消息 id。
// available=false 表示当前库没有可用的 FTS（不是故障，只是少一条通道）。
func (m *Memory) ftsMessageIDs(ctx context.Context, scopeID, query string,
	fromMS, toMS int64) ([]int64, bool, error) {
	grams := trigramGrams(query)
	cond, args, ok := messageScopeFilter(scopeID)
	if !ok || len(grams) == 0 {
		return nil, true, nil
	}

	parts := make([]string, 0, len(grams))
	for _, g := range grams {
		parts = append(parts, `"`+g+`"`)
	}
	match := "content : (" + strings.Join(parts, " OR ") + ")"

	sqlArgs := make([]any, 0, len(args)+4)
	sqlArgs = append(sqlArgs, match)
	sqlArgs = append(sqlArgs, args...)
	extra := ""
	if fromMS > 0 {
		extra += " AND m.timestamp >= ?"
		sqlArgs = append(sqlArgs, fromMS)
	}
	if toMS > 0 {
		extra += " AND m.timestamp <= ?"
		sqlArgs = append(sqlArgs, toMS)
	}
	sqlArgs = append(sqlArgs, ftsScanLimit)

	q := `SELECT messages_fts.rowid FROM messages_fts
		JOIN messages m ON m.id = messages_fts.rowid
		WHERE messages_fts MATCH ? AND ` + cond + extra + `
		ORDER BY bm25(messages_fts) LIMIT ?`
	rows, err := m.db.QueryContext(ctx, q, sqlArgs...)
	if err != nil {
		if ftsUnavailable(err) {
			return nil, false, nil
		}
		return nil, true, err
	}
	defer rows.Close()

	var hits []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, true, err
		}
		hits = append(hits, id)
	}
	return hits, true, rows.Err()
}

// messageScopeFilter 把 scope_id 落成 messages 表上的过滤条件，与事实/情景的作用域口径一致。
func messageScopeFilter(scopeID string) (string, []any, bool) {
	switch {
	case strings.HasPrefix(scopeID, "group:"):
		gid := strings.TrimPrefix(scopeID, "group:")
		if gid == "" {
			return "", nil, false
		}
		return "m.group_id = ?", []any{gid}, true
	case strings.HasPrefix(scopeID, "private:"):
		peer := strings.TrimPrefix(scopeID, "private:")
		if peer == "" {
			return "", nil, false
		}
		// 私聊有三种落库形态；必须同时绑定 sender_id，否则 peer 隔离不成立。
		return "(m.group_id IS NULL OR m.group_id = '' OR m.group_id = '0' OR m.group_id = ?) AND m.sender_id = ?",
			[]any{"local:" + peer, peer}, true
	}
	return "", nil, false
}

// trigramGrams 把问句切成 3 字滑动窗口（messages_fts 使用 trigram 分词器）。
// 空白/标点把问句切段，片段不跨段拼接，避免拼出原文里不存在的串。
func trigramGrams(q string) []string {
	var out []string
	seen := map[string]bool{}
	flush := func(run []rune) {
		for i := 0; i+3 <= len(run); i++ {
			g := string(run[i : i+3])
			if seen[g] || len(out) >= ftsMaxGrams {
				continue
			}
			skip := false
			for _, s := range ftsStopGrams {
				if strings.Contains(g, s) {
					skip = true
					break
				}
			}
			if skip {
				continue
			}
			seen[g] = true
			out = append(out, g)
		}
	}
	var run []rune
	for _, r := range q {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			flush(run)
			run = run[:0]
			continue
		}
		run = append(run, r)
	}
	flush(run)
	return out
}

// ftsUnavailable 判断错误是不是「这个库没有可用的 FTS 索引」。
func ftsUnavailable(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table: messages_fts") ||
		strings.Contains(msg, "no such module: fts5") ||
		strings.Contains(msg, "no such tokenizer") ||
		strings.Contains(msg, "unknown tokenizer")
}

// bestHitRank 返回证据行关联消息在 FTS 命中列表里的最好名次。
func bestHitRank(ids []int64, ranks map[int64]int) (int, bool) {
	best := -1
	for _, id := range ids {
		if r, ok := ranks[id]; ok && (best < 0 || r < best) {
			best = r
		}
	}
	return best, best >= 0
}

// rankScore 单通道名次分：FTS 名次越靠前分越高，够排序即可。
func rankScore(rank int) float64 {
	return 1 / float64(rank+1)
}

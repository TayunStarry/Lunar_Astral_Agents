package memory

// consolidate.go 情景整理：定期把同 scope 的高相似经历合并成一条。
// 只隐藏旧记录（strength=0），不物理删除；合并失败保留原记录。

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"YaraFlow/internal/logger"
)

const (
	// episodeConsolidateInterval 后台整理间隔：慢跑即可，不和对话抢模型。
	episodeConsolidateInterval = 30 * time.Minute
	// episodeConsolidateThreshold 同组余弦阈值；低于该值不合并。
	episodeConsolidateThreshold float32 = 0.95
	// episodeConsolidateMaxGroup 单组最多合并几条。
	episodeConsolidateMaxGroup = 8
	// episodeConsolidateMaxGroupsPerRun 单次每 scope 最多合并几组，控制模型开销。
	episodeConsolidateMaxGroupsPerRun = 4
	// episodeConsolidateSummaryRunes 合并后的正文上限。
	episodeConsolidateSummaryRunes = 200
)

func (m *Memory) consolidateLoop() {
	defer m.consolidateWG.Done()
	ticker := time.NewTicker(episodeConsolidateInterval)
	defer ticker.Stop()
	for {
		select {
		case <-m.consolidateStop:
			return
		case <-ticker.C:
			if m.chatModel() == nil {
				continue
			}
			m.consolidateOnce(context.Background())
		}
	}
}

func (m *Memory) consolidateOnce(ctx context.Context) {
	scopes, err := m.dirtyEpisodeScopes(ctx)
	if err != nil {
		logWarnw("[记忆] 情景整理扫描失败", "error", err)
		return
	}
	budget := episodeConsolidateMaxGroupsPerRun
	for _, scopeID := range scopes {
		if budget <= 0 {
			break
		}
		merged, err := m.consolidateEpisodes(ctx, scopeID, budget)
		if err != nil {
			logWarnw("[记忆] 情景整理失败", "scope", scopeID, "error", err)
			continue
		}
		if merged > 0 {
			logger.Sugar.Infow("[记忆] 情景整理完成", "scope", scopeID, "groups", merged)
			budget -= merged
		}
	}
	m.markEpisodeConsolidated(ctx)
}

// dirtyEpisodeScopes 只返回上次整理之后有新情景的群，避免每次扫全库。
func (m *Memory) dirtyEpisodeScopes(ctx context.Context) ([]string, error) {
	since := m.lastEpisodeConsolidatedAt(ctx)
	rows, err := m.db.QueryContext(ctx, `
		SELECT scope_id FROM mem_episodes
		WHERE strength > 0 AND embedding IS NOT NULL AND last_seen_ts > ?
		GROUP BY scope_id HAVING COUNT(*) >= 2`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var scopes []string
	for rows.Next() {
		var scopeID string
		if err := rows.Scan(&scopeID); err != nil {
			return nil, err
		}
		scopes = append(scopes, scopeID)
	}
	return scopes, rows.Err()
}

func (m *Memory) lastEpisodeConsolidatedAt(ctx context.Context) int64 {
	var raw string
	if err := m.db.QueryRowContext(ctx,
		`SELECT value FROM mem_state WHERE key='episode_consolidated_at'`).Scan(&raw); err != nil {
		// 第一次跑只回看最近一天，既不清空历史，也不做全量扫描。
		return m.now().Add(-24 * time.Hour).UnixMilli()
	}
	ms, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || ms <= 0 {
		return m.now().Add(-24 * time.Hour).UnixMilli()
	}
	return ms
}

func (m *Memory) markEpisodeConsolidated(ctx context.Context) {
	now := m.now().UnixMilli()
	_, err := m.db.ExecContext(ctx, `INSERT INTO mem_state(key, value, updated_at)
		VALUES('episode_consolidated_at', ?, ?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
		strconv.FormatInt(now, 10), now)
	if err != nil {
		logWarnw("[记忆] 记录情景整理时间失败", "error", err)
	}
}

// ConsolidateEpisodes 合并一个 scope 内的高相似情景，返回合并组数。
func (m *Memory) ConsolidateEpisodes(ctx context.Context, scopeID string) (int, error) {
	return m.consolidateEpisodes(ctx, scopeID, episodeConsolidateMaxGroupsPerRun)
}

func (m *Memory) consolidateEpisodes(ctx context.Context, scopeID string, maxGroups int) (int, error) {
	if maxGroups <= 0 {
		return 0, nil
	}
	if strings.TrimSpace(scopeID) == "" {
		return 0, ErrNoScope
	}
	if m.chatModel() == nil {
		return 0, nil
	}
	rows, err := m.db.QueryContext(ctx, `
		SELECT id, scope_id, topic, summary, subject_role, owner_person_id,
		       importance, event_ts, last_seen_ts, msg_ids, embedding
		FROM mem_episodes
		WHERE scope_id=? AND strength>0 AND embedding IS NOT NULL
		  AND COALESCE(title_src,'') NOT LIKE 'merge:%'
		ORDER BY event_ts, id`, scopeID)
	if err != nil {
		return 0, err
	}
	var items []episodeRow
	for rows.Next() {
		var (
			item   episodeRow
			idsRaw string
			vecRaw []byte
		)
		if err := rows.Scan(&item.ID, &item.ScopeID, &item.Topic, &item.Summary,
			&item.SubjectRole, &item.OwnerPersonID, &item.Importance, &item.EventTS,
			&item.LastSeenTS, &idsRaw, &vecRaw); err != nil {
			rows.Close()
			return 0, err
		}
		_ = json.Unmarshal([]byte(idsRaw), &item.MsgIDs)
		item.Embedding = decodeVector(vecRaw, m.cfg.Embedding.Dim)
		if len(item.Embedding) == 0 {
			continue
		}
		items = append(items, item)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	groups := groupSimilarEpisodes(items, episodeConsolidateThreshold, episodeConsolidateMaxGroup)
	merged := 0
	for _, group := range groups {
		if merged >= maxGroups {
			break
		}
		if err := m.mergeEpisodeGroup(ctx, group); err != nil {
			logWarnw("[记忆] 情景合并失败，保留原记录", "scope", scopeID, "error", err)
			continue
		}
		merged++
	}
	return merged, nil
}

// groupSimilarEpisodes 按组内首条做贪心聚类，只返回至少两条的组。
func groupSimilarEpisodes(items []episodeRow, threshold float32, maxGroup int) [][]episodeRow {
	groups := make([][]episodeRow, 0)
	for _, item := range items {
		joined := false
		for i := range groups {
			if len(groups[i]) >= maxGroup {
				continue
			}
			if cosine(groups[i][0].Embedding, item.Embedding) >= float64(threshold) {
				groups[i] = append(groups[i], item)
				joined = true
				break
			}
		}
		if !joined {
			groups = append(groups, []episodeRow{item})
		}
	}
	out := make([][]episodeRow, 0, len(groups))
	for _, group := range groups {
		if len(group) >= 2 {
			out = append(out, group)
		}
	}
	return out
}

func (m *Memory) mergeEpisodeGroup(ctx context.Context, group []episodeRow) error {
	if len(group) < 2 {
		return nil
	}
	summaries := make([]string, 0, len(group))
	for _, item := range group {
		if text := strings.TrimSpace(item.Summary); text != "" {
			summaries = append(summaries, text)
		}
	}
	if len(summaries) < 2 {
		return nil
	}

	merged, err := m.mergeEpisodeSummaries(ctx, summaries)
	if err != nil {
		return err
	}
	merged = truncateRunes(strings.TrimSpace(merged), episodeConsolidateSummaryRunes)
	if merged == "" {
		return fmt.Errorf("合并结果为空")
	}

	ids := uniqueEpisodeMsgIDs(group)
	importance := 0.0
	lastSeen := int64(0)
	for _, item := range group {
		if item.Importance > importance {
			importance = item.Importance
		}
		if item.LastSeenTS > lastSeen {
			lastSeen = item.LastSeenTS
		}
	}
	if importance <= 0 {
		importance = 0.5
	}
	if lastSeen <= 0 {
		lastSeen = m.now().UnixMilli()
	}

	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	firstID := group[0].ID
	if _, err := tx.Exec(`
		UPDATE mem_episodes
		SET summary=?, msg_ids=?, importance=?, last_seen_ts=?,
		    msg_count=?, char_len=?, title_src=?, embedding=NULL
		WHERE id=?`,
		merged, marshalIDs(ids), importance, lastSeen,
		len(ids), utf8.RuneCountInString(merged), fmt.Sprintf("merge:%d", firstID), firstID); err != nil {
		return err
	}

	others := make([]any, 0, len(group)-1)
	for _, item := range group[1:] {
		others = append(others, item.ID)
	}
	if len(others) > 0 {
		if _, err := tx.Exec(`
			UPDATE mem_episodes SET strength=0
			WHERE id IN (`+placeholders(len(others))+`)`, others...); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	// 合并后的正文重新算向量；失败只影响语义召回，原文和事实仍在。
	m.indexAsync(KindEpisode, firstID, merged)
	return nil
}

const episodeMergeSystemPrompt = `你是记忆整理器。把下面几条经历合并成一条：
去掉重复表述，保留人物、时间、地点、数字、偏好、结论和情绪转折；
不要添加原文没有的信息。只输出合并后的这一条经历正文，
不要条号、列表、标题、解释或 Markdown，最多 200 字。`

func (m *Memory) mergeEpisodeSummaries(ctx context.Context, summaries []string) (string, error) {
	merged, err := m.callExtractModel(ctx, episodeMergeSystemPrompt, strings.Join(summaries, "\n"))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(strings.Trim(merged, "`\"")), nil
}

func uniqueEpisodeMsgIDs(group []episodeRow) []int64 {
	seen := make(map[int64]bool)
	ids := make([]int64, 0, len(group))
	for _, item := range group {
		for _, id := range item.MsgIDs {
			if id <= 0 || seen[id] {
				continue
			}
			seen[id] = true
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

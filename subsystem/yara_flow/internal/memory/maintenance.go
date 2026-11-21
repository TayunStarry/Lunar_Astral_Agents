package memory

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"
)

// AuditReport 记忆库当前质量快照。
type AuditReport struct {
	FactsLive                int `json:"facts_live"`
	FactsClosed              int `json:"facts_closed"`
	Episodes                 int `json:"episodes"`
	Profiles                 int `json:"profiles"`
	Pending                  int `json:"pending"`
	FactsMissingEmbedding    int `json:"facts_missing_embedding"`
	EpisodesMissingEmbedding int `json:"episodes_missing_embedding"`
	BotFacts                 int `json:"bot_facts"`
	BotEpisodes              int `json:"bot_episodes"`
	LongFacts                int `json:"long_facts"`
	LongEpisodes             int `json:"long_episodes"`
}

// Audit 只读统计，供清理前确认。
func (m *Memory) Audit(ctx context.Context) (AuditReport, error) {
	var r AuditReport
	botID := m.botIdentity()
	queries := []struct {
		dst *int
		sql string
		arg any
	}{
		{&r.FactsLive, `SELECT COUNT(*) FROM mem_facts WHERE valid_to IS NULL`, nil},
		{&r.FactsClosed, `SELECT COUNT(*) FROM mem_facts WHERE valid_to IS NOT NULL`, nil},
		{&r.Episodes, `SELECT COUNT(*) FROM mem_episodes`, nil},
		{&r.Profiles, `SELECT COUNT(*) FROM mem_profiles`, nil},
		{&r.Pending, `SELECT COUNT(*) FROM mem_ingest_pending WHERE abandoned_at IS NULL`, nil},
		{&r.FactsMissingEmbedding, `SELECT COUNT(*) FROM mem_facts WHERE valid_to IS NULL AND embedding IS NULL`, nil},
		{&r.EpisodesMissingEmbedding, `SELECT COUNT(*) FROM mem_episodes WHERE embedding IS NULL`, nil},
		{&r.BotFacts, `SELECT COUNT(*) FROM mem_facts WHERE valid_to IS NULL AND (subject_role='bot' OR person_id=?)`, botID},
		{&r.BotEpisodes, `SELECT COUNT(*) FROM mem_episodes WHERE subject_role='bot' OR owner_person_id=?`, botID},
		{&r.LongFacts, `SELECT COUNT(*) FROM mem_facts WHERE valid_to IS NULL AND LENGTH(value_text) > 60`, nil},
		{&r.LongEpisodes, `SELECT COUNT(*) FROM mem_episodes WHERE LENGTH(summary) > 200`, nil},
	}
	for _, q := range queries {
		if err := m.db.QueryRowContext(ctx, q.sql, q.arg).Scan(q.dst); err != nil {
			return r, fmt.Errorf("审计失败: %w", err)
		}
	}
	return r, nil
}

// CleanupOptions 存量清理参数。
type CleanupOptions struct {
	DryRun          bool
	MaxLivePerKey   int
	MaxFactRunes    int
	MaxEpisodeRunes int
	HideBotEpisodes bool
}

func (o CleanupOptions) withDefaults() CleanupOptions {
	if o.MaxLivePerKey <= 0 {
		o.MaxLivePerKey = 8
	}
	if o.MaxFactRunes <= 0 {
		o.MaxFactRunes = 60
	}
	if o.MaxEpisodeRunes <= 0 {
		o.MaxEpisodeRunes = 200
	}
	return o
}

// CleanupReport 清理结果。
type CleanupReport struct {
	Canonicalized     int `json:"canonicalized"`
	DuplicatesClosed  int `json:"duplicates_closed"`
	FactsTruncated    int `json:"facts_truncated"`
	EpisodesTruncated int `json:"episodes_truncated"`
	BotEpisodesHidden int `json:"bot_episodes_hidden"`
}

type cleanupFactRow struct {
	id         int64
	personID   string
	scopeID    string
	key        string
	value      string
	confidence float64
	validFrom  int64
}

// CleanupLegacy 规范键、关闭重复、截断过长内容；DryRun 时只统计不落库。
func (m *Memory) CleanupLegacy(ctx context.Context, opts CleanupOptions) (CleanupReport, error) {
	opts = opts.withDefaults()
	var report CleanupReport

	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	now := m.now().UnixMilli()

	rows, err := tx.Query(`SELECT id, person_id, scope_id, fact_key, value_text, confidence, valid_from
		FROM mem_facts WHERE valid_to IS NULL
		ORDER BY confidence DESC, valid_from DESC, id DESC`)
	if err != nil {
		return report, err
	}
	groups := map[string][]cleanupFactRow{}
	for rows.Next() {
		var r cleanupFactRow
		if err := rows.Scan(&r.id, &r.personID, &r.scopeID, &r.key, &r.value, &r.confidence, &r.validFrom); err != nil {
			rows.Close()
			return report, err
		}
		canon, ok := canonicalFactKey(r.key)
		if !ok {
			canon = displayFactKey(r.key)
		}
		groupKey := r.personID + "\x00" + r.scopeID + "\x00" + canon
		groups[groupKey] = append(groups[groupKey], r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return report, err
	}

	for _, list := range groups {
		limit := opts.MaxLivePerKey
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].confidence != list[j].confidence {
				return list[i].confidence > list[j].confidence
			}
			if list[i].validFrom != list[j].validFrom {
				return list[i].validFrom > list[j].validFrom
			}
			return list[i].id > list[j].id
		})

		kept := make([]cleanupFactRow, 0, limit)
		for _, r := range list {
			if len(kept) >= limit {
				closeFactTx(tx, r.id, now, "cleanup_duplicate")
				report.DuplicatesClosed++
				continue
			}
			dup := false
			for _, k := range kept {
				if summarySimilarity(r.value, k.value) >= 0.9 {
					dup = true
					break
				}
			}
			if dup {
				closeFactTx(tx, r.id, now, "cleanup_near_duplicate")
				report.DuplicatesClosed++
				continue
			}
			kept = append(kept, r)
		}

		for _, r := range kept {
			value := truncateRunes(r.value, opts.MaxFactRunes)
			if value != r.value {
				report.FactsTruncated++
			}
			canon, _ := canonicalFactKey(r.key)
			if canon == "" {
				canon = displayFactKey(r.key)
			}
			if canon == r.key && value == r.value {
				continue
			}
			if _, err := tx.Exec(`UPDATE mem_facts SET fact_key=?, value_text=? WHERE id=?`, canon, value, r.id); err != nil {
				closeFactTx(tx, r.id, now, "cleanup_conflict")
				report.DuplicatesClosed++
				continue
			}
			report.Canonicalized++
		}
	}

	epRows, err := tx.Query(`SELECT id, summary FROM mem_episodes WHERE LENGTH(summary) > ?`, opts.MaxEpisodeRunes)
	if err != nil {
		return report, err
	}
	var episodeUpdates [][2]any
	for epRows.Next() {
		var id int64
		var summary string
		if err := epRows.Scan(&id, &summary); err != nil {
			epRows.Close()
			return report, err
		}
		episodeUpdates = append(episodeUpdates, [2]any{id, truncateRunes(summary, opts.MaxEpisodeRunes)})
	}
	epRows.Close()
	if err := epRows.Err(); err != nil {
		return report, err
	}
	for _, up := range episodeUpdates {
		if _, err := tx.Exec(`UPDATE mem_episodes SET summary=? WHERE id=?`, up[1], up[0]); err != nil {
			return report, err
		}
		report.EpisodesTruncated++
	}

	if opts.HideBotEpisodes {
		if botID := m.botIdentity(); botID != "" {
			res, err := tx.Exec(`UPDATE mem_episodes SET strength=0
				WHERE strength > 0 AND (subject_role='bot' OR owner_person_id=?)`, botID)
			if err != nil {
				return report, err
			}
			n, _ := res.RowsAffected()
			report.BotEpisodesHidden = int(n)
		}
	}

	if opts.DryRun {
		return report, nil
	}
	if err := tx.Commit(); err != nil {
		return report, err
	}
	return report, nil
}

func closeFactTx(tx *sql.Tx, id, now int64, reason string) {
	_, _ = tx.Exec(`UPDATE mem_facts SET valid_to=?, invalidated_at=?, close_reason=?
		WHERE id=? AND valid_to IS NULL`, now, now, reason, id)
}

func (m *Memory) botIdentity() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.botID
}

// ReplayOptions 重跑记忆参数。
type ReplayOptions struct {
	Clear bool
	Since time.Time
	Limit int
}

// ReplayReport 重跑结果。
type ReplayReport struct {
	Enqueued  int `json:"enqueued"`
	Rounds    int `json:"rounds"`
	Remaining int `json:"remaining"`
}

// ReplayAll 清空记忆表后，把历史消息重新交给抽取流水线。
// 调用方需先 SetChatModel；Clear=false 时只补跑未入队的消息。
func (m *Memory) ReplayAll(ctx context.Context, opts ReplayOptions) (ReplayReport, error) {
	var report ReplayReport
	if m.chatModel() == nil {
		return report, fmt.Errorf("memory: 未配置抽取模型")
	}

	if opts.Clear {
		resetMemoryLog()
		for _, q := range []string{
			`DELETE FROM mem_facts`,
			`DELETE FROM mem_episodes`,
			`DELETE FROM mem_profiles`,
			`DELETE FROM mem_ingest_pending`,
		} {
			if _, err := m.db.ExecContext(ctx, q); err != nil {
				if strings.Contains(err.Error(), "no such table") {
					continue
				}
				return report, fmt.Errorf("清空记忆失败: %w", err)
			}
		}
	}

	q := `INSERT OR IGNORE INTO mem_ingest_pending(msg_id, created_at, reason)
		SELECT id, ?, 'replay' FROM messages WHERE id > 0`
	args := []any{m.now().UnixMilli()}
	// Clear=true 全量重跑；指定 Since 时按起点补跑（不删旧记忆）。
	// 两者都不给时只消费队列里剩下的积压，一条都不重新入队。
	enqueue := opts.Clear || !opts.Since.IsZero()
	if !opts.Since.IsZero() {
		q += ` AND timestamp >= ?`
		args = append(args, opts.Since.UnixMilli())
	}
	q += ` ORDER BY id`
	if opts.Limit > 0 {
		q += ` LIMIT ?`
		args = append(args, opts.Limit)
	}
	if enqueue {
		res, err := m.db.ExecContext(ctx, q, args...)
		if err != nil {
			return report, fmt.Errorf("消息入队失败: %w", err)
		}
		n, _ := res.RowsAffected()
		report.Enqueued = int(n)
	}

	for i := 0; i < 100000; i++ {
		before := m.pendingActive(ctx)
		if before == 0 {
			break
		}
		m.processPending(ctx)
		after := m.pendingActive(ctx)
		report.Rounds++
		if after >= before {
			report.Remaining = after
			break
		}
	}
	if report.Remaining == 0 {
		report.Remaining = m.pendingActive(ctx)
	}
	return report, nil
}

func (m *Memory) pendingActive(ctx context.Context) int {
	var n int
	_ = m.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM mem_ingest_pending WHERE abandoned_at IS NULL`).Scan(&n)
	return n
}

package memory

import (
	"context"
	"fmt"
	"strings"

	"YaraFlow/internal/logger"
)

// EmbedBackfillResult 向量回填结果。
type EmbedBackfillResult struct {
	Facts    int
	Episodes int
}

// BackfillEmbeddings 给存量 live 事实与情景补向量。
// 只处理 embedding IS NULL 的行：已写入的向量不重复计算，命令可反复执行。
func (m *Memory) BackfillEmbeddings(ctx context.Context, batch int) (EmbedBackfillResult, error) {
	var res EmbedBackfillResult
	if m.emb == nil {
		return res, errNoEmbedder
	}
	if batch <= 0 || batch > maxEmbedBatch {
		batch = maxEmbedBatch
	}

	facts, err := m.backfillFacts(ctx, batch)
	if err != nil {
		return res, err
	}
	res.Facts = facts

	episodes, err := m.backfillEpisodes(ctx, batch)
	if err != nil {
		return res, err
	}
	res.Episodes = episodes

	if logger.Sugar != nil {
		logger.Sugar.Infow("[记忆] 向量回填完成", "facts", res.Facts, "episodes", res.Episodes)
	}
	return res, nil
}

func (m *Memory) backfillFacts(ctx context.Context, batch int) (int, error) {
	rows, err := m.db.QueryContext(ctx, `
		SELECT id, fact_key, value_text FROM mem_facts
		WHERE valid_to IS NULL AND embedding IS NULL
		ORDER BY id`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	type row struct {
		id   int64
		text string
	}
	var (
		pending []row
		done    int
	)
	drain := func() error {
		if len(pending) == 0 {
			return nil
		}
		texts := make([]string, len(pending))
		for i, r := range pending {
			texts[i] = r.text
		}
		vecs, err := m.emb.EmbedBatch(texts)
		if err != nil {
			return err
		}
		for i, r := range pending {
			if i >= len(vecs) || len(vecs[i]) == 0 {
				continue
			}
			if err := m.storeVector(KindFact, r.id, vecs[i]); err != nil {
				return err
			}
			done++
		}
		pending = pending[:0]
		return nil
	}

	for rows.Next() {
		var (
			id    int64
			key   string
			value string
		)
		if err := rows.Scan(&id, &key, &value); err != nil {
			return done, err
		}
		pending = append(pending, row{id: id, text: factText(key, value)})
		if len(pending) >= batch {
			if err := drain(); err != nil {
				return done, err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return done, err
	}
	if err := drain(); err != nil {
		return done, err
	}
	return done, nil
}

func (m *Memory) backfillEpisodes(ctx context.Context, batch int) (int, error) {
	rows, err := m.db.QueryContext(ctx, `
		SELECT id, summary FROM mem_episodes
		WHERE embedding IS NULL
		ORDER BY id`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	type row struct {
		id   int64
		text string
	}
	var (
		pending []row
		done    int
	)
	drain := func() error {
		if len(pending) == 0 {
			return nil
		}
		texts := make([]string, len(pending))
		for i, r := range pending {
			texts[i] = r.text
		}
		vecs, err := m.emb.EmbedBatch(texts)
		if err != nil {
			return err
		}
		for i, r := range pending {
			if i >= len(vecs) || len(vecs[i]) == 0 {
				continue
			}
			if err := m.storeVector(KindEpisode, r.id, vecs[i]); err != nil {
				return err
			}
			done++
		}
		pending = pending[:0]
		return nil
	}

	for rows.Next() {
		var (
			id      int64
			summary string
		)
		if err := rows.Scan(&id, &summary); err != nil {
			return done, err
		}
		if strings.TrimSpace(summary) == "" {
			continue
		}
		pending = append(pending, row{id: id, text: summary})
		if len(pending) >= batch {
			if err := drain(); err != nil {
				return done, err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return done, err
	}
	if err := drain(); err != nil {
		return done, err
	}
	return done, nil
}

// Stats 返回回填前的存量缺口，便于命令行打印。
func (m *Memory) Stats(ctx context.Context) (factsMissing, episodesMissing int, err error) {
	if err := m.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM mem_facts WHERE valid_to IS NULL AND embedding IS NULL`).Scan(&factsMissing); err != nil {
		return 0, 0, fmt.Errorf("统计缺失向量的事实失败: %w", err)
	}
	if err := m.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM mem_episodes WHERE embedding IS NULL`).Scan(&episodesMissing); err != nil {
		return 0, 0, fmt.Errorf("统计缺失向量的情景失败: %w", err)
	}
	return factsMissing, episodesMissing, nil
}

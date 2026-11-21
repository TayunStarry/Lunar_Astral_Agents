package memory

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestGroupSimilarEpisodes(t *testing.T) {
	items := []episodeRow{
		{ID: 1, Embedding: []float32{1, 0}},
		{ID: 2, Embedding: []float32{0.99, 0.1}},
		{ID: 3, Embedding: []float32{0, 1}},
		{ID: 4, Embedding: []float32{0.1, 0.99}},
	}
	groups := groupSimilarEpisodes(items, 0.9, 8)
	if len(groups) != 2 {
		t.Fatalf("应聚成 2 组，实际 %d: %+v", len(groups), groups)
	}
	for i, group := range groups {
		if len(group) != 2 {
			t.Fatalf("第 %d 组应 2 条，实际 %d", i, len(group))
		}
	}
}

func TestConsolidateEpisodesMergesSimilar(t *testing.T) {
	m := openTestMemoryWith(t, func(c *Config) { c.Embedding.Dim = 2 }, nil)
	now := time.Now().UnixMilli()
	v1 := encodeVector([]float32{1, 0})
	v2 := encodeVector([]float32{0.99, 0.1})
	mustExec(t, m, `INSERT INTO mem_episodes(
		id, scope_id, topic, summary, msg_ids, event_ts, last_seen_ts, importance, strength, embedding, created_at)
		VALUES
		(1,'group:100','火锅','周末去吃火锅','[1]',?,?,0.5,1,?,?),
		(2,'group:100','火锅','周末又去吃了火锅','[2]',?,?,0.8,1,?,?)`,
		now, now, v1, now, now, now, v2, now)
	m.SetChatModel(&fakeChat{reply: "周末一起去吃了火锅"})

	n, err := m.ConsolidateEpisodes(context.Background(), "group:100")
	if err != nil {
		t.Fatalf("情景合并失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("应合并 1 组，实际 %d", n)
	}

	var live, hidden int
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM mem_episodes WHERE strength > 0`).Scan(&live); err != nil {
		t.Fatalf("统计 live 失败: %v", err)
	}
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM mem_episodes WHERE strength = 0`).Scan(&hidden); err != nil {
		t.Fatalf("统计 hidden 失败: %v", err)
	}
	if live != 1 || hidden != 1 {
		t.Fatalf("应保留 1 条 live、隐藏 1 条，实际 live=%d hidden=%d", live, hidden)
	}

	var summary, ids string
	var importance float64
	if err := m.db.QueryRow(`SELECT summary, msg_ids, importance FROM mem_episodes WHERE strength > 0`).
		Scan(&summary, &ids, &importance); err != nil {
		t.Fatalf("读取合并结果失败: %v", err)
	}
	if summary != "周末一起去吃了火锅" {
		t.Fatalf("合并正文不符: %q", summary)
	}
	if !strings.Contains(ids, "1") || !strings.Contains(ids, "2") {
		t.Fatalf("msg_ids 应保留两边来源，实际 %s", ids)
	}
	if importance != 0.8 {
		t.Fatalf("importance 应取最大值 0.8，实际 %v", importance)
	}

	// 合并过的条目不再重复合并，避免连续重写造成记忆漂移。
	if again, err := m.ConsolidateEpisodes(context.Background(), "group:100"); err != nil || again != 0 {
		t.Fatalf("已合并条目不应再次合并: n=%d err=%v", again, err)
	}
}

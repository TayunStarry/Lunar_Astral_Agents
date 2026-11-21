package memory

import (
	"context"
	"strings"
	"testing"
	"time"
)

// 原文通道：只读 messages + messages_fts，不依赖事实/情景。
func TestRecallRawMessages(t *testing.T) {
	m := openTestMemoryWith(t, func(c *Config) { c.Embedding.Dim = 4 }, nil)
	if _, err := m.db.Exec(`CREATE VIRTUAL TABLE messages_fts USING fts5(content, group_id UNINDEXED, tokenize='trigram')`); err != nil {
		t.Skipf("当前构建不支持 FTS5 trigram: %v", err)
	}
	now := time.Now().UnixMilli()
	mustExec(t, m, `INSERT INTO messages(id, group_id, sender_id, sender_name, content, timestamp)
		VALUES (1,'100','p1','阿红','周末一起去吃火锅',?)`, now)
	mustExec(t, m, `INSERT INTO messages_fts(rowid, content, group_id) VALUES (1,'周末一起去吃火锅','100')`)

	items, err := m.Recall(context.Background(), RecallRequest{
		Query: "吃火锅",
		Scope: ScopeFor("100", "p1"),
		Kinds: []Kind{KindRaw},
		TopK:  5,
	})
	if err != nil {
		t.Fatalf("原文召回失败: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("应召回 1 条原话，实际 %d: %+v", len(items), items)
	}
	if items[0].Kind != KindRaw || items[0].MatchedBy != "raw" {
		t.Fatalf("原文条目类型不符: %+v", items[0])
	}
	if !strings.Contains(items[0].Text, "火锅") {
		t.Fatalf("原文内容不符: %q", items[0].Text)
	}
}

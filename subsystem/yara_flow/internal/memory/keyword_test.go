package memory

import (
	"context"
	"testing"
	"time"
)

// 嵌入不可用且库里有 FTS 时，召回走 FTS 降级通道（不融合、不重新打分）。
// 没有 sqlite_fts5 tag 的环境直接跳过；带 tag 时必须真实命中。
func TestRecallFTSFallbackWhenEmbeddingUnavailable(t *testing.T) {
	m := openTestMemoryWith(t, func(c *Config) { c.Embedding.Dim = 4 }, nil)
	if _, err := m.db.Exec(`CREATE VIRTUAL TABLE messages_fts USING fts5(content, group_id UNINDEXED, tokenize='trigram')`); err != nil {
		t.Skipf("当前构建不支持 FTS5 trigram: %v", err)
	}

	mustExec(t, m, `INSERT INTO messages(id, group_id, sender_id, content) VALUES (1,'100','p1','周末一起去吃火锅')`)
	mustExec(t, m, `INSERT INTO messages_fts(rowid, content, group_id) VALUES (1, '周末一起去吃火锅', '100')`)
	now := time.Now().UnixMilli()
	mustExec(t, m, `INSERT INTO mem_facts(person_id,scope_id,fact_key,value_text,source_msg_ids,confidence,valid_from)
		VALUES ('p1','group:100','喜欢_食物','火锅','[1]',0.9,?)`, now)

	items, err := m.Recall(context.Background(), RecallRequest{
		Query: "周末吃火锅", Scope: ScopeFor("100", "p1"), PersonID: "p1", TopK: 5,
	})
	if err != nil {
		t.Fatalf("Recall 失败: %v", err)
	}
	if len(items) != 1 || items[0].MatchedBy != "keyword" {
		t.Fatalf("FTS 降级应命中 1 条 keyword: %+v", items)
	}
}

package memory

// store_test.go 现行分区存储的关键路径：整理合并替换必须继承原分区、整分区落盘，
// 并在重新载入后保持一致；空合并结果必须被拒绝，不能清空旧记忆。

import (
	"context"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
)

// newTestStore 构造隔离的记忆库；嵌入服务置空，替换走「仅保留正文」的降级路径。
func newTestStore(t *testing.T) *Store {
	t.Helper()
	oldURL := config.AgentEmbeddingURL
	config.AgentEmbeddingURL = ""
	t.Cleanup(func() { config.AgentEmbeddingURL = oldURL })

	d := newStore(t.TempDir())
	if err := d.EnsureReady(); err != nil {
		t.Fatalf("初始化记忆库失败: %v", err)
	}
	return d
}

func TestReplaceChatRecordsPersists(t *testing.T) {
	d := newTestStore(t)
	for index, content := range []string{"早上喝了咖啡", "上午又喝了咖啡", "下午去散步"} {
		if err := d.appendRecord("alice", Record{Content: content, Timestamp: int64(100 + index)}); err != nil {
			t.Fatalf("写入记录失败: %v", err)
		}
	}
	items := d.ListConsolidationItems()
	if len(items) != 3 {
		t.Fatalf("应有 3 条记录，实际 %d", len(items))
	}
	oldIDs := []string{items[0].ID, items[1].ID}
	if err := d.ReplaceChatRecords(context.Background(), oldIDs, []string{"今天喝了两次咖啡"}); err != nil {
		t.Fatalf("替换失败: %v", err)
	}

	reloaded := newStore(d.baseDir)
	if err := reloaded.EnsureReady(); err != nil {
		t.Fatalf("重新载入失败: %v", err)
	}
	got := reloaded.ListConsolidationItems()
	if len(got) != 2 {
		t.Fatalf("替换后应有 2 条记录，实际 %d", len(got))
	}
	contents := make(map[string]bool, len(got))
	for _, item := range got {
		if item.Namespace != "alice" {
			t.Fatalf("合并结果必须继承原分区，实际 %q", item.Namespace)
		}
		contents[item.Content] = true
	}
	if !contents["今天喝了两次咖啡"] || !contents["下午去散步"] {
		t.Fatalf("替换后内容不符: %+v", contents)
	}
}

func TestReplaceChatRecordsRejectsEmptyMerged(t *testing.T) {
	d := newTestStore(t)
	if err := d.appendRecord("alice", Record{Content: "一条旧记忆"}); err != nil {
		t.Fatalf("写入记录失败: %v", err)
	}
	items := d.ListConsolidationItems()
	if err := d.ReplaceChatRecords(context.Background(), []string{items[0].ID}, []string{"   "}); err == nil {
		t.Fatalf("空合并结果应被拒绝")
	}
	if got := d.ListConsolidationItems(); len(got) != 1 {
		t.Fatalf("拒绝后旧记忆必须保留，实际 %d 条", len(got))
	}
}

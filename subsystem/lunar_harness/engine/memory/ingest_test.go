package memory

// ingest_test.go 聊天记录批量入档：原始时间、分区落盘与 MessageID 去重。

import (
	"context"
	"testing"
)

func TestStoreChatRecordsBatchKeepsTimestamp(t *testing.T) {
	store := newManagedStore(t)
	inputs := []ChatRecord{
		{Speaker: "钛宇", Role: RoleUser, Content: "第一条", MessageID: "m-1", Timestamp: 1700000000},
		{Speaker: "月华", Role: RoleAssistant, Content: "第二条", MessageID: "m-2", Timestamp: 1700000001},
		{Speaker: "钛宇", Role: RoleUser, Content: "第三条", MessageID: "m-3"},
	}
	saved, err := store.StoreChatRecords(context.Background(), inputs)
	if err != nil {
		t.Fatalf("批量写入失败: %v", err)
	}
	if len(saved) != 3 {
		t.Fatalf("应写入 3 条，实际 %d", len(saved))
	}
	if got := findRecord(t, store, "钛宇", "m-1"); got.Timestamp != 1700000000 {
		t.Fatalf("m-1 应保留原始发言时间，实际 %d", got.Timestamp)
	}
	if got := findRecord(t, store, "月华", "m-2"); got.Timestamp != 1700000001 {
		t.Fatalf("m-2 应保留原始发言时间，实际 %d", got.Timestamp)
	}
	if got := findRecord(t, store, "钛宇", "m-3"); got.Timestamp <= 0 {
		t.Fatalf("缺少原始时间时应按入档时间兜底，实际 %d", got.Timestamp)
	}

	// 同一 MessageID 再写一次不能翻倍。
	if _, err := store.StoreChatRecords(context.Background(), inputs); err != nil {
		t.Fatalf("重复写入失败: %v", err)
	}
	store.mu.RLock()
	count := len(store.records["钛宇"])
	store.mu.RUnlock()
	if count != 2 {
		t.Fatalf("钛宇分区应保持 2 条，实际 %d", count)
	}
}

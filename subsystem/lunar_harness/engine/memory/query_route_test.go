package memory

// query_route_test.go 覆盖主动查询与发言人统计：
//  1. 发言人统计只算该分区的有效聊天记录，给条数与最近时间；
//  2. 联想记忆在多个关键词间分配预算、按记录 ID 去重；
//  3. 单角色查询与表情包检索保持原有边界。
//
// 未注入嵌入实现，rank 自动退回关键词匹配，断言不依赖真实模型。

import (
	"context"
	"testing"
)

// newRouteStore 构造隔离的记忆库，嵌入不可用时走关键词通道。
func newRouteStore(t *testing.T) *Store {
	t.Helper()
	d := newStore(t.TempDir())
	if err := d.EnsureReady(); err != nil {
		t.Fatalf("记忆库初始化失败: %v", err)
	}
	return d
}

// seedRecords 向指定分区追加记录。
func seedRecords(t *testing.T, d *Store, partition string, records ...Record) {
	t.Helper()
	for _, record := range records {
		if _, err := d.appendRecord(partition, record); err != nil {
			t.Fatalf("写入分区 %s 失败: %v", partition, err)
		}
	}
}

// newRecord 构造一条测试记录。
func newRecord(id, role, content string, timestamp int64) Record {
	return Record{ID: id, Role: role, Content: content, Timestamp: timestamp}
}

// TestSpeakerMemoryStat 发言人统计只算有效聊天记录，并给出最近时间。
func TestSpeakerMemoryStat(t *testing.T) {
	d := newRouteStore(t)
	seedRecords(t, d, "alice",
		newRecord("a-01", RoleUser, "早上好", 10),
		newRecord("a-02", RoleAssistant, "早呀", 12),
		newRecord("a-03", RoleUser, "  ", 20), // 空正文不计
	)
	seedRecords(t, d, EmojiPartition, Record{ID: "e-01", Content: "开心", Timestamp: 99})

	stat, ok := d.SpeakerMemoryStat("alice")
	if !ok {
		t.Fatal("有记录时应返回 ok")
	}
	if stat.Records != 2 {
		t.Fatalf("统计应为 2 条记录，实得 %+v", stat)
	}
	if stat.LastTimestamp != 12 {
		t.Fatalf("最近时间应为 12，实得 %d", stat.LastTimestamp)
	}
	if _, ok := d.SpeakerMemoryStat("bob"); ok {
		t.Fatal("没有记录的分区不应返回 ok")
	}
	if _, ok := d.SpeakerMemoryStat("  "); ok {
		t.Fatal("空发言人不应返回 ok")
	}
}

// TestSpeakerMemoryStatUsesLastRecord 索引时间取分区最后一条有效记录，
// 避免旧入档时间大于新发言时间时把“最近一条”顶回过去。
func TestSpeakerMemoryStatUsesLastRecord(t *testing.T) {
	d := newRouteStore(t)
	seedRecords(t, d, "alice",
		newRecord("a-01", RoleUser, "旧记录，入档时间偏晚", 200),
		newRecord("a-02", RoleUser, "新记录，发言时间偏早", 100),
	)
	stat, ok := d.SpeakerMemoryStat("alice")
	if !ok {
		t.Fatal("有记录时应返回 ok")
	}
	if stat.LastTimestamp != 100 {
		t.Fatalf("应取最后一条记录的 100，实得 %d", stat.LastTimestamp)
	}
}

// TestQueryAssociativeMemoryBudgetAndDedupe 覆盖「多关键词分配预算并按 ID 去重」。
func TestQueryAssociativeMemoryBudgetAndDedupe(t *testing.T) {
	d := newRouteStore(t)
	seedRecords(t, d, "alice",
		newRecord("a-01", RoleUser, "苹果 香蕉", 1),
		newRecord("a-02", RoleUser, "苹果 苹果", 2),
		newRecord("a-03", RoleUser, "香蕉 香蕉", 3),
	)
	seedRecords(t, d, UnclassifiedPartition, newRecord("u-01", RoleUser, "苹果 香蕉 梨", 4))

	results, err := d.QueryAssociativeMemory(context.Background(), []string{"苹果", "香蕉"}, 3)
	if err != nil {
		t.Fatalf("联想记忆查询失败: %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("应取满 topK=3，实得 %d", len(results))
	}
	seen := make(map[string]bool, len(results))
	for _, entry := range results {
		if seen[entry.ID] {
			t.Fatalf("结果出现重复记录: %s", entry.ID)
		}
		seen[entry.ID] = true
	}
}

// TestQueryAssociativeMemoryMultiKeywordCoverage 多关键词联合检索优先覆盖全部关键词的记录。
func TestQueryAssociativeMemoryMultiKeywordCoverage(t *testing.T) {
	d := newRouteStore(t)
	seedRecords(t, d, "alice",
		newRecord("a-01", RoleUser, "蛋糕 约定", 1),
		newRecord("a-02", RoleUser, "蛋糕", 2),
		newRecord("a-03", RoleUser, "约定", 3),
	)
	results, err := d.QueryAssociativeMemory(context.Background(), []string{"蛋糕", "约定"}, 2)
	if err != nil {
		t.Fatalf("多关键词查询失败: %v", err)
	}
	if len(results) != 2 || results[0].ID != "a-01" {
		t.Fatalf("应优先返回同时覆盖两个关键词的 a-01，实得 %+v", results)
	}
}

// TestSingleUserContextMemoryOnlyOneUser 覆盖「单角色查询」：
// 只返回指定用户名分区内的条目，不夹带其它用户域，并按时间升序输出。
func TestSingleUserContextMemoryOnlyOneUser(t *testing.T) {
	d := newRouteStore(t)
	seedRecords(t, d, GroupWatch,
		newRecord("w-01", RoleAssistant, "看了《猫》 橘猫", 20),
		newRecord("w-02", RoleAssistant, "看了《狗》 橘猫 训练", 10),
	)
	seedRecords(t, d, "alice", newRecord("a-01", RoleUser, "橘猫", 30))

	entries, err := d.SingleUserContextMemory(context.Background(), GroupWatch, "橘猫", 5)
	if err != nil {
		t.Fatalf("单角色查询失败: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("应只返回观影片区的 2 条，实得 %d", len(entries))
	}
	for _, entry := range entries {
		if entry.Namespace != GroupWatch {
			t.Fatalf("结果混入了其它用户域: %+v", entry)
		}
	}
	if entries[0].ID != "w-02" || entries[1].ID != "w-01" {
		t.Fatalf("结果应按时间升序，实得 %+v", entries)
	}
}

// TestSearchEmojiOnlyEmojiPartition 覆盖「表情包检索只查表情包分区」。
func TestSearchEmojiOnlyEmojiPartition(t *testing.T) {
	d := newRouteStore(t)
	seedRecords(t, d, EmojiPartition, Record{
		ID: "e-01", Content: "开心 表情", URL: "/file/read/memory/a.webp", Timestamp: 1,
	})
	seedRecords(t, d, "alice", newRecord("a-01", RoleUser, "开心", 2))

	results, err := d.SearchEmoji(context.Background(), "开心", 5)
	if err != nil {
		t.Fatalf("表情包检索失败: %v", err)
	}
	if len(results) != 1 || results[0].ID != "e-01" {
		t.Fatalf("应只命中表情包分区记录，实得 %+v", results)
	}
	if results[0].Namespace != EmojiPartition {
		t.Fatalf("表情包结果归属应为 %s，实得 %s", EmojiPartition, results[0].Namespace)
	}
}

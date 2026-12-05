package memory

// query_route_test.go 覆盖新版三段召回：
//  1. 发言者专属只查本轮最后一个发言者的分区；
//  2. 应答者专属只取该人格分区里 RoleAssistant 的记录；
//  3. 全局共享用剩余额度补齐，按记录 ID 去重，表情包分区不参与；
//  4. 联想记忆在多个关键词间分配预算、按记录 ID 去重；
//  5. 单角色查询与表情包检索保持原有边界。
//
// 未注入嵌入实现，rank 自动退回关键词匹配，断言不依赖真实模型。

import (
	"context"
	"fmt"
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

// TestRecallThreeSegments 发言者、应答者、全局三段各自归属正确。
func TestRecallThreeSegments(t *testing.T) {
	d := newRouteStore(t)
	for i := 0; i < RecallSpeakerLimit+2; i++ {
		seedRecords(t, d, "alice", newRecord(fmt.Sprintf("a-%02d", i), RoleUser, fmt.Sprintf("咖啡记录%02d", i), int64(10+i)))
	}
	seedRecords(t, d, "月华",
		newRecord("l-user", RoleUser, "咖啡 用户侧残留", 30),
		newRecord("l-01", RoleAssistant, "咖啡 我自己说过", 31),
	)
	seedRecords(t, d, "bob", newRecord("b-01", RoleUser, "咖啡 全局命中", 40))
	seedRecords(t, d, EmojiPartition, Record{ID: "e-01", Content: "咖啡 表情", Timestamp: 50})

	result, err := d.Recall(context.Background(), RecallRequest{Speaker: "alice", Persona: "月华", Query: "咖啡"})
	if err != nil {
		t.Fatalf("三段召回失败: %v", err)
	}
	if got := len(result.Speaker); got != RecallSpeakerLimit {
		t.Fatalf("发言者条目应限制为 %d，实得 %d", RecallSpeakerLimit, got)
	}
	for _, entry := range result.Speaker {
		if entry.Namespace != "alice" {
			t.Fatalf("发言者条目混入其它分区: %+v", entry)
		}
	}
	if got := len(result.Persona); got != 1 || result.Persona[0].ID != "l-01" {
		t.Fatalf("应答者条目只应取 RoleAssistant 记录，实得 %+v", result.Persona)
	}
	for _, entry := range result.Global {
		if entry.Namespace == EmojiPartition {
			t.Fatalf("全局结果不应包含表情包分区: %+v", entry)
		}
		if entry.ID == "l-01" {
			t.Fatalf("全局结果不应重复应答者段已取走的记录: %+v", entry)
		}
	}
}

// TestRecallExcludesUsedFromGlobal 全局段用剩余额度补齐，且不重复前三段取走的记录。
func TestRecallExcludesUsedFromGlobal(t *testing.T) {
	d := newRouteStore(t)
	seedRecords(t, d, "alice", newRecord("a-01", RoleUser, "咖啡", 1))
	seedRecords(t, d, "月华", newRecord("l-01", RoleAssistant, "咖啡", 2))
	seedRecords(t, d, "bob", newRecord("b-01", RoleUser, "咖啡", 3))
	seedRecords(t, d, "carol", newRecord("c-01", RoleUser, "咖啡", 4))

	result, err := d.Recall(context.Background(), RecallRequest{Speaker: "alice", Persona: "月华", Query: "咖啡"})
	if err != nil {
		t.Fatalf("三段召回失败: %v", err)
	}
	seen := map[string]bool{}
	for _, group := range [][]Entry{result.Speaker, result.Persona, result.Global} {
		for _, entry := range group {
			if seen[entry.ID] {
				t.Fatalf("结果出现重复记录: %s", entry.ID)
			}
			seen[entry.ID] = true
		}
	}
	if !seen["b-01"] || !seen["c-01"] {
		t.Fatalf("全局段应补足其余分区记录，实得 %+v", result.Global)
	}
}

// TestRecallEmptyQuery 空查询不返回任何内容。
func TestRecallEmptyQuery(t *testing.T) {
	d := newRouteStore(t)
	seedRecords(t, d, "alice", newRecord("a-01", RoleUser, "咖啡", 1))
	result, err := d.Recall(context.Background(), RecallRequest{Speaker: "alice", Persona: "月华", Query: "  "})
	if err != nil {
		t.Fatalf("三段召回失败: %v", err)
	}
	if len(result.Speaker)+len(result.Persona)+len(result.Global) != 0 {
		t.Fatalf("空查询不应召回任何条目: %+v", result)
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

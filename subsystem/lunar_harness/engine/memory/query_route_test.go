package memory

// query_route_test.go 覆盖现行查询路由：
//  1. 自动上下文补全按聊天对象分区检索，单对象不超过 PerUserLimit；
//  2. 一轮最多处理 MaxUsersPerRound 个聊天对象；
//  3. 没有用户前缀时全部走远期全局检索，表情包分区不参与；
//  4. 全局结果遵守 topK 预算并按时间升序；
//  5. 联想记忆在多个关键词间分配预算、按记录 ID 去重；
//  6. 表情包检索只查 EMOTIONAL_EXPRESSION 分区。
//
// 嵌入服务置空，rank 自动退回关键词匹配，断言不依赖真实模型。

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
)

// newRouteStore 构造隔离的记忆库，嵌入服务置空以走关键词通道。
func newRouteStore(t *testing.T) *Store {
	t.Helper()
	origURL := config.AgentEmbeddingURL
	config.AgentEmbeddingURL = ""
	t.Cleanup(func() { config.AgentEmbeddingURL = origURL })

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
		if err := d.appendRecord(partition, record); err != nil {
			t.Fatalf("写入分区 %s 失败: %v", partition, err)
		}
	}
}

// newRecord 构造一条测试记录。
func newRecord(id, content string, timestamp int64) Record {
	return Record{ID: id, Content: content, Timestamp: timestamp}
}

// TestAutomaticContextCompletionPerUserPriority 覆盖「按聊天对象分区检索」：
// 结果只来自该用户目录，单对象条目数不超过 PerUserLimit，且按时间升序。
func TestAutomaticContextCompletionPerUserPriority(t *testing.T) {
	d := newRouteStore(t)
	for i := 0; i < PerUserLimit+2; i++ {
		seedRecords(t, d, "alice", newRecord(fmt.Sprintf("a-%02d", i), fmt.Sprintf("咖啡记录%02d", i), int64(10+i)))
	}
	seedRecords(t, d, "bob", newRecord("b-01", "咖啡记录bob", 30))

	guide := "[用户: alice]: 咖啡\n[用户: bob]: 咖啡"
	result, err := d.AutomaticContextCompletion(context.Background(), guide, 20)
	if err != nil {
		t.Fatalf("自动上下文补全失败: %v", err)
	}
	if len(result.PerUser) != 2 {
		t.Fatalf("应有 2 个聊天对象，实得 %d", len(result.PerUser))
	}
	if result.PerUser[0].UserName != "alice" || result.PerUser[1].UserName != "bob" {
		t.Fatalf("聊天对象顺序与首次出现不一致: %+v", result.PerUser)
	}
	if got := len(result.PerUser[0].Entries); got != PerUserLimit {
		t.Fatalf("单对象条目应限制为 %d，实得 %d", PerUserLimit, got)
	}
	if got := len(result.PerUser[1].Entries); got != 1 {
		t.Fatalf("bob 应有 1 条，实得 %d", got)
	}
	for _, group := range result.PerUser {
		for _, entry := range group.Entries {
			if entry.Namespace != group.UserName {
				t.Fatalf("条目 %s 归属 %q，应属于 %q", entry.ID, entry.Namespace, group.UserName)
			}
		}
	}
	entries := result.PerUser[0].Entries
	for i := 1; i < len(entries); i++ {
		if entries[i-1].Timestamp > entries[i].Timestamp {
			t.Fatalf("聊天对象条目应按时间升序: %d > %d", entries[i-1].Timestamp, entries[i].Timestamp)
		}
	}
}

// TestAutomaticContextCompletionUserLimit 覆盖「一轮最多处理 MaxUsersPerRound 个聊天对象」。
func TestAutomaticContextCompletionUserLimit(t *testing.T) {
	d := newRouteStore(t)
	lines := make([]string, 0, MaxUsersPerRound+1)
	for i := 0; i <= MaxUsersPerRound; i++ {
		user := fmt.Sprintf("u%02d", i)
		seedRecords(t, d, user, newRecord("id-"+user, "咖啡", int64(i+1)))
		lines = append(lines, "[用户: "+user+"]: 咖啡")
	}

	result, err := d.AutomaticContextCompletion(context.Background(), strings.Join(lines, "\n"), 20)
	if err != nil {
		t.Fatalf("自动上下文补全失败: %v", err)
	}
	if len(result.PerUser) != MaxUsersPerRound {
		t.Fatalf("应只处理 %d 个聊天对象，实得 %d", MaxUsersPerRound, len(result.PerUser))
	}
	for index, group := range result.PerUser {
		want := fmt.Sprintf("u%02d", index)
		if group.UserName != want {
			t.Fatalf("第 %d 个聊天对象应为 %s，实得 %s", index, want, group.UserName)
		}
	}
}

// TestAutomaticContextCompletionGlobalFallback 覆盖「无用户前缀走远期全局」：
// 只看非表情包分区，遵守 topK 预算，结果按时间升序。
func TestAutomaticContextCompletionGlobalFallback(t *testing.T) {
	d := newRouteStore(t)
	seedRecords(t, d, "alice", newRecord("a-01", "月华 咖啡", 20))
	seedRecords(t, d, UnclassifiedPartition,
		newRecord("u-01", "月华 咖啡 无归属", 10),
		newRecord("u-02", "月华 咖啡 匿名", 30),
	)
	seedRecords(t, d, EmojiPartition, Record{
		ID: "e-01", Content: "月华 咖啡 表情", URL: "/file/read/memory/a.webp", Timestamp: 40,
	})

	result, err := d.AutomaticContextCompletion(context.Background(), "月华", 2)
	if err != nil {
		t.Fatalf("自动上下文补全失败: %v", err)
	}
	if len(result.PerUser) != 0 {
		t.Fatalf("无用户前缀时不应产生聊天对象结果，实得 %d", len(result.PerUser))
	}
	if len(result.Global) != 2 {
		t.Fatalf("远期结果应取满预算 2 条，实得 %d", len(result.Global))
	}
	for _, entry := range result.Global {
		if entry.Namespace == EmojiPartition {
			t.Fatalf("远期结果不应包含表情包分区: %+v", entry)
		}
	}
	if result.Global[0].ID != "u-01" || result.Global[1].ID != "a-01" {
		t.Fatalf("远期结果应按时间升序，实得 %+v", result.Global)
	}
}

// TestQueryAssociativeMemoryBudgetAndDedupe 覆盖「多关键词分配预算并按 ID 去重」。
func TestQueryAssociativeMemoryBudgetAndDedupe(t *testing.T) {
	d := newRouteStore(t)
	seedRecords(t, d, "alice",
		newRecord("a-01", "苹果 香蕉", 1),
		newRecord("a-02", "苹果 苹果", 2),
		newRecord("a-03", "香蕉 香蕉", 3),
	)
	seedRecords(t, d, UnclassifiedPartition, newRecord("u-01", "苹果 香蕉 梨", 4))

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
		newRecord("w-01", "看了《猫》 橘猫", 20),
		newRecord("w-02", "看了《狗》 橘猫 训练", 10),
	)
	seedRecords(t, d, "alice", newRecord("a-01", "橘猫", 30))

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
	seedRecords(t, d, "alice", newRecord("a-01", "开心", 2))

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

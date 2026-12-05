package memory

// store_test.go 现行分区存储的关键路径：整理合并替换必须继承原分区、整分区落盘，
// 并在重新载入后保持一致；空合并结果必须被拒绝，不能清空旧记忆。

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// newTestStore 构造隔离的记忆库；未注入嵌入实现时替换走「仅保留正文」的降级路径。
func newTestStore(t *testing.T) *Store {
	t.Helper()
	d := newStore(t.TempDir())
	if err := d.EnsureReady(); err != nil {
		t.Fatalf("初始化记忆库失败: %v", err)
	}
	return d
}

func TestReplaceChatRecordsPersists(t *testing.T) {
	d := newTestStore(t)
	for index, content := range []string{"早上喝了咖啡", "上午又喝了咖啡", "下午去散步"} {
		if _, err := d.appendRecord("alice", Record{Role: RoleUser, Content: content, Timestamp: int64(100 + index)}); err != nil {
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
	if _, err := d.appendRecord("alice", Record{Role: RoleUser, Content: "一条旧记忆"}); err != nil {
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

// TestStoreChatRecordDiscardsInvalid 没有发言者或角色缺失的发言属于无效数据，
// 直接丢弃，不落任何分区。
func TestStoreChatRecordDiscardsInvalid(t *testing.T) {
	d := newTestStore(t)
	cases := []ChatRecord{
		{Speaker: "", Role: RoleUser, Content: "没有发言者"},
		{Speaker: "   ", Role: RoleUser, Content: "空白发言者"},
		{Speaker: "alice", Role: "", Content: "没有角色"},
		{Speaker: "alice", Role: "system", Content: "非法角色"},
	}
	for _, input := range cases {
		if id, err := d.StoreChatRecord(context.Background(), input); err != nil || id != "" {
			t.Fatalf("无效发言应被丢弃，输入=%+v，实得 id=%q err=%v", input, id, err)
		}
	}
	if got := d.ListConsolidationItems(); len(got) != 0 {
		t.Fatalf("无效发言不应落库，实际 %d 条", len(got))
	}
}

// TestStoreChatRecordReturnsAndDedupes 写入口返回记录 ID，并按消息 ID 与
// 「同角色同正文」两条规则去重；角色随记录落库。
func TestStoreChatRecordReturnsAndDedupes(t *testing.T) {
	d := newTestStore(t)
	first, err := d.StoreChatRecord(context.Background(), ChatRecord{
		Speaker: "alice", Role: RoleUser, Content: "[用户: alice]: 你好", MessageID: "m-1",
	})
	if err != nil {
		t.Fatalf("写入聊天记录失败: %v", err)
	}
	if first != "m-1" {
		t.Fatalf("应返回消息稳定 ID，实得 %q", first)
	}
	second, err := d.StoreChatRecord(context.Background(), ChatRecord{
		Speaker: "alice", Role: RoleUser, Content: "[用户: alice]: 你好", MessageID: "m-1",
	})
	if err != nil || second != first {
		t.Fatalf("同一消息 ID 应去重并返回原 ID，实得 %q, err=%v", second, err)
	}
	third, err := d.StoreChatRecord(context.Background(), ChatRecord{
		Speaker: "alice", Role: RoleUser, Content: "[用户: alice]: 你好",
	})
	if err != nil || third != first {
		t.Fatalf("分区末尾同角色同正文应去重，实得 %q, err=%v", third, err)
	}

	if _, err := d.StoreChatRecord(context.Background(), ChatRecord{
		Speaker: "月华", Role: RoleAssistant, Content: "[用户: 月华]: 我在呢",
	}); err != nil {
		t.Fatalf("写入人格记录失败: %v", err)
	}
	alice := d.partitionSnapshot("alice")
	if len(alice) != 1 || alice[0].Role != RoleUser {
		t.Fatalf("用户分区应只有一条 user 记录，实得 %+v", alice)
	}
	lunar := d.partitionSnapshot("月华")
	if len(lunar) != 1 || lunar[0].Role != RoleAssistant {
		t.Fatalf("人格分区应只有一条 assistant 记录，实得 %+v", lunar)
	}
}

// TestLoadPurgesInvalidChatRecords 加载时直接销毁不合格数据：
// 聊天分区里无角色的记录被物理删除，无发言者的 UNCLASSIFIED 分区整体销毁；
// 表情包与内容管理集合不属于聊天发言，原样保留。
func TestLoadPurgesInvalidChatRecords(t *testing.T) {
	dir := t.TempDir()
	d := newStore(dir)
	if err := d.EnsureReady(); err != nil {
		t.Fatalf("初始化记忆库失败: %v", err)
	}
	if _, err := d.appendRecord("alice", Record{ID: "a-valid", Role: RoleUser, Content: "有效发言", Timestamp: 1}); err != nil {
		t.Fatalf("写入有效记录失败: %v", err)
	}
	if _, err := d.appendRecord("alice", Record{ID: "a-invalid", Content: "无角色发言", Timestamp: 2}); err != nil {
		t.Fatalf("写入无效记录失败: %v", err)
	}
	if _, err := d.appendRecord(UnclassifiedPartition, Record{ID: "u-1", Role: RoleUser, Content: "无发言者", Timestamp: 3}); err != nil {
		t.Fatalf("写入无归属记录失败: %v", err)
	}
	if _, err := d.appendRecord(EmojiPartition, Record{ID: "e-1", Content: "表情", Timestamp: 4}); err != nil {
		t.Fatalf("写入表情记录失败: %v", err)
	}
	if err := d.CreateCollection("读书笔记"); err != nil {
		t.Fatalf("创建集合失败: %v", err)
	}
	if _, err := d.appendRecord("读书笔记", Record{ID: "n-1", Content: "笔记", Timestamp: 5}); err != nil {
		t.Fatalf("写入集合记录失败: %v", err)
	}

	reloaded := newStore(dir)
	if err := reloaded.EnsureReady(); err != nil {
		t.Fatalf("重新加载记忆库失败: %v", err)
	}
	alice := reloaded.partitionSnapshot("alice")
	if len(alice) != 1 || alice[0].ID != "a-valid" {
		t.Fatalf("聊天分区应只剩有效记录，实得 %+v", alice)
	}
	onDisk, err := readPartition(dir, "alice")
	if err != nil {
		t.Fatalf("读取落盘分区失败: %v", err)
	}
	if len(onDisk) != 1 || onDisk[0].ID != "a-valid" {
		t.Fatalf("磁盘上的无角色记录必须被物理删除，实得 %+v", onDisk)
	}
	if _, exists := reloaded.records[UnclassifiedPartition]; exists {
		t.Fatalf("无发言者分区不应进入内存")
	}
	if _, err := os.Stat(filepath.Join(dir, UnclassifiedPartition)); !os.IsNotExist(err) {
		t.Fatalf("无发言者分区目录应被销毁，stat err=%v", err)
	}
	if got := reloaded.partitionSnapshot(EmojiPartition); len(got) != 1 {
		t.Fatalf("表情包分区应原样保留，实得 %+v", got)
	}
	if got := reloaded.partitionSnapshot("读书笔记"); len(got) != 1 {
		t.Fatalf("内容管理集合应原样保留，实得 %+v", got)
	}
}

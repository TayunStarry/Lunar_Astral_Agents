package memory

// rotation_test.go 轮转入库的硬约束：分区与角色合法、单条不超过 256 字、
// 逐字符重复不重复入库、原始时间保留、跨分区互不影响。

import (
	"context"
	"strings"
	"testing"
)

func TestAppendRotationRecordsValidatesAndDedupes(t *testing.T) {
	d := newTestStore(t)
	if _, err := d.appendRecord("alice", Record{Role: RoleUser, Content: "旧记忆", Timestamp: 10}); err != nil {
		t.Fatalf("写入旧记忆失败: %v", err)
	}

	report, err := d.AppendRotationRecords(context.Background(), []RotationRecord{
		{Namespace: "alice", Role: RoleUser, Content: "旧记忆", Timestamp: 11},
		{Namespace: "alice", Role: RoleUser, Content: "新记忆", Timestamp: 123},
		{Namespace: "alice", Role: RoleUser, Content: "新记忆", Timestamp: 124},
		{Namespace: "   ", Role: RoleUser, Content: "没有分区"},
		{Namespace: "alice", Role: "system", Content: "非法角色"},
		{Namespace: "alice", Role: RoleUser, Content: strings.Repeat("长", MaxRetainedRunes+1)},
		{Namespace: "bob", Role: RoleAssistant, Content: "另一个人的记忆", Timestamp: 7},
	})
	if err != nil {
		t.Fatalf("轮转入库失败: %v", err)
	}
	if report.Written != 2 {
		t.Fatalf("应写入 2 条，实际 %d（重复 %d，拒绝 %d）", report.Written, report.Duplicated, report.Rejected)
	}
	if report.Duplicated != 2 {
		t.Fatalf("应跳过 2 条重复，实际 %d", report.Duplicated)
	}
	if report.Rejected != 3 {
		t.Fatalf("应拒绝 3 条非法记录，实际 %d", report.Rejected)
	}

	reloaded := newStore(d.localDir)
	if err := reloaded.EnsureReady(); err != nil {
		t.Fatalf("重新载入失败: %v", err)
	}
	all := reloaded.allSnapshot()
	alice := all["alice"]
	if len(alice) != 2 {
		t.Fatalf("alice 应有 2 条，实际 %d", len(alice))
	}
	if alice[1].Content != "新记忆" || alice[1].Timestamp != 123 {
		t.Fatalf("新记忆必须保留原始时间 123，实际 %+v", alice[1])
	}
	if alice[0].Content != "旧记忆" {
		t.Fatalf("旧记忆必须保留，实际 %+v", alice[0])
	}
	bob := all["bob"]
	if len(bob) != 1 || bob[0].Role != RoleAssistant {
		t.Fatalf("跨分区写入不符: %+v", bob)
	}
}

// TestAppendRotationRecordsEmpty 空批次不改变任何分区。
func TestAppendRotationRecordsEmpty(t *testing.T) {
	d := newTestStore(t)
	report, err := d.AppendRotationRecords(context.Background(), nil)
	if err != nil {
		t.Fatalf("空批次应成功: %v", err)
	}
	if report.Written != 0 {
		t.Fatalf("空批次不应写任何条目，实际 %d", report.Written)
	}
	if got := d.allSnapshot(); len(got) != 0 {
		t.Fatalf("空批次不应产生记录，实际 %d", len(got))
	}
}

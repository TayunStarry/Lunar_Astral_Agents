package forum

// forum_test.go 钉住论坛链的记忆流：本轮召回记忆、执行后写回一条完整上下文。

import (
	"context"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/memory"
)

func TestRunInjectsMemoryAndRecordsRound(t *testing.T) {
	oldRun, oldLoad, oldRecord := runRound, loadMemoryContext, recordMemory
	t.Cleanup(func() {
		runRound, loadMemoryContext, recordMemory = oldRun, oldLoad, oldRecord
	})

	var gotMemory string
	loadMemoryContext = func(context.Context, string) string { return "- [2026-11-16 20:00] 旧记忆" }
	runRound = func(_ context.Context, instruction, memoryContext string) (string, error) {
		gotMemory = memoryContext
		return "论坛答复：" + instruction, nil
	}
	var recorded []memory.ContextRecord
	recordMemory = func(_ context.Context, record memory.ContextRecord) error {
		recorded = append(recorded, record)
		return nil
	}

	result, err := Run("先发一个求助")
	if err != nil {
		t.Fatalf("Run 失败: %v", err)
	}
	if gotMemory != "- [2026-11-16 20:00] 旧记忆" {
		t.Fatalf("应把记忆上下文交给智能体，实际 %q", gotMemory)
	}
	if result.Text != "论坛答复：先发一个求助" {
		t.Fatalf("答复不符: %q", result.Text)
	}
	if !strings.HasPrefix(result.Activity, "月华刚刚") || !strings.Contains(result.Activity, "不记得了就回忆一下") {
		t.Fatalf("运行时标题不符合模板: %q", result.Activity)
	}
	if len(recorded) != 1 {
		t.Fatalf("成功后应写入一条记忆，实际 %d", len(recorded))
	}
	if recorded[0].Subject != "《互助论坛》" || !strings.Contains(recorded[0].Detail, "先发一个求助") {
		t.Fatalf("记忆正文不符: %+v", recorded[0])
	}
}

func TestRunWorksWithoutMemory(t *testing.T) {
	oldRun, oldLoad, oldRecord := runRound, loadMemoryContext, recordMemory
	t.Cleanup(func() {
		runRound, loadMemoryContext, recordMemory = oldRun, oldLoad, oldRecord
	})

	loadMemoryContext = func(context.Context, string) string { return "" }
	runRound = func(_ context.Context, instruction, _ string) (string, error) {
		return "答复：" + instruction, nil
	}
	recordMemory = func(context.Context, memory.ContextRecord) error { return nil }

	if _, err := Run("看看最近的话题"); err != nil {
		t.Fatalf("记忆为空时仍应可运行: %v", err)
	}
}

func TestRunRejectsEmptyInstruction(t *testing.T) {
	if _, err := Run("   "); err == nil {
		t.Fatal("空指令应被拒绝")
	}
}

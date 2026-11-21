package agentbase

// context_test.go 覆盖上下文快照的三条约定：
//  1. 记录请求消息、回复、推理与工具结果，并保持真实轮次序号；
//  2. 调用方未声明 Agent 时按显示名归并到同一智能体（导出端据此兜底）；
//  3. 超大内联二进制在快照里被替换为长度说明，不把 base64 常驻内存。

import (
	"strings"
	"testing"
	"time"
)

// TestContextSnapshotRecordsCallsAndToolResults 覆盖正常调用与工具结果回填。
func TestContextSnapshotRecordsCallsAndToolResults(t *testing.T) {
	ResetContextRecords()
	defer ResetContextRecords()

	record := contextBegin("viewer_remark", "观影评论", []Message{
		{Role: "system", Content: "只写感受"},
		{Role: "user", Content: "写一条评论"},
	})
	contextFinish(record, Reply{
		Text:      "好的",
		Reasoning: "先想一句",
		ToolCalls: []ToolCall{{ID: "call-1", Type: "function", Function: ToolFunction{Name: "save", Arguments: `{"text":"好看"}`}}},
	}, nil, 1500*time.Millisecond)
	contextAttachToolResult("viewer_remark", "观影评论", "call-1", "save", "已保存", true, nil)

	snapshot := ContextSnapshotFor("viewer_remark", "观影评论")
	if len(snapshot.Calls) != 1 {
		t.Fatalf("应记录 1 次调用，实际 %d", len(snapshot.Calls))
	}
	call := snapshot.Calls[0]
	if call.Round != 1 || call.Agent != "viewer_remark" || call.Role != "观影评论" {
		t.Fatalf("轮次/归属错误: %#v", call)
	}
	if call.Content != "好的" || call.Reasoning != "先想一句" {
		t.Fatalf("回复内容错误: %#v", call)
	}
	if len(call.ToolResults) != 1 || call.ToolResults[0].Content != "已保存" || !call.ToolResults[0].Done {
		t.Fatalf("工具结果错误: %#v", call.ToolResults)
	}
	if !strings.Contains(string(call.Messages), "写一条评论") {
		t.Fatalf("请求消息快照缺失: %s", call.Messages)
	}

	// 未声明 Agent 的调用按显示名兜底，仍归到同一智能体
	fallback := contextBegin("", "观影评论", []Message{{Role: "user", Content: "再来一条"}})
	contextFinish(fallback, Reply{Text: "第二条"}, nil, 0)
	snapshot = ContextSnapshotFor("viewer_remark", "观影评论")
	if len(snapshot.Calls) != 2 {
		t.Fatalf("角色兜底未归并，实际 %d 条", len(snapshot.Calls))
	}
	if snapshot.Created != 2 {
		t.Fatalf("累计调用次数错误: %d", snapshot.Created)
	}
}

// TestContextSnapshotStripsInlineBinary 覆盖超大请求快照的处理。
func TestContextSnapshotStripsInlineBinary(t *testing.T) {
	ResetContextRecords()
	defer ResetContextRecords()

	image := "data:image/png;base64," + strings.Repeat("A", contextRecordMaxBytes)
	record := contextBegin("painter", "图像绘制", []Message{{
		Role: "user",
		Content: []any{map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": image},
		}},
	}})
	contextFinish(record, Reply{Text: "收到"}, nil, 0)

	snapshot := ContextSnapshotFor("painter", "图像绘制")
	if len(snapshot.Calls) != 1 {
		t.Fatalf("应记录 1 次调用，实际 %d", len(snapshot.Calls))
	}
	raw := string(snapshot.Calls[0].Messages)
	if strings.Contains(raw, strings.Repeat("A", 1024)) {
		t.Fatal("快照不应保留大段 base64")
	}
	if !strings.Contains(raw, "内联二进制已省略") {
		t.Fatalf("快照缺少省略说明: %s", raw)
	}
	if snapshot.Calls[0].MessagesNote == "" {
		t.Fatal("应给出快照省略说明")
	}
}

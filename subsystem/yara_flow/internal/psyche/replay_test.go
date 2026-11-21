package psyche

import (
	"strings"
	"testing"

	"YaraFlow/internal/harness"
)

func TestReplayMessagesRebuildsToolPairs(t *testing.T) {
	events := []harness.Event{
		{Seq: 1, Run: 1, Type: "turn/start", Data: map[string]any{"objective": "定位"}},
		{Seq: 2, Run: 1, Step: 1, Type: "assistant/message", Data: map[string]any{"content": "", "tool_calls": []string{"read_file"}}},
		{Seq: 3, Run: 1, Step: 1, Type: "tool/result", Data: map[string]any{"tool": "read_file", "args": `{"path":"a.js","start_line":240}`, "ok": true, "output": "240 | x = 1"}},
		{Seq: 4, Run: 1, Step: 2, Type: "assistant/message", Data: map[string]any{"content": "看完了，还差一行", "tool_calls": []string{}}},
	}
	got := replayMessages(events, 2, 12, 12000)
	if len(got) != 3 {
		t.Fatalf("应回放 3 条消息，got %d: %+v", len(got), got)
	}
	if got[0].Role != "assistant" || len(got[0].ToolCalls) != 1 {
		t.Fatalf("第一条应是带工具调用的 assistant: %+v", got[0])
	}
	if got[0].ToolCalls[0].Function.Name != "read_file" || !strings.Contains(got[0].ToolCalls[0].Function.Arguments, "240") {
		t.Fatalf("工具名/参数没回放对: %+v", got[0].ToolCalls[0])
	}
	if got[1].Role != "tool" || got[1].ToolCallID != got[0].ToolCalls[0].ID {
		t.Fatalf("工具结果要和调用配对: %+v", got[1])
	}
	if got[2].Role != "assistant" || !strings.Contains(got[2].Content, "还差一行") {
		t.Fatalf("纯文字步骤应保留: %+v", got[2])
	}
}

func TestReplayMessagesKeepsSummaryAndDropsOlder(t *testing.T) {
	events := []harness.Event{
		{Seq: 1, Run: 1, Step: 1, Type: "assistant/message", Data: map[string]any{"content": "", "tool_calls": []string{"list_files"}}},
		{Seq: 2, Run: 1, Step: 1, Type: "tool/result", Data: map[string]any{"tool": "list_files", "args": "{}", "ok": true, "output": strings.Repeat("老", 400)}},
		{Seq: 3, Run: 1, Type: "compaction/summary", Data: map[string]any{"summary": "已经读过 a.js 240-246 行"}},
		{Seq: 4, Run: 1, Step: 2, Type: "assistant/message", Data: map[string]any{"content": "", "tool_calls": []string{"read_file"}}},
		{Seq: 5, Run: 1, Step: 2, Type: "tool/result", Data: map[string]any{"tool": "read_file", "args": `{"path":"a.js","start_line":242}`, "ok": true, "output": "242 | assert x"}},
	}
	got := replayMessages(events, 2, 12, 12000)
	if len(got) != 3 {
		t.Fatalf("摘要 + 压缩后的 1 步 = 3 条，got %d: %+v", len(got), got)
	}
	if got[0].Role != "user" || !strings.Contains(got[0].Content, "240-246") {
		t.Fatalf("摘要应作为第一条背景: %+v", got[0])
	}
	for _, m := range got {
		if strings.Contains(m.Content, strings.Repeat("老", 10)) {
			t.Fatal("摘要之前的工具输出不该再回放")
		}
	}
}

func TestReplayMessagesCapsStepsAndChars(t *testing.T) {
	var events []harness.Event
	for step := 1; step <= 20; step++ {
		events = append(events,
			harness.Event{Seq: int64(step * 2), Run: 1, Step: step, Type: "assistant/message", Data: map[string]any{"content": "", "tool_calls": []string{"read_file"}}},
			harness.Event{Seq: int64(step*2 + 1), Run: 1, Step: step, Type: "tool/result", Data: map[string]any{"tool": "read_file", "args": "{}", "ok": true, "output": strings.Repeat("x", 1000)}},
		)
	}
	got := replayMessages(events, 2, 5, 100000)
	// 5 步，每步 1 条 assistant + 1 条 tool。
	if len(got) != 10 {
		t.Fatalf("应按步数截断为 10 条，got %d", len(got))
	}
	// 每步 500 字上限：1000 字的输出应被截断。
	if len([]rune(got[1].Content)) > 520 {
		t.Fatalf("单条工具输出应截断，got %d 字", len([]rune(got[1].Content)))
	}
	if replayMessages(events, 1, 12, 12000) != nil {
		t.Fatal("第 1 段没有历史可回放")
	}
}

func TestReplayMessagesNormalizesBadArgs(t *testing.T) {
	events := []harness.Event{
		{Seq: 1, Run: 1, Step: 1, Type: "assistant/message", Data: map[string]any{"content": "", "tool_calls": []string{"read_file"}}},
		{Seq: 2, Run: 1, Step: 1, Type: "tool/result", Data: map[string]any{"tool": "read_file", "args": "not-json", "ok": true, "output": "x"}},
	}
	got := replayMessages(events, 2, 12, 12000)
	if len(got) != 2 || got[0].ToolCalls[0].Function.Arguments != "{}" {
		t.Fatalf("坏参数应退回 {}: %+v", got)
	}
}

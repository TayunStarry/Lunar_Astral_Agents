package decision

import (
	"strings"
	"testing"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
)

// ① 同一轮直接返回原生 tool_calls、不带 JSON：必须照常执行，不能被"没输出决策 JSON"打断。
func TestPlanFCNativeToolCallWithoutJSONStillExecutes(t *testing.T) {
	call := &llm.ToolCallResponse{
		ToolCalls: []llm.ToolCall{{
			ID:       "call_1",
			Type:     "function",
			Function: llm.ToolCallFunction{Name: "send_voice", Arguments: `{"language":"ja"}`},
		}},
	}
	final := &llm.ToolCallResponse{
		Content: `{"kind":"reply","reason":"已发出语音问候","needs_action":false}`,
	}
	toolSet := ToolSet{Visible: []config.ToolDefData{{Name: "send_voice"}}}
	result, executor := runPlanFCWithTools(t, toolSet, call, final)

	if len(executor.calls) != 1 || executor.calls[0] != "send_voice" {
		t.Fatalf("原生 tool_call 应被执行一次，实际 calls=%v", executor.calls)
	}
	if result == nil || result.Decision == nil || !result.Decision.ReplyNeeded {
		t.Fatalf("工具执行完应正常回复: %+v", result)
	}
}

// ② 只回一行 {"kind":"reply"}：仍按普通回复处理，不因为没有 tool_call 被拒。
func TestPlanFCReplyJSONWithoutToolCall(t *testing.T) {
	final := &llm.ToolCallResponse{
		Content: `{"kind":"reply","reason":"插一句","needs_action":false}`,
	}
	toolSet := ToolSet{Visible: []config.ToolDefData{{Name: "send_voice"}}}
	result, executor := runPlanFCWithTools(t, toolSet, final)

	if len(executor.calls) != 0 {
		t.Fatalf("纯 reply 决策不应触发任何工具，实际 calls=%v", executor.calls)
	}
	if result == nil || result.Decision == nil || !result.Decision.ReplyNeeded {
		t.Fatalf("纯 reply 决策应正常回复: %+v", result)
	}
}

// ③ 过期轮次的工具结果折叠：只留开头 600 字 + 折叠标记，当前轮与短结果保持原样。
func TestFoldToolResultKeepsHeadRune(t *testing.T) {
	long := strings.Repeat("数", foldedToolHeadRune+300)
	got := foldToolResult(long)
	wantLen := foldedToolHeadRune + len([]rune(foldedToolMarker))
	if len([]rune(got)) != wantLen {
		t.Fatalf("长结果应折叠成 %d 字，实际 %d", wantLen, len([]rune(got)))
	}
	if !strings.HasSuffix(got, foldedToolMarker) {
		t.Fatalf("折叠结果应带折叠标记: %q", got)
	}

	short := strings.Repeat("短", foldedToolHeadRune)
	if foldToolResult(short) != short {
		t.Fatal("不超过上限的结果不应折叠")
	}

	already := short + foldedToolMarker
	if foldToolResult(already) != already {
		t.Fatal("已折叠的结果不应重复追加标记")
	}
}

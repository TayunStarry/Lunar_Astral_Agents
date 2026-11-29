package agentdump

// context_test.go 覆盖按智能体导出 Markdown 的关键排版约定：
//   - 多轮只列新增请求消息（避免同一份长上下文重复）；
//   - 工具结果只出现一次（下一轮同名 tool 消息不重复展开）；
//   - 内联图片经 MediaResolver 换成可访问 URL，不内联 base64。

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// TestRenderAgentContextMD 覆盖两轮调用 + 工具调用/结果 + 多模态图片。
func TestRenderAgentContextMD(t *testing.T) {
	start := time.Date(2026, 11, 14, 12, 0, 0, 0, time.Local)
	messagesRound1 := `[
		{"role":"system","content":"只写感受"},
		{"role":"user","content":[
			{"type":"text","text":"描述这张图"},
			{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}}
		]}
	]`
	messagesRound2 := `[
		{"role":"system","content":"只写感受"},
		{"role":"user","content":[
			{"type":"text","text":"描述这张图"},
			{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}}
		]},
		{"role":"assistant","content":"我先看看","tool_calls":[
			{"id":"call-1","type":"function","function":{"name":"read_image","arguments":"{\"path\":\"a.png\"}"}}
		]},
		{"role":"tool","tool_call_id":"call-1","name":"read_image","content":"图片内容：一只猫"}
	]`

	snapshot := agentbase.ContextSnapshot{
		Agent: "painter", Role: "图像绘制", Created: 2, Cap: 20,
		Calls: []agentbase.ContextCall{
			{
				Agent: "painter", Role: "图像绘制", Round: 1, StartedAt: start,
				Messages:  json.RawMessage(messagesRound1),
				Reasoning: "先看构图", Content: "我先看看",
				ToolCalls: []agentbase.ToolCall{{ID: "call-1", Type: "function",
					Function: agentbase.ToolFunction{Name: "read_image", Arguments: `{"path":"a.png"}`}}},
				ToolResults: []agentbase.ContextToolResult{{CallID: "call-1", Name: "read_image", Content: "图片内容：一只猫"}},
			},
			{
				Agent: "painter", Role: "图像绘制", Round: 2, StartedAt: start.Add(time.Second),
				Messages: json.RawMessage(messagesRound2), Content: "画好了",
			},
		},
	}

	mediaCalls := 0
	markdown := renderAgentContextMD("painter", "图像绘制", snapshot, func(mime string, data []byte) string {
		mediaCalls++
		if mime != "image/png" || len(data) == 0 {
			t.Fatalf("媒体解析参数错误: mime=%q bytes=%d", mime, len(data))
		}
		return "http://127.0.0.1:8080/file/read/logs/dump/media/abc.png"
	})

	if mediaCalls != 1 {
		t.Fatalf("同一张图应只落盘一次，实际 %d 次", mediaCalls)
	}
	if strings.Contains(markdown, "iVBORw0KGgo=") {
		t.Fatal("Markdown 不应内联 base64")
	}
	for _, want := range []string{
		"# 图像绘制（painter）· 智能体上下文",
		"## 第 1 轮",
		"## 第 2 轮",
		"![图片](http://127.0.0.1:8080/file/read/logs/dump/media/abc.png)",
		"#### 工具调用",
		"### 工具结果",
		"画好了",
	} {
		if !strings.Contains(markdown, want) {
			t.Fatalf("Markdown 缺少 %q:\n%s", want, markdown)
		}
	}
	// 思考只允许出现在 TUI 实况里：上下文导出必须完全丢弃。
	if strings.Contains(markdown, "先看构图") || strings.Contains(markdown, "#### 思考") {
		t.Fatalf("思考内容进入了上下文导出:\n%s", markdown)
	}
	// 第二轮请求是上一轮的延续：system/user 消息不应重复展开
	if got := strings.Count(markdown, "只写感受"); got != 1 {
		t.Fatalf("公共前缀被重复展开（出现 %d 次）:\n%s", got, markdown)
	}
	// 工具结果已在第 1 轮作为独立小节出现，第 2 轮的 tool 消息不重复展开
	if got := strings.Count(markdown, "图片内容：一只猫"); got != 1 {
		t.Fatalf("工具结果重复渲染（出现 %d 次）:\n%s", got, markdown)
	}
}

// TestExportAgentContextMDWithoutRecords 覆盖"还没跑过该智能体"的业务失败。
func TestExportAgentContextMDWithoutRecords(t *testing.T) {
	if _, _, err := ExportAgentContextMD("memory_fuser", nil); err == nil {
		t.Fatal("没有调用记录时应返回可读错误，而不是空文件")
	}
	if _, _, err := ExportAgentContextMD("", nil); err == nil {
		t.Fatal("缺少智能体标识时应返回错误")
	}
}

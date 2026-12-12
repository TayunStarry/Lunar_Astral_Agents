package persona

// dialogue_tools_test.go 钉住人格工具的输入输出契约：论坛、联网、主动推送。

import (
	"context"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/agents/Dialogue"
	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
	"LunarSubsystem/LunarHarness/protocol/toolreg"
)

// TestForumReturnsToolResult 论坛能力是同步工具调用：直接返回结果文本，不登记生活事件。
func TestForumReturnsToolResult(t *testing.T) {
	called := false
	previous := Dialogue.ForumRound
	Dialogue.ForumRound = func(instruction string, _ []string) (string, error) {
		called = true
		if strings.TrimSpace(instruction) == "" {
			t.Fatal("instruction 应原样传给论坛能力")
		}
		return Dialogue.ForumFixedReply, nil
	}
	t.Cleanup(func() { Dialogue.ForumRound = previous })

	result := decodeExploreResult(t, Dialogue.ExecuteForum(map[string]any{
		"type":        "forum",
		"instruction": "想看看大家在聊什么",
		"handle":      []any{},
		"details":     false,
	}))
	if result.Error != "" {
		t.Fatalf("互助论坛不应报错: %s", result.Error)
	}
	if !called {
		t.Fatal("互助论坛应直接调用论坛能力")
	}
	if result.Result != Dialogue.ForumFixedReply {
		t.Fatalf("互助论坛应返回能力结果 %q，实际 %q", Dialogue.ForumFixedReply, result.Result)
	}
}

// TestForumRejectsWatchBranch 观影没有工具分支，forum 只接受论坛本身。
func TestForumRejectsWatchBranch(t *testing.T) {
	result := decodeExploreResult(t, Dialogue.ExecuteForum(map[string]any{
		"type":        "bilibili_viewer",
		"instruction": "想看点猫咪视频",
		"handle":      []any{},
		"details":     false,
	}))
	if !strings.Contains(result.Error, "type 只能取") {
		t.Fatalf("观影分支应被拒绝并给出可选分类，实际 %q", result.Error)
	}
}

// TestWebRejectsUnknownType 未知分支要给出唯一可选分支。
func TestWebRejectsUnknownType(t *testing.T) {
	result := decodeExploreResult(t, Dialogue.ExecuteWeb(map[string]any{
		"type":        "unknown",
		"instruction": "随便看看",
		"handle":      []any{},
	}))
	if !strings.Contains(result.Error, "search") {
		t.Fatalf("未知分支应给出可选分类，实际 %q", result.Error)
	}
}

// TestWebRejectsMalformedInput 非规范输入必须直接返回格式错误。
func TestWebRejectsMalformedInput(t *testing.T) {
	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"未知字段", map[string]any{"tool": "search", "instruction": "x"}, "不支持的字段"},
		{"type 类型错误", map[string]any{"type": 1, "instruction": "x"}, "type 必须是字符串"},
		{"handle 类型错误", map[string]any{"type": "search", "instruction": "x", "handle": "x"}, "handle 必须是字符串数组"},
		{"details 类型错误", map[string]any{"type": "search", "instruction": "x", "details": "maybe"}, "details 必须是布尔值"},
		{"缺 instruction", map[string]any{"type": "search", "handle": []any{}}, "instruction 不能为空"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := decodeExploreResult(t, Dialogue.ExecuteWeb(tc.args))
			if !strings.Contains(result.Error, tc.want) {
				t.Fatalf("错误应包含 %q，实际 %q", tc.want, result.Error)
			}
			if result.Result != "" {
				t.Fatalf("格式错误时 result 必须为空，实际 %q", result.Result)
			}
			if result.Handle == nil || len(result.Handle) != 0 {
				t.Fatalf("格式错误时 handle 必须为空数组，实际 %#v", result.Handle)
			}
		})
	}
}

// TestWatchToolIsAvailable 观影是月华的主动工具：对方在聊天里点名后由她自己在回合里受理。
func TestWatchToolIsAvailable(t *testing.T) {
	names := make([]string, 0, 8)
	hasWatch := false
	for _, schema := range toolreg.Schemas(Dialogue.AgentID) {
		names = append(names, schema.Name)
		if schema.Name == "watch" {
			hasWatch = true
		}
	}
	if !hasWatch {
		t.Fatalf("月华应持有 watch 工具: %v", names)
	}

	previous := Dialogue.WatchRound
	Dialogue.WatchRound = func(_ context.Context, instruction string) (string, error) {
		if instruction != "看段深海纪录片" {
			t.Fatalf("观影指令应原样交给执行入口，实际 %q", instruction)
		}
		return "我看了《深海》，句柄 @V.007", nil
	}
	t.Cleanup(func() { Dialogue.WatchRound = previous })

	result := decodeExploreResult(t, Dialogue.ExecuteWatch(context.Background(), map[string]any{
		"type":        "watch",
		"instruction": "看段深海纪录片",
		"handle":      []any{},
	}))
	if strings.TrimSpace(result.Result) != "我看了《深海》，句柄 @V.007" {
		t.Fatalf("观影结果应回填给模型，实际 %q（错误 %q）", result.Result, result.Error)
	}
}

// TestPushMessageCallsHostOutlet 主动推送走宿主出口，正文原样传入。
func TestPushMessageCallsHostOutlet(t *testing.T) {
	var pushed string
	previous := Dialogue.PushMessage
	Dialogue.PushMessage = func(text string) error {
		pushed = text
		return nil
	}
	t.Cleanup(func() { Dialogue.PushMessage = previous })

	result := decodeExploreResult(t, Dialogue.ExecutePushMessage(map[string]any{
		"type":        "message",
		"instruction": "记得十分钟后关火",
		"handle":      []any{},
	}))
	if result.Error != "" {
		t.Fatalf("推送不应报错: %s", result.Error)
	}
	if pushed != "记得十分钟后关火" {
		t.Fatalf("正文应原样交给宿主出口，实际 %q", pushed)
	}
}

// decodeExploreResult 解析统一输出原语（本文件的别名）。
func decodeExploreResult(t *testing.T, result Dialogue.ToolResult) agentdispatch.Result {
	t.Helper()
	return decodeToolOutput(t, result)
}

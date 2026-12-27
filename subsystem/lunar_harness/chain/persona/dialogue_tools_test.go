package persona

// dialogue_tools_test.go 钉住人格工具的输入输出契约：联网、观影、主动推送。

import (
	"context"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/agents/Dialogue"
	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
	"LunarSubsystem/LunarHarness/protocol/toolreg"
)

// TestWebIgnoresTypeForSingleTool 非分支工具不依赖 type，传入多余 type 也不改变行为。
func TestWebIgnoresTypeForSingleTool(t *testing.T) {
	previous := Dialogue.WebSearch
	Dialogue.WebSearch = func(string) (string, error) { return "摘要", nil }
	t.Cleanup(func() { Dialogue.WebSearch = previous })
	result := decodeExploreResult(t, Dialogue.ExecuteWeb(map[string]any{
		"type":        "unknown",
		"instruction": "随便看看",
		"handle":      []any{},
	}))
	if result.Error != "" || result.Result != "摘要" {
		t.Fatalf("非分支工具不应校验 type，实际 %+v", result)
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

	previousRound := Dialogue.WatchRound
	previousHandle := Dialogue.WatchHandle
	Dialogue.WatchRound = func(_ context.Context, instruction string) (string, error) {
		if instruction != "看段深海纪录片" {
			t.Fatalf("观影指令应原样交给执行入口，实际 %q", instruction)
		}
		return "我看了《深海》，句柄 @V.007", nil
	}
	Dialogue.WatchHandle = func(_ context.Context, handle string) (string, error) {
		t.Fatalf("未传句柄时不应走进句柄观看分支: %q", handle)
		return "", nil
	}
	t.Cleanup(func() {
		Dialogue.WatchRound = previousRound
		Dialogue.WatchHandle = previousHandle
	})

	result := decodeExploreResult(t, Dialogue.ExecuteWatch(context.Background(), map[string]any{
		"instruction": "看段深海纪录片",
		"handle":      []any{},
	}))
	if strings.TrimSpace(result.Result) != "我看了《深海》，句柄 @V.007" {
		t.Fatalf("观影结果应回填给模型，实际 %q（错误 %q）", result.Result, result.Error)
	}
}

// TestWatchHandleReusesExistingHandle 传已有视频句柄时必须直接取句柄观看结果，不再搜索 B 站。
func TestWatchHandleReusesExistingHandle(t *testing.T) {
	previousRound := Dialogue.WatchRound
	previousHandle := Dialogue.WatchHandle
	Dialogue.WatchRound = func(_ context.Context, _ string) (string, error) {
		t.Fatal("已有句柄不应再走搜索观影分支")
		return "", nil
	}
	Dialogue.WatchHandle = func(_ context.Context, handle string) (string, error) {
		if handle != "@V.185" {
			t.Fatalf("应把句柄交给观看入口，实际 %q", handle)
		}
		return "我看了《铁：我们细胞里的远祖残躯》\n句柄：@V.185", nil
	}
	t.Cleanup(func() {
		Dialogue.WatchRound = previousRound
		Dialogue.WatchHandle = previousHandle
	})

	result := decodeExploreResult(t, Dialogue.ExecuteWatch(context.Background(), map[string]any{
		"type":        "watch",
		"instruction": "看爸爸新发的这个视频",
		"handle":      []any{"@V.185"},
	}))
	if strings.TrimSpace(result.Error) != "" {
		t.Fatalf("已有句柄应直接成功，实际错误 %q", result.Error)
	}
	if !strings.Contains(result.Result, "@V.185") || !strings.Contains(result.Result, "铁：我们细胞里的远祖残躯") {
		t.Fatalf("应回填已有视频描述，实际 %q", result.Result)
	}
}

// decodeExploreResult 解析统一输出原语（本文件的别名）。
func decodeExploreResult(t *testing.T, result Dialogue.ToolResult) agentdispatch.Result {
	t.Helper()
	return decodeToolOutput(t, result)
}

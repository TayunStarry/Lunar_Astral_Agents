package persona

// wish_manager_tool_test.go 愿望管理工具的注册、输入校验与提示词一致性验收。

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/agents/Dialogue"
	"LunarSubsystem/LunarHarness/engine/wishchain"
	"LunarSubsystem/LunarHarness/internal/testenv"
	"LunarSubsystem/LunarHarness/prompts"
	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
)

// decodeToolResult 解析工具统一输出原语。
func decodeToolResult(t *testing.T, result ToolResult) agentdispatch.Result {
	t.Helper()
	var decoded agentdispatch.Result
	if err := json.Unmarshal([]byte(result.Text), &decoded); err != nil {
		t.Fatalf("工具输出不是统一原语: %v（%q）", err, result.Text)
	}
	return decoded
}

// TestWishManagerRequiresInstruction 缺失 instruction 必须返回标准错误。
func TestWishManagerRequiresInstruction(t *testing.T) {
	decoded := decodeToolResult(t, Dialogue.ExecuteWish(map[string]any{
		"type": "write_wish", "handle": []any{}, "details": false,
	}))
	if !strings.Contains(decoded.Error, "instruction 不能为空") {
		t.Fatalf("缺失 instruction 应报错: %+v", decoded)
	}
	decoded = decodeToolResult(t, Dialogue.ExecuteWish(map[string]any{
		"type": "write_wish", "instruction": "   ", "handle": []any{}, "details": false,
	}))
	if !strings.Contains(decoded.Error, "instruction 不能为空") {
		t.Fatalf("空白 instruction 应报错: %+v", decoded)
	}
}

// TestWishManagerRejectsUnknownType 对话侧只提供 write_wish / wish_complete；
// 新增、改写、删除、调整优先级与查询都由 write_wish 自然语言承载。
func TestWishManagerRejectsUnknownType(t *testing.T) {
	for _, kind := range []string{"bad", "add", "update", "delete", "priority", "query"} {
		decoded := decodeToolResult(t, Dialogue.ExecuteWish(map[string]any{
			"type": kind, "instruction": "x", "handle": []any{}, "details": false,
		}))
		if !strings.Contains(decoded.Error, "type 只能取") {
			t.Fatalf("type %s 应被拒绝: %+v", kind, decoded)
		}
	}
}

// TestWishManagerDetails 聚合工具的 details 只读返回各机能描述。
func TestWishManagerDetails(t *testing.T) {
	cases := map[string]string{
		"write_wish":    "用自然语言描述你的愿望或什么时候想去做什么事",
		"wish_complete": "用自然语言描述你的什么愿望已达成",
	}
	for kind, want := range cases {
		decoded := decodeToolResult(t, Dialogue.ExecuteWish(map[string]any{
			"type": kind, "instruction": "x", "handle": []any{}, "details": true,
		}))
		if decoded.Error != "" || !strings.Contains(decoded.Result, want) {
			t.Fatalf("details 查询 %s 失败: %+v", kind, decoded)
		}
	}
}

// TestDialogueCatalogSplitsCapabilities 一个能力一个工具，不暴露聚合工具。
func TestDialogueCatalogSplitsCapabilities(t *testing.T) {
	catalog := ToolCatalog()
	var tools []string
	for _, agent := range catalog {
		if agent.ID != "dialogue" {
			continue
		}
		for _, tool := range agent.Tools {
			tools = append(tools, tool.Name)
		}
	}
	names := map[string]bool{}
	for _, name := range tools {
		names[name] = true
	}
	for _, want := range []string{
		Dialogue.ToolFetchResources, Dialogue.ToolPaint, Dialogue.ToolSing,
		Dialogue.ToolScreenshot, Dialogue.ToolPerform, Dialogue.ToolForum,
		Dialogue.ToolWeb, Dialogue.ToolWish,
		Dialogue.ToolDiary,
	} {
		if !names[want] {
			t.Fatalf("对话者工具目录缺少 %s: %v", want, tools)
		}
	}
	for _, legacy := range []string{"creative_work", "life_planning", "network_explore"} {
		if names[legacy] {
			t.Fatalf("旧聚合工具 %s 应已拆分: %v", legacy, tools)
		}
	}
}

// TestDialoguePromptUsesCapabilityTools 提示词按能力描述工具，不提及聚合工具。
func TestDialoguePromptUsesCapabilityTools(t *testing.T) {
	raw, err := prompts.Read("lunarRole.md")
	if err != nil {
		t.Fatalf("读取对话者提示词失败: %v", err)
	}
	prompt := string(raw)
	for _, tool := range []string{
		"`paint`", "`sing`", "`screenshot`", "`perform`", "`forum`",
		"`web`", "`wish`", "`diary`", "`watch`",
	} {
		if !strings.Contains(prompt, tool) {
			t.Fatalf("提示词缺少工具 %s", tool)
		}
	}
	if strings.Contains(prompt, "push_message") {
		t.Fatalf("主动推送不应再作为工具出现在人格提示词中")
	}
	for _, description := range []string{
		"用自然语言描述你的愿望或什么时候想去做什么事",
		"用自然语言描述你的什么愿望已达成",
	} {
		if !strings.Contains(prompt, description) {
			t.Fatalf("提示词缺少愿望机能描述 %q", description)
		}
	}
	// 观影是月华的主动工具：对方只在聊天里点名，由她自己在回合里受理。
	if !strings.Contains(prompt, "观影：`watch`") {
		t.Fatal("提示词缺少观影工具的分流说明")
	}
	for _, banned := range []string{"`creative_work`", "`life_planning`", "`network_explore`", "`story`", "`files`"} {
		if strings.Contains(prompt, banned) {
			t.Fatalf("提示词仍残留旧入口 %s", banned)
		}
	}
}

// TestRuntimeMessageCarriesWishList 运行时消息必须始终展示完整愿望清单。
func TestRuntimeMessageCarriesWishList(t *testing.T) {
	message := buildRuntimeGlobalMessage(PersonaLunar)
	text, _ := message.Content.(string)
	if !strings.Contains(text, "## 愿望清单") {
		t.Fatalf("运行时消息缺少愿望清单：%s", text)
	}
	for _, banned := range []string{"未来一小时计划", "计划表"} {
		if strings.Contains(text, banned) {
			t.Fatalf("运行时消息仍注入旧计划语义 %q：%s", banned, text)
		}
	}
}

// TestRuntimeMessageCarriesObsession 逾期愿望在运行时消息里整合为唯一执念。
func TestRuntimeMessageCarriesObsession(t *testing.T) {
	testenv.Isolate(t)
	wishchain.Reset()
	t.Cleanup(wishchain.Reset)
	past := time.Now().Add(-wishchain.GraceDuration - time.Hour).Format("2006-01-02 15:04:05")
	if _, err := wishchain.Add("看《流浪地球》", past, wishchain.AutoPriority); err != nil {
		t.Fatal(err)
	}
	message := buildRuntimeGlobalMessage(PersonaCrystal)
	text, _ := message.Content.(string)
	if !strings.Contains(text, "已逾期") {
		t.Fatalf("运行时愿望清单应标记已逾期：%s", text)
	}
	if !strings.Contains(text, "- 琉璃的心情") {
		t.Fatalf("运行时消息应按当前人格取心情：%s", text)
	}
	if !strings.Contains(text, "## 执念") || !strings.Contains(text, "请寻找办法完成已失约的") || !strings.Contains(text, "看《流浪地球》") {
		t.Fatalf("运行时消息缺少执念提示：%s", text)
	}
}

// TestCapabilityToolsDetailsOnly details=true 只返回职能描述，不调用子智能体。
func TestCapabilityToolsDetailsOnly(t *testing.T) {
	cases := []struct {
		name string
		run  func(map[string]any) Dialogue.ToolResult
		tool string
		want string
	}{
		{"paint", Dialogue.ExecutePaint, "paint", "绘画"},
		{"sing", Dialogue.ExecuteSing, "sing", "音乐"},
		{"screenshot", Dialogue.ExecuteScreenshot, "screenshot", "截图"},
		{"perform", Dialogue.ExecutePerform, "perform", "分镜"},
		{"forum", Dialogue.ExecuteForum, "forum", "论坛"},
		{"web", Dialogue.ExecuteWeb, "search", "检索"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			decoded := decodeToolResult(t, tc.run(map[string]any{
				"type": tc.tool, "handle": []any{}, "details": true,
			}))
			if decoded.Error != "" || !strings.Contains(decoded.Result, tc.want) {
				t.Fatalf("details 查询应返回职能描述: %+v", decoded)
			}
		})
	}
}

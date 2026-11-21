package decision

import (
	"strings"
	"testing"

	"YaraFlow/internal/config"
)

// 提示词必须把"要动手就真调用"写成硬要求，且不允许编造工具结果。
// 这两句是自检清单：弱模型最容易犯的就是
// "我在正文里说已经做了，但一个 tool_call 都没有"。
func TestPlanFCToolPromptHasSelfCheck(t *testing.T) {
	cfg := makeDMTestConfig(120)
	oldApp := config.AppConfig
	config.AppConfig = *cfg
	t.Cleanup(func() { config.AppConfig = oldApp })

	dm := NewDecisionMaker(cfg, nil)
	visible := []config.ToolDefData{
		{Name: "send_voice", Description: "合成语音", Visibility: "visible"},
		{Name: "do_task", Description: "动作域入口", Visibility: "visible"},
	}
	prompt := dm.buildDecisionUserFCFor("", ToolSet{Visible: visible, All: visible}, "")

	for _, want := range []string{
		"动手自检",
		"必须真的发起工具调用",
		"不要编造结果",
		"原生 tool call",
		"等于没做",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("规划器提示词缺少 %q\n实际：%s", want, prompt)
		}
	}

	// 兜底路径不对外宣传：不能出现"写 JSON 动作"的引导。
	for _, banned := range []string{"JSON 动作", `"kind":"<真实工具名>"`, `"parameters"`} {
		if strings.Contains(prompt, banned) {
			t.Errorf("规划器提示词不应宣传 JSON 动作兜底，出现 %q\n实际：%s", banned, prompt)
		}
	}

	// 提示词里不要塞具体台词当示例（用户明确否掉了这种 few-shot）。
	for _, unwanted := range []string{"用日语说句晚安", `{"language":"ja"}`, "好呀"} {
		if strings.Contains(prompt, unwanted) {
			t.Errorf("提示词不应包含具体台词示例 %q\n实际：%s", unwanted, prompt)
		}
	}
}

// 零 tool_call 的追问要给出原生调用形态，而不是只喊"请调用工具"。
func TestZeroToolCallHintNamesNativeShape(t *testing.T) {
	withTool := buildZeroToolCallHint("send_voice", true)
	if !strings.Contains(withTool, "send_voice") {
		t.Fatalf("追问应点名工具，实际：%s", withTool)
	}
	if !strings.Contains(withTool, "tool_calls") || !strings.Contains(withTool, "function.name") {
		t.Fatalf("追问应说明原生 tool_calls 形态，实际：%s", withTool)
	}
	if !strings.Contains(withTool, "needs_action 改成 false") {
		t.Fatalf("追问必须保留「确实不需要动手」的出口，实际：%s", withTool)
	}

	withoutTool := buildZeroToolCallHint("", true)
	if !strings.Contains(withoutTool, "needs_action") || strings.Contains(withoutTool, "function.name") {
		t.Fatalf("无明确工具时不应硬塞具体函数示例，实际：%s", withoutTool)
	}
}

// 新增示例文案不能污染解析路径：裸 JSON 仍按契约解析，
// kind 写工具名仍交给既有的"未知 kind → 隐式工具调用"兜底。
func TestPromptExamplesDoNotBreakActionParsing(t *testing.T) {
	actions, _, _, _, replyNeeded, _ := parseFinalAction(`{"kind":"reply","reason":"接话","needs_action":false,"unknown_words":[],"quote":false,"target_message_id":""}`)
	if !replyNeeded || len(actions) != 1 || actions[0] != "reply" {
		t.Fatalf("reply 决策解析异常：actions=%v replyNeeded=%v", actions, replyNeeded)
	}

	content := `{"kind":"send_voice","parameters":{"language":"ja"}}`
	if !finalActionUnknown(content) {
		t.Fatal("kind 写工具名应判为未知 kind，交给隐式兜底")
	}
	if got := explicitToolCallIntent(content, ToolSet{Visible: []config.ToolDefData{{Name: "send_voice"}}}); got != "send_voice" {
		t.Fatalf("协议漂移应仍能识别成 send_voice，实际 %q", got)
	}
}

package persona

// life_event_decision.go 生活事件决策卡与 life_choose_action 动态工具的接入。
//
// 生活事件行动者回合会收到一张私有的情境决策卡；本文件只在该回合把
// life_choose_action 暴露给模型，由模型按自身意愿选择 option_id，引擎校验后
// 结算类型化效果、推进事件节点并写入公开的行动结果气泡。
// 若模型最终没有调用工具，则按回复文本兜底选择，保证事件不会卡住。

import (
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/chain/life"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// lifeDecisionFromMessages 从本回合消息中找出生活事件未决决策 ID。
func lifeDecisionFromMessages(messages []PostMessage) string {
	for i := len(messages) - 1; i >= 0; i-- {
		message := messages[i]
		if message.Source == lifeEventSource && message.DecisionID != "" {
			return message.DecisionID
		}
	}
	return ""
}

// beginLifeDecision 为本回合绑定生活事件决策；非决策回合清空绑定。
func (role *DialogueRole) beginLifeDecision(decisionID string) {
	role.LifeDecisionID = ""
	role.LifeOptionIDs = nil
	decisionID = strings.TrimSpace(decisionID)
	if decisionID == "" {
		return
	}
	options := life.DecisionOptionIDs(decisionID)
	if len(options) == 0 {
		logger.Warn(lunarCoreModule, "[生活事件] 决策 %s 已不存在或没有可选行动，本回合不暴露决策工具", decisionID)
		return
	}
	role.LifeDecisionID = decisionID
	role.LifeOptionIDs = options
}

// clearLifeDecision 清除本回合的决策绑定。
func (role *DialogueRole) clearLifeDecision() {
	role.LifeDecisionID = ""
	role.LifeOptionIDs = nil
}

// lifeChooseActionToolCall 构造生活事件决策的动态工具声明。
func lifeChooseActionToolCall(optionIDs []string) ToolCall {
	optionIDProperty := map[string]any{
		"type":        "string",
		"description": "从决策卡「可行行动」中选择的 option_id，必须原样使用方括号里的选项 ID",
	}
	if len(optionIDs) > 0 {
		optionIDProperty["enum"] = append([]string(nil), optionIDs...)
	}
	return ToolCall{
		Type: "function",
		Function: ToolDefinition{
			Name: life.DecisionToolName,
			Description: "收到生活事件决策卡时，必须调用本工具选择你决定采取的一项可行行动。" +
				"只能传入决策卡列出的 option_id；工具会立刻结算行动后果并推进现场。选完后再用自己平时的口吻自然说话或行动。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"option_id": optionIDProperty,
					"reason": map[string]any{
						"type":        "string",
						"description": "可选：一句话说明你为什么这样选（仅作内部记录，不会展示给用户）",
					},
				},
				"required":             []string{"option_id"},
				"additionalProperties": false,
			},
		},
	}
}

// executeLifeDecisionTool 处理 life_choose_action：校验、落账、推进事件并生成行动结果气泡。
//
// 无效选择（缺失参数、非行动者、不可用 option_id）不作为致命错误中止回合：
// 以工具回执说明原因，让模型在同一回合内重新调用正确的选项。
func (role *DialogueRole) executeLifeDecisionTool(call agentbase.ToolCall) (string, bool, error) {
	if role.LifeDecisionID == "" {
		content := "当前没有待决定的生活事件行动，不需要调用 life_choose_action；请直接回应当前对话。"
		role.Messages = append(role.Messages, PostMessage{Role: RoleTool, Content: content, ToolCallID: call.ID})
		return content, false, nil
	}
	args, err := agentbase.ParseToolArgs(call.Function.Arguments)
	if err != nil {
		content := "life_choose_action 的参数无法解析：请重新调用本工具，并传入 JSON 参数 {\"option_id\":\"决策卡上的选项 ID\"}。"
		role.Messages = append(role.Messages, PostMessage{Role: RoleTool, Content: content, ToolCallID: call.ID})
		return content, false, nil
	}
	optionID := strings.TrimSpace(fmt.Sprint(args["option_id"]))
	if optionID == "" || optionID == "<nil>" {
		content := "life_choose_action 缺少 option_id：请从决策卡列出的可行行动中选择一个方括号里的选项 ID，并重新调用本工具。"
		role.Messages = append(role.Messages, PostMessage{Role: RoleTool, Content: content, ToolCallID: call.ID})
		return content, false, nil
	}
	res, err := life.ResolveDecision(role.LifeDecisionID, role.Persona, optionID)
	if err != nil {
		content := fmt.Sprintf("这次选择没有被接受：%v。请查看决策卡列出的可行行动，换一个有效的 option_id 重新调用 life_choose_action。", err)
		logger.Warn(lunarCoreModule, "[生活事件] %s 的生活行动选择未通过: %v", personaSpeaker(role.Persona), err)
		role.Messages = append(role.Messages, PostMessage{Role: RoleTool, Content: content, ToolCallID: call.ID})
		return content, false, nil
	}
	role.LifeDecisionID = ""
	role.LifeOptionIDs = nil
	if strings.TrimSpace(res.Bubble) != "" {
		pushLifeEventBubble(res.Bubble)
	}
	role.Messages = append(role.Messages, PostMessage{Role: RoleTool, Content: res.ToolResult, ToolCallID: call.ID})
	return res.ToolResult, false, nil
}

// resolvePendingLifeDecision 在模型结束本回合但仍未调用决策工具时兜底落账。
//
// 若本回合模型调用失败或没有产出任何回复，则不做兜底选择，而是释放派发标记，
// 让未决决策在之后的空闲 Tick 原样重发，避免在模型不可用时误替人格做决定。
func (role *DialogueRole) resolvePendingLifeDecision(persona, replyText, failure string) {
	decisionID := role.LifeDecisionID
	if decisionID == "" {
		return
	}
	if strings.TrimSpace(replyText) == "" || strings.TrimSpace(failure) != "" {
		life.ReleaseDecisionDispatch(decisionID)
		role.clearLifeDecision()
		logger.Warn(lunarCoreModule, "[生活事件] %s 的本回合没有可用回复，未决决策 %s 留待下次重发", personaSpeaker(persona), decisionID)
		return
	}
	res, err := life.ResolveDecisionFallback(decisionID, persona, replyText)
	role.clearLifeDecision()
	if err != nil {
		life.ReleaseDecisionDispatch(decisionID)
		logger.Warn(lunarCoreModule, "[生活事件] %s 的生活行动兜底落账失败: %v", personaSpeaker(persona), err)
		return
	}
	if strings.TrimSpace(res.Bubble) != "" {
		pushLifeEventBubble(res.Bubble)
	}
	logger.Info(lunarCoreModule, "[生活事件] %s 未调用决策工具，已按回复兜底选择「%s」", personaSpeaker(persona), res.OptionLabel)
}

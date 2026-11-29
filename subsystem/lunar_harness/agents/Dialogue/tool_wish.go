package Dialogue

// tool_wish.go 愿望工具执行器：记录 / 改写 / 删除 / 标记完成。
//
// 愿望与心情、好感共享同一份数据，由愿望管理智能体维护；本工具只做分派。

import (
	"context"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/agents/WishManager"
	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
)

const (
	// wishTimeout 愿望管理调用超时
	wishTimeout = 5 * time.Minute
)

// wishTypeOrder 愿望工具 type 的固定顺序。
var wishTypeOrder = []string{wishTypeWrite, wishTypeComplete}

// wishScopes 各分支的职能描述（details=true 专用）。
var wishScopes = map[string]string{
	wishTypeWrite:    "用自然语言描述你的愿望或什么时候想去做什么事。",
	wishTypeComplete: "用自然语言描述你的什么愿望已达成。",
}

// wishDirectives 分支 → 交给愿望管理智能体的操作提示。
var wishDirectives = map[string]string{
	wishTypeWrite:    "【本轮操作类型】记录愿望：按自然语言自行判断是新增、改写、删除还是调整优先级。",
	wishTypeComplete: "【本轮操作类型】愿望达成：把对应愿望标记为完成。",
}

// ExecuteWish 执行一次愿望工具调用。
func ExecuteWish(args map[string]any) (result ToolResult) {
	defer func() {
		if recovered := recover(); recovered != nil {
			result = toolJSON(agentdispatch.Failure("愿望管理执行异常："+toText(recovered), nil))
		}
	}()
	call, errText := parseToolCall(args)
	if errText != "" {
		return toolJSON(agentdispatch.Failure(errText, nil))
	}
	kind := strings.ToLower(call.Type)
	scope, ok := wishScopes[kind]
	if !ok {
		return toolJSON(agentdispatch.Failure("type 只能取 "+strings.Join(wishTypeOrder, " / "), nil))
	}
	if call.Details {
		return toolJSON(agentdispatch.Success(scope, nil))
	}
	if call.Instruction == "" {
		return toolJSON(agentdispatch.Failure("instruction 不能为空，请用自然语言描述你的愿望", nil))
	}

	ctx, cancel := context.WithTimeout(context.Background(), wishTimeout)
	defer cancel()
	outcome, err := WishManager.Execute(ctx, wishDirectives[kind]+"\n"+call.Instruction)
	if err != nil {
		return toolJSON(agentdispatch.PartialFailure("愿望管理失败："+err.Error(), strings.TrimSpace(outcome.Summary), outcome.Handles))
	}
	// 容量满时不替对话者做取舍：把完整列表回填给模型，由它向对话者确认。
	if outcome.NeedConfirm {
		summary := strings.TrimSpace(outcome.Summary)
		if list, ok := outcome.Detail["wishes"].([]string); ok && len(list) > 0 {
			summary += "\n当前愿望：\n" + strings.Join(list, "\n")
		}
		return toolJSON(agentdispatch.Success(summary, outcome.Handles))
	}
	if !outcome.OK {
		summary := strings.TrimSpace(outcome.Summary)
		if summary == "" {
			summary = "愿望管理未成功"
		}
		return toolJSON(agentdispatch.PartialFailure(summary, "", outcome.Handles))
	}
	summary := strings.TrimSpace(outcome.Summary)
	if summary == "" {
		summary = "愿望管理已完成"
	}
	return toolJSON(agentdispatch.Success(summary, outcome.Handles))
}

// toText 把 recover 到的任意值转成可读文本。
func toText(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	if err, ok := value.(error); ok {
		return err.Error()
	}
	return "未知错误"
}

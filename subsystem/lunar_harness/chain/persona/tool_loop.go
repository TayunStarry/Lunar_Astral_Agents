package persona

import (
	"context"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/agents/Dialogue"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// runToolLoop 执行一次应答周期。
//
// 轮次编排、轮次上限、输出循环回调与故障上报由对话者智能体（agents/Dialogue）负责；
// 本文件只保留对话者特有的每轮上下文重组与收尾回调。
func (role *DialogueRole) runToolLoop(cache *ChatCache) {
	Dialogue.RunToolLoop(context.Background(), Dialogue.LoopHook{
		Agent:              role.AgentID,
		Role:               role.RoleTag,
		MaxRounds:          maxToolRounds + 1, // 5 轮工具执行 + 1 轮收尾；轮次上限判定统一在 RunToolLoop
		MaxToolRounds:      maxToolRounds,
		MaxToolResultRunes: -1, // 原手写循环对工具结果不做截断
		Call: func(ctx context.Context, round int) (agentbase.Reply, error) {
			return role.roundReply(ctx, round, cache)
		},
		OnToolRoundsExhausted: func(ctx context.Context, round int, reply agentbase.Reply) (agentbase.Reply, error) {
			role.exhaustToolRounds(reply)
			return role.finalizeReply(), nil
		},
		Execute: func(ctx context.Context, call agentbase.ToolCall) (string, bool, error) {
			return role.executeToolCall(call)
		},
		OnLoop: func(_ int, loopErr error) {
			role.fail(loopErr)
		},
		OnFailure: func(err error) {
			role.fail(err)
		},
	})
}

// exhaustToolRounds 工具轮次用尽：说明上限、回填未执行原因，实际计数与判定在 RunToolLoop。
func (role *DialogueRole) exhaustToolRounds(reply agentbase.Reply) {
	logger.Warn(lunarCoreModule, "["+Dialogue.Role+"] 工具调用轮次达到上限（%d），停止继续调用", maxToolRounds)
	role.speakAssistantText(strings.TrimSpace(reply.Text))
	calls := make([]ToolCallItem, 0, len(reply.ToolCalls))
	for _, call := range reply.ToolCalls {
		calls = append(calls, ToolCallItem{
			ID:       call.ID,
			Type:     call.Type,
			Function: ToolCallFunction{Name: call.Function.Name, Arguments: call.Function.Arguments},
		})
	}
	role.rejectToolCalls(calls)
}

// roundReply 单轮模型调用：请求模型、处理工具调用，返回基座回复。
func (role *DialogueRole) roundReply(ctx context.Context, round int, cache *ChatCache) (agentbase.Reply, error) {
	if err := ctx.Err(); err != nil {
		return agentbase.Reply{}, err
	}
	role.prepareRoundContext()
	response, err := dialogueModelRun(role.ModelBuilder, role.personaTools())
	if err != nil {
		return agentbase.Reply{}, fmt.Errorf("模型调用失败（第 %d 轮）: %w", round, err)
	}
	if len(response.Body.Error) > 0 && strings.TrimSpace(string(response.Body.Error)) != "null" {
		return agentbase.Reply{}, fmt.Errorf("模型服务错误（第 %d 轮）: %s", round, string(response.Body.Error))
	}
	if len(response.Body.Choices) == 0 {
		return agentbase.Reply{}, fmt.Errorf("模型响应缺少 choices（第 %d 轮）", round)
	}

	analyzeModelResponse(response.Body, cache)
	message := response.Body.Choices[0].Message
	// 兜底再剥一次思考区：任何上游把 `<think>` 留在正文里，都不能顺着工具轮次的
	// 正文推送进前端（思考只允许留在引擎内部与 TUI 实况）。
	_, contentWithoutThinking := extractThinkingBlocks(message.Content)
	content := strings.TrimSpace(contentWithoutThinking)
	calls := cache.ToolCalls
	cache.ToolCalls = nil
	assistantWritten := false

	if len(calls) > 0 {
		role.writeContext(role.replyMessage(message))
		assistantWritten = true
		if hasExecutableTool(calls) {
			// 模型一边说话一边调用工具：这段正文是模型真实产出的对话，按正常消息推送并合成语音（不并入终稿，也不当快速应答）。
			role.speakAssistantText(content)
			return replyWithCalls(message, calls), nil
		}
		// 全部工具名都不存在：与原实现一致，回填「未找到工具包」后按无工具调用处理。
		role.appendMissingToolResults(calls)
	}

	if !assistantWritten {
		role.writeContext(role.replyMessage(message))
	}
	notifyAgentSuccess()
	stateMu.Lock()
	finalResponse = content
	stateMu.Unlock()
	return replyWithoutCalls(message), nil
}

// prepareRoundContext 重建本轮上下文：本回合缓冲 + 推理期间新到的未读消息。
func (role *DialogueRole) prepareRoundContext() {
	unreadMu.Lock()
	pending := append([]PostMessage(nil), turnContext...)
	pending = append(pending, unreadContext...)
	turnContext = nil
	unreadContext = make([]PostMessage, 0)
	unreadMu.Unlock()
	// 转换是幂等的：本回合消息在 pullContext 已转换过一次，这里再走一遍兜住
	// 「转换期间新到队」的迟到消息，保证任何资源进模型上下文前都已被句柄化。
	for _, message := range ResourcesConversionHandle(pending) {
		role.writeContext(message)
	}
	role.formatHistoricalMessages()
	if role.AppendOnly {
		// 纯追加模型：运行时消息（含对话者记忆索引）已在回合开始时写进历史，
		// 不能再插到中间。
		role.RuntimeMessages = nil
		return
	}
	if len(role.RuntimeMessages) == 0 {
		// 直接进入工具循环（测试或旁路调用）时补一份本轮运行时快照；
		// 正常回合已在回合开始时生成，这里复用它，不重算时间。
		role.RuntimeMessages = []PostMessage{buildRuntimeGlobalMessage(role.Persona)}
	}
}

// personaTools 组装本轮暴露给模型的工具：人格决定清单，执行器共用同一个注册表；
// 生活事件行动者回合额外动态暴露 life_choose_action 决策工具。
func (role *DialogueRole) personaTools() []ToolCall {
	tools := personaToolCalls(role.Persona)
	if role.LifeDecisionID != "" {
		tools = append(tools, lifeChooseActionToolCall(role.LifeOptionIDs))
	}
	return tools
}

// finalizeReply 达到轮次上限后不带工具再要一次终稿。
func (role *DialogueRole) finalizeReply() agentbase.Reply {
	response, err := dialogueModelRun(role.ModelBuilder, nil)
	if err == nil && len(response.Body.Choices) > 0 {
		message := response.Body.Choices[0].Message
		_, body := extractThinkingBlocks(message.Content)
		content := strings.TrimSpace(body)
		if content != "" {
			stateMu.Lock()
			finalResponse = content
			stateMu.Unlock()
			role.writeContext(role.replyMessage(message))
			return agentbase.Reply{
				Message: agentbase.Message{Role: RoleAssistant, Content: content},
				Text:    content,
			}
		}
	}
	if err != nil {
		logger.Warn(lunarCoreModule, "[人格回合] 收尾模型调用失败: %v", err)
	}
	fallback := "这轮步骤有点多了，我先停在这里，你可以接着往下说。"
	stateMu.Lock()
	finalResponse = fallback
	stateMu.Unlock()
	return agentbase.Reply{
		Message: agentbase.Message{Role: RoleAssistant, Content: fallback},
		Text:    fallback,
	}
}

// replyWithCalls 把助手消息转成携带可执行工具调用的基座回复。
func replyWithCalls(message AssistantMessage, calls []ToolCallItem) agentbase.Reply {
	reply := replyWithoutCalls(message)
	for _, call := range calls {
		reply.ToolCalls = append(reply.ToolCalls, agentbase.ToolCall{
			ID:       call.ID,
			Type:     call.Type,
			Function: agentbase.ToolFunction{Name: call.Function.Name, Arguments: call.Function.Arguments},
		})
	}
	reply.Message.ToolCalls = reply.ToolCalls
	return reply
}

// replyWithoutCalls 把助手消息转成不带工具调用的基座回复。
func replyWithoutCalls(message AssistantMessage) agentbase.Reply {
	return agentbase.Reply{
		Message: agentbase.Message{Role: RoleAssistant, Content: message.Content},
		Text:    strings.TrimSpace(message.Content),
	}
}

package persona

// model.go 月华核心与各角色的模型调用。
//
// 统一走 protocol/agentbase 的流式调用、推理实况与循环监管；
// 本文件只保留会话上下文管理与模型请求组装，音频转写等短请求已归 engine/resource。

import (
	"context"
	"time"

	"LunarSubsystem/LunarHarness/agents/Dialogue"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// toToolDefinitions 把链侧工具声明转换为基座工具定义。
func toToolDefinitions(tools []ToolCall) []agentbase.ToolDefinition {
	out := make([]agentbase.ToolDefinition, 0, len(tools))
	for _, tool := range tools {
		parameters, _ := tool.Function.Parameters.(map[string]any)
		out = append(out, agentbase.ToolDefinition{
			Type: tool.Type,
			Function: agentbase.ToolFunctionDef{
				Name:        tool.Function.Name,
				Description: tool.Function.Description,
				Parameters:  parameters,
			},
		})
	}
	return out
}

// newModelBuilder 创建模型构建器
func newModelBuilder(agentID, prompt, roleTag string, contextLimit int) *ModelBuilder {
	builder := &ModelBuilder{
		AgentID:           agentID,
		RoleTag:           roleTag,
		ReasoningStrength: "low",
		EnableTools:       true,
		SystemPrompt:      prompt,
		ContextLimit:      contextLimit,
	}
	return builder
}

// writeContext 写入上下文（自动剥离 source 等宿主字段；消息结构本身不含思考字段）
//
// 近期记忆第一阶段只追加不改写：达到上限时一次性把最早的一半移出窗口
// （交给记忆流程写入记忆库），剩下的继续累加。逐条淘汰会让历史每轮整体位移，
// 引擎的上下文快照只能命中系统提示词，整段历史每轮都要重新预填充。
func (builder *ModelBuilder) writeContext(message PostMessage) {
	cleaned := stripRuntimeFields(message)
	limit := builder.ContextLimit
	if limit <= 0 {
		limit = maxCacheMessages
	}
	if len(builder.Messages) >= limit {
		cut := trimWindow(builder.Messages, limit/2)
		discarded := builder.Messages[:cut]
		builder.Messages = append([]PostMessage{}, builder.Messages[cut:]...)
		if builder.ArchiveDiscarded {
			unreadMu.Lock()
			unreadRecords = append(unreadRecords, discarded...)
			unreadMu.Unlock()
			// 同一步把持久化缓存一起退缩：留在文件里的已入档消息会在重启后
			// 被读回窗口，下一次触顶时再入档一次（记忆库不去重）。
			dropCachedBefore(builder.Messages)
		}
	}
	builder.Messages = append(builder.Messages, cleaned)
}

// trimWindow 计算批量淘汰的切点，返回保留窗口的起始下标。
//
// 切点优先对齐到用户消息：工具结果必须与它的调用消息留在同一段，
// 窗口也不能从 assistant 的半轮开始；找不到用户消息时至少避开工具消息。
func trimWindow(messages []PostMessage, cut int) int {
	if cut < 1 {
		cut = 1
	}
	if cut >= len(messages) {
		return len(messages)
	}
	for i := cut; i < len(messages)-1; i++ {
		if messages[i].Role == RoleUser {
			return i
		}
	}
	for cut < len(messages)-1 && messages[cut].Role == RoleTool {
		cut++
	}
	return cut
}

// coverContext 覆写上下文
//
// 缓存文件保留 56 条（与月华的对话窗口 ContextLimit 一致），
// 载入时按窗口截取最新一段，保持月华的上下文预算不变。
func (builder *ModelBuilder) coverContext(messages []PostMessage) {
	limit := builder.ContextLimit
	if limit > 0 && len(messages) > limit {
		messages = messages[len(messages)-limit:]
	}
	builder.Messages = messages
}

// defaultModelRun 生产环境的单轮模型调用：组装上下文并发起流式请求。
func defaultModelRun(builder *ModelBuilder, appendContext []PostMessage, tools []ToolCall) (*ModelResponse, error) {
	return builder.run(appendContext, tools)
}

// assembleMessages 组装一次请求的消息数组（顺序见下方注释）。
func (builder *ModelBuilder) assembleMessages(appendContext []PostMessage) []PostMessage {
	rawMessages := make([]PostMessage, 0, 2+len(builder.RuntimeMessages)+len(appendContext)+len(builder.Messages))
	rawMessages = append(rawMessages, PostMessage{Role: RoleSystem, Content: builder.SystemPrompt})
	// 顺序即缓存命中率与提示词形状：系统提示词 + 历史（不含本轮尾巴）排在最前，
	// 且历史只追加不改写，引擎才能从该智能体的快照末尾继续算；运行时状态（当前时间）
	// 与记忆召回每轮都变，只能排在历史之后；本轮尾巴放最末尾——普通回合是用户刚说的话，
	// 工具轮是「调用 + 结果」这一段，模型最后读到的都是眼下最要紧的内容。
	// ID 只用于对齐缓存，不进提示词。
	stable := len(builder.Messages)
	for stable > 0 && builder.Messages[stable-1].Role == RoleUser {
		stable--
	}
	if stable == len(builder.Messages) {
		// 末尾不是用户消息（工具轮）：把最后一次工具调用及其结果整段留到末尾，
		// 调用消息与结果必须相邻，中间不能插运行时或记忆。
		for i := len(builder.Messages) - 1; i >= 0; i-- {
			if builder.Messages[i].Role == RoleAssistant && len(builder.Messages[i].ToolCalls) > 0 {
				stable = i
				break
			}
		}
	}
	latestReply := latestReplyIndex(builder.Messages)
	for index, message := range builder.Messages[:stable] {
		rawMessages = append(rawMessages, dialogMessage(message, index == latestReply))
	}
	rawMessages = append(rawMessages, builder.RuntimeMessages...)
	rawMessages = append(rawMessages, appendContext...)
	for offset, message := range builder.Messages[stable:] {
		rawMessages = append(rawMessages, dialogMessage(message, stable+offset == latestReply))
	}
	return rawMessages
}

// latestReplyIndex 返回最新一条纯文本应答的下标（没有时返回 -1）。
//
// 「最新」指历史里最后一条不带工具调用的 assistant：只有这一条在提示词里保留
// assistant 身份，其余发言一律按 user 记录回放。
func latestReplyIndex(messages []PostMessage) int {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == RoleAssistant && len(messages[i].ToolCalls) == 0 {
			return i
		}
	}
	return -1
}

// dialogMessage 把一条历史消息转换成统一的对话记录形态。
//
// 历史里每个人格发言在写入前就补好了 `[用户: 名字]: ` 前缀，这里不再剥离或补写：
// 所有发言统一按 user 回放，只有最新一条应答保留 assistant；
// 工具调用与工具结果保持协议要求的角色不变。
func dialogMessage(message PostMessage, latestReply bool) PostMessage {
	message.ID = ""
	if message.Role != RoleAssistant || len(message.ToolCalls) > 0 {
		return message
	}
	if !latestReply {
		message.Role = RoleUser
	}
	return message
}

// run 运行模型
func (builder *ModelBuilder) run(appendContext []PostMessage, tools []ToolCall) (*ModelResponse, error) {
	rawMessages := builder.assembleMessages(appendContext)
	// 出站图片闸门：任何非视觉读取产物的图片一律替换为文本占位（见 image_guard.go）
	rawMessages, _ = guardRequestImages(rawMessages)

	extra := map[string]any{
		"chat_template_kwargs": map[string]any{
			"reasoning_strength": builder.ReasoningStrength,
		},
	}
	if builder.DisableThinking {
		extra["chat_template_kwargs"].(map[string]any)["enable_thinking"] = false
	}
	timeout := time.Duration(config.SyncFetchTimeout) * time.Second
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	var toolSchemas []agentbase.ToolDefinition
	if builder.EnableTools && len(tools) > 0 {
		toolSchemas = toToolDefinitions(tools)
	}
	request := Dialogue.Request{
		Agent:       builder.AgentID,
		Role:        builder.RoleTag,
		Messages:    rawMessages,
		Tools:       toolSchemas,
		Extra:       extra,
		Headers:     map[string]string{"X-Lunar-Role": builder.RoleTag},
		InsecureTLS: true,
		Timeout:     timeout,
		ReportTools: true,
	}
	reply, err := Dialogue.Chat(context.Background(), request)
	if err != nil {
		return nil, err
	}
	return buildModelResponse(reply), nil
}

// buildModelResponse 把统一 Reply 映射为月华内部的模型响应结构。
// 思考正文有意不带入：它只在本轮 TUI 实况里出现，不参与上下文与前端消息。
func buildModelResponse(reply agentbase.Reply) *ModelResponse {
	message := AssistantMessage{Role: RoleAssistant, Content: reply.Text}
	for _, call := range reply.ToolCalls {
		message.ToolCalls = append(message.ToolCalls, ToolCallItem{
			ID:   call.ID,
			Type: call.Type,
			Function: ToolCallFunction{
				Name:      call.Function.Name,
				Arguments: call.Function.Arguments,
			},
		})
	}
	return &ModelResponse{
		Body: ModelResponseBody{
			Choices: []ModelChoice{{Index: 0, Message: message, FinishReason: reply.FinishReason}},
		},
	}
}

// stripRuntimeFields 剥离宿主路由字段（source 不属于模型会话内容）
//
// ID 保留在窗口里：它是近期记忆与持久化缓存对齐的稳定标识，
// 拼提示词时才剥离（见 assembleMessages），这样批量淘汰时能精确判断缓存该退到哪里。
func stripRuntimeFields(message PostMessage) PostMessage {
	message.Source = ""
	message.ToolCalls = append([]ToolCallItem(nil), message.ToolCalls...)
	return message
}

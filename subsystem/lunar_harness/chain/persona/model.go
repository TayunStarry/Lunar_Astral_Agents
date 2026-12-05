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
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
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
		DisableThinking:   config.AgentDisableThinking,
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
		discarded := archiveableMessages(builder.Messages[:cut])
		builder.Messages = append([]PostMessage{}, builder.Messages[cut:]...)
		if builder.ArchiveDiscarded && len(discarded) > 0 {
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

// archiveableMessages 过滤掉只服务于模型上下文的记录（纯追加模式下的
// 运行时状态与记忆召回），它们不进入持久化，也不进记忆归档。
func archiveableMessages(messages []PostMessage) []PostMessage {
	out := make([]PostMessage, 0, len(messages))
	for _, message := range messages {
		if message.ContextOnly {
			continue
		}
		out = append(out, message)
	}
	return out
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
	messages, _ := builder.assembleMessagesWithLayout(appendContext)
	return messages
}

// assembleMessagesWithLayout 同 assembleMessages，并返回稳定历史（不含本轮尾巴）
// 的条数：首次启用纯追加时，调用方据此把「真实发出的前缀」连同 ID 固化下来。
func (builder *ModelBuilder) assembleMessagesWithLayout(appendContext []PostMessage) ([]PostMessage, int) {
	// 纯追加模型：历史本身就是逐轮追加的完整流（运行时状态与记忆召回也按轮
	// 写在其中），这里不再插入任何变化内容、不回改角色，保证新提示词是
	// 上一轮已生成序列的严格延长，从引擎快照末尾直接续算。
	if builder.AppendOnly {
		rawMessages := make([]PostMessage, 0, 1+len(builder.Messages))
		rawMessages = append(rawMessages, PostMessage{Role: RoleSystem, Content: builder.SystemPrompt})
		for _, message := range builder.Messages {
			rawMessages = append(rawMessages, messageForPersona(message, builder.Persona))
		}
		return rawMessages, len(builder.Messages)
	}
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
	for _, message := range builder.Messages[:stable] {
		rawMessages = append(rawMessages, messageForPersona(message, builder.Persona))
	}
	// 运行时状态与记忆召回只服务于本轮上下文：标记后不进入持久化与记忆归档。
	for _, message := range builder.RuntimeMessages {
		message.ContextOnly = true
		rawMessages = append(rawMessages, message)
	}
	for _, message := range appendContext {
		message.ContextOnly = true
		rawMessages = append(rawMessages, message)
	}
	for _, message := range builder.Messages[stable:] {
		rawMessages = append(rawMessages, messageForPersona(message, builder.Persona))
	}
	return rawMessages, stable
}

// messageForPersona 把共享历史装配成当前人格看到的角色。
//
// 两个人格共用一份历史，但模型只应把自己的发言当作 assistant：另一个人格的
// 纯文本发言在这一轮还原成 user，模型才会把它当成「对方刚说的话」来回应。
// 工具调用段保持 assistant/tool 原结构，不拆散调用与结果。ID 只用于缓存对齐，
// 不进提示词。
func messageForPersona(message PostMessage, persona string) PostMessage {
	message.ID = ""
	if persona == "" || message.Role != RoleAssistant || len(message.ToolCalls) > 0 {
		return message
	}
	owner := messageOwner(message)
	if owner == "" || owner == persona {
		return message
	}
	message.Role = RoleUser
	return message
}

// messageOwner 判断一条人格发言属于哪个人格；无法判断时返回空串。
func messageOwner(message PostMessage) string {
	if message.Speaker != "" {
		return personaOfSpeaker(message.Speaker)
	}
	// 重启后历史从缓存回放，Speaker 不持久化，改从正文前缀还原。
	sender, _ := splitUserPrefix(messageText(message))
	return personaOfSpeaker(sender)
}

// personaOfSpeaker 发言名 → 人格标识。
func personaOfSpeaker(speaker string) string {
	switch speaker {
	case agentinfo.SpeakerLunar:
		return PersonaLunar
	case agentinfo.SpeakerCrystal:
		return PersonaCrystal
	}
	return ""
}

// run 运行模型
func (builder *ModelBuilder) run(appendContext []PostMessage, tools []ToolCall) (*ModelResponse, error) {
	rawMessages, stable := builder.assembleMessagesWithLayout(appendContext)
	// 出站图片闸门：任何非视觉读取产物的图片一律替换为文本占位（见 image_guard.go）
	rawMessages, _ = guardRequestImages(rawMessages)
	// 固化本轮真实发出的消息序列（不含 system、保留 ID）：首次得知模型只能纯追加时，
	// 直接把它作为历史底座，下一轮从这份真实前缀末尾续算，避免多一次整段重算。
	sent := append([]PostMessage(nil), rawMessages[1:]...)
	if !builder.AppendOnly {
		// assemble 出站时会清空 ID（ID 只用于缓存对齐），固化前缀时从历史回填，
		// 供窗口淘汰时精确判断持久化缓存该退到哪里。
		for i := 0; i < stable && i < len(sent) && i < len(builder.Messages); i++ {
			sent[i].ID = builder.Messages[i].ID
		}
		tailStart := stable + len(builder.RuntimeMessages) + len(appendContext)
		for i := stable; i < len(builder.Messages) && tailStart+i-stable < len(sent); i++ {
			sent[tailStart+i-stable].ID = builder.Messages[i].ID
		}
	}

	extra := map[string]any{
		"chat_template_kwargs": map[string]any{
			"reasoning_strength": builder.ReasoningStrength,
		},
	}
	if builder.DisableThinking {
		extra["chat_template_kwargs"].(map[string]any)["enable_thinking"] = false
	}
	if builder.AppendOnly {
		// 纯追加模型：历史里的 assistant 段必须连思考一起原样重放，
		// 否则模板会丢掉 <think> 区，提示词与快照在该位置分叉。
		extra["chat_template_kwargs"].(map[string]any)["preserve_thinking"] = true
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
	// 引擎按模型架构报告能否裁剪 KV 尾部。首次得知当前模型只能纯追加时，
	// 把本轮实际发出的消息（含运行时状态与记忆召回）固化成历史底座，
	// 之后每轮都在这段真实前缀后追加，不再重排。
	if reply.AppendOnly && !builder.AppendOnly {
		builder.Messages = sent
	}
	builder.AppendOnly = reply.AppendOnly
	return buildModelResponse(reply), nil
}

// buildModelResponse 把统一 Reply 映射为月华内部的模型响应结构。
// 思考正文默认不带入上下文与前端消息；纯追加模型需要它来还原已生成段，
// 由调用方按 AppendOnly 决定是否写进历史。
func buildModelResponse(reply agentbase.Reply) *ModelResponse {
	message := AssistantMessage{Role: RoleAssistant, Content: reply.Text, Reasoning: reply.Reasoning}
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

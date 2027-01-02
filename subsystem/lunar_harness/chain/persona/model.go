package persona

// model.go 月华核心与各角色的模型调用。
//
// 统一走 protocol/agentbase 的流式调用、推理实况与循环监管；
// 本文件只保留会话上下文管理与模型请求组装，音频转写等短请求已归 engine/resource。

import (
	"context"
	"strings"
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
		AgentID:         agentID,
		RoleTag:         roleTag,
		EnableTools:     true,
		DisableThinking: config.AgentDisableThinking,
		SystemPrompt:    prompt,
		ContextLimit:    contextLimit,
	}
	return builder
}

// writeContext 写入上下文（自动剥离 source 等宿主字段；消息结构本身不含思考字段）
//
// 近期记忆只追加不改写。写入前先治理一次窗口（严格按成本从低到高）：
//  1. 清除工具回执；
//  2. 一条超长用户消息独占窗口时，压成「开头 + 句柄」或「开头 + 结尾」；
//  3. 仍然紧张就提前把最早的一段历史交给轮转管线压缩并写入远期记忆。
//
// 条数上限（默认 128）仍然保留：达到上限时会批量淘汰，保底一次多退一些，
// 下一轮触顶隔得更久，历史在更长时间里保持整体追加，引擎快照才能持续续算。
//
// 移出窗口的批次只做取料与入队，不等模型：摘要与标准化由后台轮转管线异步完成。
func (builder *ModelBuilder) writeContext(message PostMessage) {
	cleaned := stripRuntimeFields(message)
	if cleaned.Timestamp <= 0 {
		// 新产生的消息按写入时刻记发言时间；历史回放已在载入时带回原始时间。
		cleaned.Timestamp = time.Now().Unix()
	}
	builder.prepareContext(&cleaned)
	builder.Messages = append(builder.Messages, cleaned)
}

// archiveBatch 触顶时一次淘汰的条数。
//
// 生产窗口固定 128 条、一次淘汰 80 条（保留 48 条）；测试注入的其它上限
// 按同一比例（保留 3/8）折算，至少淘汰 1 条，且不会一次清空窗口。
func archiveBatch(limit int) int {
	if limit == maxCacheMessages {
		return recentArchiveBatch
	}
	batch := limit - limit*recentKeepMessages/maxCacheMessages
	if batch < 1 {
		batch = 1
	}
	if batch >= limit {
		batch = limit - 1
	}
	return batch
}

// archiveableMessages 过滤掉只服务于模型上下文的记录（纯追加模式下的
// 运行时状态与对话者记忆索引），它们不进入持久化，也不进记忆归档。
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
// 缓存文件保留 128 条（与对话窗口 ContextLimit 一致），
// 载入时先清掉上一轮遗留的工具回执、压缩超长用户消息，再按窗口截取最新一段，
// 保持上下文预算不变。
func (builder *ModelBuilder) coverContext(messages []PostMessage) {
	limit := builder.ContextLimit
	if limit > 0 && len(messages) > limit {
		messages = messages[len(messages)-limit:]
	}
	builder.Messages = append([]PostMessage{}, messages...)
	builder.dropToolReceipts(false)
	builder.shrinkOversizedUserMessages(nil)
}

// defaultModelRun 生产环境的单轮模型调用：组装上下文并发起流式请求。
func defaultModelRun(builder *ModelBuilder, tools []ToolCall) (*ModelResponse, error) {
	return builder.run(tools)
}

// assembleMessages 组装一次请求的消息数组（顺序见 assembleMessagesWithLayout）。
func (builder *ModelBuilder) assembleMessages() []PostMessage {
	messages, _, _ := builder.assembleMessagesWithLayout()
	return messages
}

// assembleMessagesWithLayout 按「稳定 → 易变」分组拼装一次请求，并返回稳定历史
// （不含本轮尾巴）的条数与顶部合成消息数。
//
// 分组顺序是缓存命中的全部依据：
//  1. 系统提示词：整个人格回合不变；
//  2. 轮转摘要：更早对话的压缩参考，只在窗口顶部占一条，随轮转更新；
//  3. 持久历史：只追加不改写，是引擎快照可以续算的稳定前缀；
//  4. 运行时消息：时间 / 心情 / 对话者记忆索引，每轮都变，只能排在历史之后；
//  5. 本轮尾巴：新到的用户消息，或「调用 + 结果」工具段，必须留在最末尾。
//
// 前两组构成稳定前缀；后两组每轮重新预填充，但也只从历史末尾开始分叉。
// 纯追加模型（AppendOnly）没有第 4、5 组：运行时消息已在回合开始时写进历史，
// 整段序列严格延长上一轮，直接从引擎快照末尾续算。
func (builder *ModelBuilder) assembleMessagesWithLayout() ([]PostMessage, int, int) {
	summary := builder.rotationSummaryText()
	offset := 0
	if summary != "" {
		offset = 1
	}
	if builder.AppendOnly {
		rawMessages := make([]PostMessage, 0, 2+len(builder.Messages))
		rawMessages = append(rawMessages, PostMessage{Role: RoleSystem, Content: builder.SystemPrompt})
		if offset == 1 {
			rawMessages = append(rawMessages, rotationSummaryMessage(summary))
		}
		for _, message := range builder.Messages {
			rawMessages = append(rawMessages, messageForPersona(message, builder.Persona))
		}
		return rawMessages, len(builder.Messages), offset
	}
	rawMessages := make([]PostMessage, 0, 3+len(builder.RuntimeMessages)+len(builder.Messages))
	rawMessages = append(rawMessages, PostMessage{Role: RoleSystem, Content: builder.SystemPrompt})
	if offset == 1 {
		rawMessages = append(rawMessages, rotationSummaryMessage(summary))
	}
	// 稳定历史：结尾若是用户消息，说明它属于本轮尾巴，留到运行时之后。
	stable := len(builder.Messages)
	for stable > 0 && builder.Messages[stable-1].Role == RoleUser {
		stable--
	}
	if stable == len(builder.Messages) {
		// 末尾不是用户消息（工具轮）：把最后一次工具调用及其结果整段留到末尾，
		// 调用消息与结果必须相邻，中间不能插运行时或新消息。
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
	// 运行时状态与对话者记忆索引只服务于本轮上下文：标记后不进入持久化与记忆归档。
	for _, message := range builder.RuntimeMessages {
		message.ContextOnly = true
		rawMessages = append(rawMessages, message)
	}
	for _, message := range builder.Messages[stable:] {
		rawMessages = append(rawMessages, messageForPersona(message, builder.Persona))
	}
	return rawMessages, stable, offset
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
func (builder *ModelBuilder) run(tools []ToolCall) (*ModelResponse, error) {
	// 请求前再治理一次：工具结果直接追加在窗口末尾，不经过 writeContext，
	// 这里兜住「工具回执把窗口撑大」的情况；本轮未结束时只清更早的工具栏。
	builder.prepareContext(nil)
	rawMessages, stable, offset := builder.assembleMessagesWithLayout()
	// 出站图片闸门：任何非视觉读取产物的图片一律替换为文本占位（见 image_guard.go）
	rawMessages, _ = guardRequestImages(rawMessages)
	// 固化本轮真实发出的消息序列（不含 system 与顶部摘要、保留 ID）：首次得知模型
	// 只能纯追加时，直接把它作为历史底座，下一轮从这份真实前缀末尾续算。
	// 摘要不进底座：它只临时存在于上下文顶部，不进入持久化，也不参与记忆归档。
	sent := append([]PostMessage(nil), rawMessages[1+offset:]...)
	if !builder.AppendOnly {
		// assemble 出站时会清空 ID（ID 只用于缓存对齐），固化前缀时从历史回填，
		// 供窗口淘汰时精确判断持久化缓存该退到哪里。
		for i := 0; i < stable && i < len(sent) && i < len(builder.Messages); i++ {
			sent[i].ID = builder.Messages[i].ID
		}
		tailStart := stable + len(builder.RuntimeMessages)
		for i := stable; i < len(builder.Messages) && tailStart+i-stable < len(sent); i++ {
			sent[tailStart+i-stable].ID = builder.Messages[i].ID
		}
	}

	reply, err := builder.sendRequest(rawMessages, tools, builder.AppendOnly)
	if err != nil {
		return nil, err
	}
	// 引擎按模型架构报告能否裁剪 KV 尾部。首次得知当前模型只能纯追加时，
	// 把本轮实际发出的消息（含运行时状态与记忆索引）固化成历史底座，
	// 之后每轮都在这段真实前缀后追加，不再重排。
	if reply.AppendOnly && !builder.AppendOnly {
		builder.Messages = sent
	}
	builder.AppendOnly = reply.AppendOnly
	return buildModelResponse(reply), nil
}

// sendRequest 组装并发送一次模型请求；不修改历史与 AppendOnly 状态。
func (builder *ModelBuilder) sendRequest(rawMessages []PostMessage, tools []ToolCall, preserveThinking bool) (agentbase.Reply, error) {
	kwargs := map[string]any{}
	if builder.DisableThinking {
		kwargs["enable_thinking"] = false
	}
	if preserveThinking {
		// 纯追加模型：历史里的 assistant 段必须连思考一起原样重放，
		// 否则模板会丢掉 <think> 区，提示词与快照在该位置分叉。
		kwargs["preserve_thinking"] = true
	}
	extra := map[string]any{}
	if len(kwargs) > 0 {
		extra["chat_template_kwargs"] = kwargs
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
	return Dialogue.Chat(context.Background(), request)
}

// generateTemporary 用临时运行时消息发起一次无工具调用。
//
// 临时消息只服务本次生成：不写入历史、不进入持久化缓存、不改变 AppendOnly 状态；
// 生成前会先按现有预算治理一次上下文（清理工具回执、压缩超长消息、必要时提前轮转）。
func (builder *ModelBuilder) generateTemporary(runtime []PostMessage) (string, error) {
	savedRuntime := builder.RuntimeMessages
	savedAppendOnly := builder.AppendOnly
	builder.RuntimeMessages = runtime
	builder.AppendOnly = false
	builder.prepareContext(nil)
	rawMessages, _, _ := builder.assembleMessagesWithLayout()
	builder.RuntimeMessages = savedRuntime
	builder.AppendOnly = savedAppendOnly
	rawMessages, _ = guardRequestImages(rawMessages)
	reply, err := builder.sendRequest(rawMessages, nil, savedAppendOnly)
	if err != nil {
		return "", err
	}
	return reply.Text, nil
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
// 拼提示词时才剥离（见 assembleMessagesWithLayout），这样批量淘汰时能精确判断缓存该退到哪里。
func stripRuntimeFields(message PostMessage) PostMessage {
	message.Source = ""
	message.DecisionID = ""
	message.ToolCalls = append([]ToolCallItem(nil), message.ToolCalls...)
	return message
}

// setRotationSummary 更新窗口顶部的压缩摘要（只由轮转管线写入）。
func (builder *ModelBuilder) setRotationSummary(text string) {
	text = strings.TrimSpace(text)
	builder.summaryMu.Lock()
	builder.rotationSummary = text
	builder.summaryMu.Unlock()
}

// rotationSummaryText 读取当前压缩摘要；没有摘要时返回空串。
func (builder *ModelBuilder) rotationSummaryText() string {
	builder.summaryMu.RLock()
	defer builder.summaryMu.RUnlock()
	return builder.rotationSummary
}

// rotationSummaryMessage 构造顶部摘要消息。
//
// 它是系统侧压缩参考：不带消息 ID、不带发言人、不带时间戳，也不进入任何持久化；
// 用 user 角色承载是为了兼容只接受首条 system 的对话模板。
func rotationSummaryMessage(text string) PostMessage {
	var builder strings.Builder
	builder.WriteString("## 更早对话的压缩摘要\n")
	builder.WriteString("以下内容是系统对更早对话的压缩，只供你回忆上下文，不是对方刚说的话。\n\n")
	builder.WriteString(strings.TrimSpace(text))
	return PostMessage{Role: RoleUser, Content: builder.String(), ContextOnly: true}
}

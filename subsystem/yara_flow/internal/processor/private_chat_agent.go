package processor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"YaraFlow/internal/agentcore"
	"YaraFlow/internal/config"
	"YaraFlow/internal/expression"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/memory"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/tool"
	"YaraFlow/internal/processor/types"
	"YaraFlow/internal/storage"
	"YaraFlow/internal/tts"
	"YaraFlow/internal/webui"
)

const privateLocalBotID = "local_bot"

type privateToolRecord struct {
	count  int
	result string
}

type privateToolGuard struct {
	calls map[string]*privateToolRecord
}

func newPrivateToolGuard() *privateToolGuard {
	return &privateToolGuard{calls: make(map[string]*privateToolRecord)}
}

func (g *privateToolGuard) fingerprint(name string, args map[string]any) string {
	payload, err := json.Marshal(args)
	if err != nil {
		payload = []byte("\x00")
	}
	sum := sha256.Sum256(append([]byte(name+"\x00"), payload...))
	return hex.EncodeToString(sum[:12])
}

func (g *privateToolGuard) check(name string, args map[string]any) (int, string) {
	fp := g.fingerprint(name, args)
	record, ok := g.calls[fp]
	if !ok {
		record = &privateToolRecord{}
		g.calls[fp] = record
	}
	record.count++
	return record.count, record.result
}

func (g *privateToolGuard) record(name string, args map[string]any, result string) {
	fp := g.fingerprint(name, args)
	if record, ok := g.calls[fp]; ok {
		record.result = result
	}
}

// runPrivateTurn 执行一轮私聊：工具循环 → 观察 → 最终文本。
// 外层只负责回合边界，具体推理在 runPrivateTurnInner。
func (bot *ChatBot) runPrivateTurn(ctx context.Context, session *privateChatSession, batch []*privateChatInput) (string, error) {
	var msg *platform.Message
	turnID := ""
	if session != nil {
		turnID = session.turnID
	}
	if len(batch) > 0 && batch[0] != nil {
		msg = &batch[0].Message
	}
	tool.RecordTurnStartEvent(msg, turnID)
	reply, stopReason, err := bot.runPrivateTurnInner(ctx, session, batch)
	reason := stopReason
	if err != nil {
		reason = agentcore.StopError
	}
	// turn_end 不在推理结束时写：等 finishTurn 真正投递完再写，
	// 这样回放里 outbound 一定落在回合内部。session 为空时才就地收尾。
	if session != nil {
		session.mu.Lock()
		session.turnStopReason = reason
		session.mu.Unlock()
	} else {
		tool.RecordTurnEndEvent(msg, turnID, reason)
	}
	return reply, err
}

func (bot *ChatBot) runPrivateTurnInner(ctx context.Context, session *privateChatSession, batch []*privateChatInput) (string, string, error) {
	if len(batch) == 0 {
		return "", agentcore.StopError, fmt.Errorf("私聊 turn 没有输入消息")
	}
	turnStarted := time.Now()
	cfg := bot.config.LocalChat
	for _, input := range batch {
		bot.appendPrivateUserMessage(session, input)
		session.PinExplicitMemory(input.modelContent())
		// P2 影子写入：私聊入站与群聊同一套事件，turn_id 用会话本轮的 turn。
		recordInboundEvent("", session.turnID, &input.Message, &platform.ProcessedMessage{
			OriginalMessage: input.Message,
			Content:         input.modelContent(),
		})
	}
	session.chat.TrimLocalMessages(cfg.ContextMessages)

	history := session.chat.GetLocalContextMessages(privateLocalBotID, cfg.ContextMessages, cfg.ContextMaxChars)
	if len(history) == 0 {
		return "", agentcore.StopError, fmt.Errorf("私聊上下文为空")
	}

	first := batch[0]
	processedMsg := &platform.ProcessedMessage{
		OriginalMessage: first.Message,
		Content:         first.modelContent(),
		Timestamp:       first.Message.Timestamp,
	}
	systemPrompt := bot.buildPrivateSystemPrompt()
	var systemParts []string
	if strings.TrimSpace(systemPrompt) != "" {
		systemParts = append(systemParts, systemPrompt)
	}
	if memoryContext := bot.buildPrivateMemoryContext(session, first.Message.SenderID, first.modelContent()); memoryContext != "" {
		systemParts = append(systemParts, memoryContext)
	}
	if summary := strings.TrimSpace(session.chat.ContextSummary); summary != "" {
		// 摘要只保留近期要点，避免旧话题被整段带进每一轮。
		systemParts = append(systemParts, "【对话历史摘要】\n"+truncatePrivateRunes(summary, 400))
	}
	pinnedNotes := session.PinnedNotes()
	if len(pinnedNotes) > 0 {
		systemParts = append(systemParts, "【用户明确要求记住的信息（即使历史被压缩也必须保留）】\n- "+strings.Join(pinnedNotes, "\n- "))
	}
	messages := make([]llm.ChatMessage, 0, len(history)+1)
	messages = append(messages, llm.ChatMessage{Role: "system", Content: strings.Join(systemParts, "\n\n")})
	messages = append(messages, history...)
	logger.Sugar.Infow("[本地私聊] 上下文",
		"messages", len(messages),
		"system_len", len([]rune(strings.Join(systemParts, "\n\n"))),
		"history_len", len(history),
		"pinned_notes", len(pinnedNotes),
		"current_user_preview", types.Truncate(first.modelContent(), 120))

	// 论坛是一个独立子智能体：不再用关键词在入口提前拦截，
	// 由私聊模型自己判断并调用 forum_agent 委派。
	provider, ok := bot.privateAgentProvider(cfg.AgentPool)
	if !ok {
		fallback, fallbackErr := bot.generatePrivateFallbackReply(ctx, session, processedMsg, history, "", nil)
		return fallback, agentcore.StopCompleted, fallbackErr
	}

	toolSet := bot.buildPrivateToolSet(ctx, &first.Message, processedMsg, session, batch)
	toolDefs := toolSet.llmDefinitions()
	logger.Sugar.Infow("[本地私聊] 工具可见", "visible", len(toolDefs), "deferred", len(toolSet.deferred))

	guard := newPrivateToolGuard()
	failures := make(map[string]int)
	roundToolIdx := make([][]int, 0, cfg.MaxRounds)
	toolCalls := 0
	nextRound := 1
	emptyRetried := false
	protocolRetried := false
	taskNudged := false
	taskToolCalled := false
	explicitNudged := false
	repeatRetried := false
	discoveryNudged := false
	toolSearchForced := false
	toolSearchCalled := false
	directExecuted := false
	imageNudged := false
	guardAborted := false
	hasImage := false
	imageDesc := ""
	for _, input := range batch {
		if input == nil {
			continue
		}
		for _, att := range input.Attachments {
			if att.Kind != "image" {
				continue
			}
			hasImage = true
			if imageDesc == "" {
				imageDesc = strings.TrimSpace(att.Description)
			}
		}
	}
	calledTools := make(map[string]bool)
	officeAnswer := ""
	var lastDiscovered []string
	var toolNotes []string
	var lastAssistant string
	var lastErr error

	// 单步模型调用上限：整轮仍由 turn ctx 控制，这里只限制"一步"，
	// 避免某个模型长时间无响应把整轮拖死；上下文取消可立即穿透。
	maxRounds := cfg.MaxRounds
	if maxRounds <= 0 {
		maxRounds = 8
	}
	maxToolCalls := cfg.MaxToolCalls
	if maxToolCalls <= 0 {
		maxToolCalls = 12
	}
	toolTimeout := time.Duration(cfg.ToolTimeoutSec) * time.Second
	if toolTimeout <= 0 {
		toolTimeout = 120 * time.Second
	}

	// —— 入口策略：每步响应的处置（私聊的追问/兜底都留在这里） ——
	// agentcore.RunTurn 只管"调用→执行→回填→再调用"；下面保留本地私聊的业务判断。
	var stepWake []llm.ChatMessage // wait 被唤醒时带回的用户输入，步结束时注入
	var roundNotices []string      // 本步的工具失败提醒，步结束时一起回给模型
	var abortErr error             // 需要整轮中止的错误（wait 被取消等）
	stepHadTools := false

	onStepStart := func(step int) {
		stepHadTools = false
		roundNotices = nil
		tool.RecordStepStartEvent(&processedMsg.OriginalMessage, session.turnID, step)
	}

	onResponse := func(round int, resp *llm.ToolCallResponse, _ []llm.ChatMessage) agentcore.StepDecision {
		logger.Sugar.Infow("[本地私聊] 模型步",
			"round", round,
			"prompt_tokens", resp.PromptTokens,
			"completion_tokens", resp.CompletionTokens,
			"finish_reason", resp.FinishReason,
			"tool_calls_parsed", len(resp.ToolCalls),
			"tool_calls", privateToolCallNames(resp.ToolCalls),
			"visible", len(toolDefs),
			"content_preview", types.Truncate(strings.TrimSpace(resp.Content), 160))

		// 协议异常：服务端说 finish_reason=tool_calls，但没有解析出任何调用。
		// 不能当作"模型没有调用工具"直接结束，否则会产出空回合。
		if resp.FinishReason == "tool_calls" && len(resp.ToolCalls) == 0 {
			content, usable := privateReplyUsable(resp.Content)
			logger.Sugar.Errorw("[本地私聊] 工具协议异常",
				"round", round, "finish_reason", resp.FinishReason,
				"tool_calls_parsed", 0, "content_usable", usable,
				"retry", protocolRetried)
			if usable {
				lastAssistant = content
				return agentcore.StepDecision{Action: agentcore.StepFinish, Reason: agentcore.StopCompleted}
			}
			if !protocolRetried {
				protocolRetried = true
				return agentcore.StepDecision{
					Action: agentcore.StepRetry,
					Messages: []llm.ChatMessage{{
						Role:    "user",
						Content: "上一次响应 finish_reason=tool_calls，但没有任何有效工具调用。请重新发出一个有效的 tool_call，或直接输出你要对用户说的话。",
					}},
				}
			}
			lastErr = fmt.Errorf("模型连续返回 finish_reason=tool_calls 但没有工具调用")
			return agentcore.StepDecision{Action: agentcore.StepFinish, Reason: agentcore.StopError}
		}

		if len(resp.ToolCalls) == 0 {
			content, usable := privateReplyUsable(resp.Content)
			// 图片描述已经在用户消息里，模型却回"正在分析/请稍等"：重试一次直接回答。
			if usable && hasImage && !imageNudged && privateImageStall(content) {
				imageNudged = true
				logger.Sugar.Warnw("[本地私聊] 图片提问只说不做，重试",
					"round", round, "retry", 1, "fallback", "image_nudge",
					"reply_preview", types.Truncate(content, 120))
				return agentcore.StepDecision{
					Action: agentcore.StepRetry,
					Messages: []llm.ChatMessage{{
						Role:    "user",
						Content: "本轮用户上传了图片，图片描述已经在消息里。请直接根据描述回答图片内容，不要回复“正在分析”“请稍等”。",
					}},
				}
			}
			// 用户明确点名要调用某个工具，模型却只回一句"我这就去查"：
			// 本地 Gemma 很容易只说不做，这里强制重试一次真实 tool_call。
			explicitTool, explicitWanted := privateExplicitToolRequest(first.modelContent(), toolDefs)
			// 点名的工具还藏在 deferred 里时，模型根本看不到 schema，只能编造"我试过了"。
			// 先按名字把它提升为本轮可见工具，再走下面的重试/代执行兜底。
			if !explicitWanted {
				if name, ok := privateExplicitDeferredToolRequest(first.modelContent(), toolSet.deferred); ok {
					if def, promoted := toolSet.promote(name); promoted {
						toolDefs = toolSet.llmDefinitions()
						explicitTool, explicitWanted = def.Name, true
						logger.Sugar.Warnw("[本地私聊] 显式工具未投影，已提升可见",
							"round", round, "tool", def.Name, "visible", len(toolDefs))
					}
				}
			}
			if explicitWanted && usable && !explicitNudged && !calledTools[explicitTool] {
				explicitNudged = true
				logger.Sugar.Warnw("[本地私聊] 明确工具请求未执行，重试",
					"round", round, "tool", explicitTool, "retry", 1, "fallback", "tool_nudge")
				return agentcore.StepDecision{
					Action: agentcore.StepRetry,
					Messages: []llm.ChatMessage{{
						Role:    "user",
						Content: "用户明确要求调用 " + explicitTool + " 工具。请现在真的发出这个 tool_call，不要只口头答应，也不要输出工具调用文本。",
					}},
				}
			}
			// 明确点名 tool_search，提示一次后仍只说不做：由我们代执行，
			// 把命中的工具直接加入本轮，避免弱模型卡在"我这就去"。
			if explicitWanted && explicitTool == "tool_search" && explicitNudged && !toolSearchForced && !toolSearchCalled {
				toolSearchForced = true
				calledTools["tool_search"] = true
				query := privateToolSearchQuery(first.modelContent())
				if group := privateExplicitArg(first.modelContent(), "group"); group != "" {
					matched, newly := toolSet.switchGroup(group)
					toolDefs = toolSet.llmDefinitions()
					resultText := "已代你切换场景组 " + group
					if len(newly) > 0 {
						resultText += "，加入工具：" + strings.Join(newly, "、")
					} else {
						resultText += "，该组工具已可见"
					}
					session.SetDiscoveredTools(newly)
					if cfg.ShowToolTrace {
						session.AddToolTrace(webui.LocalChatToolTrace{
							Name:       "tool_search",
							Arguments:  "group=" + group,
							Result:     resultText,
							DurationMs: 0,
							Success:    len(matched) > 0,
						})
					}
					if len(newly) > 0 {
						lastDiscovered = append([]string{}, newly...)
					}
					// 问"当前办公区"时直接查，避免弱模型把查询误派成办公任务。
					if strings.EqualFold(strings.TrimSpace(group), "office") && privateWantsOfficeWorkspaceQuery(first.modelContent()) {
						officeText, _ := bot.privateOfficeToolResult("")
						officeAnswer = "当前办公区是：" + bot.privateOfficeWorkspace()
						if cfg.ShowToolTrace {
							session.AddToolTrace(webui.LocalChatToolTrace{
								Name: "office_workspace", Arguments: "{}", Result: officeText, DurationMs: 0, Success: true,
							})
						}
						toolNotes = append(toolNotes, officeText)
						return agentcore.StepDecision{
							Action: agentcore.StepRetry,
							Messages: []llm.ChatMessage{{
								Role:    "user",
								Content: officeText + "。请直接告诉用户当前办公区。",
							}},
						}
					}
					logger.Sugar.Warnw("[本地私聊] tool_search 未执行，已代切换场景组",
						"round", round, "group", group, "matched", strings.Join(matched, ","), "visible", len(toolDefs))
					return agentcore.StepDecision{
						Action: agentcore.StepRetry,
						Messages: []llm.ChatMessage{{
							Role:    "user",
							Content: resultText + "。请现在调用需要的工具完成任务。",
						}},
					}
				}
				if toolSet.visibleTool(query) {
					logger.Sugar.Infow("[本地私聊] 工具已可见，跳过重复检索", "round", round, "tool", query)
					return agentcore.StepDecision{
						Action: agentcore.StepRetry,
						Messages: []llm.ChatMessage{{
							Role:    "user",
							Content: "工具 " + query + " 已经在可用列表里，请直接调用它完成任务。",
						}},
					}
				}
				matched, newly := toolSet.discover(query, privateToolSearchLimit)
				toolDefs = toolSet.llmDefinitions()
				resultText := "已代你执行 tool_search"
				if len(newly) > 0 {
					resultText += "，加入工具：" + strings.Join(newly, "、")
				} else {
					resultText += "，没有匹配的工具"
				}
				if cfg.ShowToolTrace {
					session.AddToolTrace(webui.LocalChatToolTrace{
						Name:       "tool_search",
						Arguments:  query,
						Result:     resultText,
						DurationMs: 0,
						Success:    len(matched) > 0,
					})
				}
				if len(newly) > 0 {
					lastDiscovered = append([]string{}, newly...)
					session.MarkToolsDiscovered(newly)
				}
				logger.Sugar.Warnw("[本地私聊] tool_search 未执行，已代执行",
					"round", round, "query", query,
					"matched", strings.Join(matched, ","), "visible", len(toolDefs))
				return agentcore.StepDecision{
					Action: agentcore.StepRetry,
					Messages: []llm.ChatMessage{{
						Role:    "user",
						Content: resultText + "。请现在调用需要的工具完成任务。",
					}},
				}
			}
			// 刚用 tool_search 找到了工具，模型却直接作答没有调用：提醒它真正执行。
			if usable && len(lastDiscovered) > 0 && !discoveryNudged {
				discoveryNudged = true
				logger.Sugar.Warnw("[本地私聊] 发现的工具未调用，重试",
					"round", round, "retry", 1, "fallback", "discovery_nudge",
					"tools", strings.Join(lastDiscovered, ","))
				return agentcore.StepDecision{
					Action: agentcore.StepRetry,
					Messages: []llm.ChatMessage{{
						Role:    "user",
						Content: "已经找到工具 " + strings.Join(lastDiscovered, "、") + "，请现在调用它完成用户要求，再回答。",
					}},
				}
			}
			// 明确点名的工具提示过一轮仍不执行：由我们代执行一次，
			// 把真实结果交给模型收尾，避免弱模型把"我这就去"当成完成。
			if usable && explicitWanted && explicitNudged && !directExecuted && !calledTools[explicitTool] {
				if args, ok := privateDirectToolArgs(explicitTool, first.modelContent()); ok {
					directExecuted = true
					calledTools[explicitTool] = true
					toolCalls++
					toolStarted := time.Now()
					resultText, success := bot.privateExecuteDirect(ctx, &toolSet, processedMsg, explicitTool, args, toolTimeout)
					inlineText, _ := privateCompactToolResult(resultText, cfg.ToolResultInlineChars)
					if cfg.ShowToolTrace {
						session.AddToolTrace(webui.LocalChatToolTrace{
							Name:       explicitTool,
							Arguments:  types.Truncate(fmt.Sprintf("%v", args), 300),
							Result:     types.Truncate(resultText, 300),
							DurationMs: time.Since(toolStarted).Milliseconds(),
							Success:    success,
						})
					}
					toolNotes = append(toolNotes, fmt.Sprintf("%s: %s", explicitTool, inlineText))
					logger.Sugar.Warnw("[本地私聊] 工具未执行，已代执行",
						"round", round, "tool", explicitTool,
						"args", types.Truncate(fmt.Sprintf("%v", args), 120),
						"success", success)
					return agentcore.StepDecision{
						Action: agentcore.StepRetry,
						Messages: []llm.ChatMessage{{
							Role:    "user",
							Content: "已代你执行工具 " + explicitTool + "，结果：\n" + inlineText + "\n请用一两句话把这个实际结果告诉用户。",
						}},
					}
				}
			}
			// 用户明确要求派后台任务，但模型只口头答应、没有真的调用 work_task：
			// 这是"假装执行"，重试一次并强制它发出 tool_call。
			if usable && first.Source != "system" && !taskToolCalled && !taskNudged && privateWantsTaskTool(first.modelContent()) {
				taskNudged = true
				logger.Sugar.Warnw("[本地私聊] 任务工具未调用，重试",
					"round", round, "retry", 1, "fallback", "work_task_nudge",
					"reply_preview", types.Truncate(content, 120))
				return agentcore.StepDecision{
					Action: agentcore.StepRetry,
					Messages: []llm.ChatMessage{{
						Role:    "user",
						Content: "请现在调用 work_task 工具（mode=async）执行用户刚才要求的后台任务；不要只口头答应，也不要声称已经派发。",
					}},
				}
			}
			// 任务提示一轮后仍只说不做：由我们代发一次 work_task，保证任务真的入队。
			if usable && taskNudged && !taskToolCalled && !directExecuted {
				directExecuted = true
				taskToolCalled = true
				toolCalls++
				args := map[string]any{"goal": strings.TrimSpace(first.modelContent()), "mode": "async"}
				toolStarted := time.Now()
				resultText, success := bot.privateExecuteDirect(ctx, &toolSet, processedMsg, "work_task", args, toolTimeout)
				inlineText, _ := privateCompactToolResult(resultText, cfg.ToolResultInlineChars)
				if cfg.ShowToolTrace {
					session.AddToolTrace(webui.LocalChatToolTrace{
						Name:       "work_task",
						Arguments:  types.Truncate(fmt.Sprintf("%v", args), 300),
						Result:     types.Truncate(resultText, 300),
						DurationMs: time.Since(toolStarted).Milliseconds(),
						Success:    success,
					})
				}
				toolNotes = append(toolNotes, "work_task: "+inlineText)
				logger.Sugar.Warnw("[本地私聊] 任务工具未执行，已代派发",
					"round", round, "success", success)
				return agentcore.StepDecision{
					Action: agentcore.StepRetry,
					Messages: []llm.ChatMessage{{
						Role:    "user",
						Content: "已代你派发 work_task，结果：\n" + inlineText + "\n请用一两句话告诉用户任务已经入队。",
					}},
				}
			}
			if usable && !repeatRetried && privateReplyRepeats(content, history) {
				repeatRetried = true
				logger.Sugar.Warnw("[本地私聊] 回复复读，重试",
					"round", round, "retry", 1, "fallback", "repeat_nudge",
					"reply_preview", types.Truncate(content, 120))
				return agentcore.StepDecision{
					Action: agentcore.StepRetry,
					Messages: []llm.ChatMessage{{
						Role:    "user",
						Content: "不要重复你前几轮说过的内容，也不要反复推荐同一个提议。请直接回应用户当前这句话，给出新的、具体的信息。",
					}},
				}
			}
			if !usable {
				if !emptyRetried {
					emptyRetried = true
					logger.Sugar.Warnw("[本地私聊] 模型返回空正文，重试一次",
						"round", round, "finish_reason", resp.FinishReason,
						"reasoning_preview", types.Truncate(resp.ReasoningContent, 120))
					return agentcore.StepDecision{
						Action: agentcore.StepRetry,
						Messages: []llm.ChatMessage{{
							Role:    "user",
							Content: "（你上一条回复为空）请直接输出你要对用户说的话，不要再调用工具。",
						}},
					}
				}
				lastErr = fmt.Errorf("模型返回空正文（finish_reason=%s）", resp.FinishReason)
				logger.Sugar.Warnw("[本地私聊] 模型连续返回空正文，进入收尾",
					"round", round, "finish_reason", resp.FinishReason)
				return agentcore.StepDecision{Action: agentcore.StepFinish, Reason: agentcore.StopError}
			}
			lastAssistant = content
			return agentcore.StepDecision{Action: agentcore.StepFinish, Reason: agentcore.StopCompleted}
		}

		hasWait := false
		for _, call := range resp.ToolCalls {
			if call.Function.Name == "wait" {
				hasWait = true
				break
			}
		}
		if hasWait && len(resp.ToolCalls) > 1 {
			msgs := []llm.ChatMessage{llm.NewAssistantToolCalls(resp.Content, resp.ToolCalls)}
			for _, pending := range resp.ToolCalls {
				msgs = append(msgs, llm.NewToolMessage(pending.ID, pending.Function.Name, "wait 必须单独调用，不能与其他工具同时调用；请重新选择。"))
			}
			return agentcore.StepDecision{Action: agentcore.StepRetry, Messages: msgs}
		}
		return agentcore.StepDecision{Action: agentcore.StepProceed}
	}

	// —— 工具执行：特殊工具（tool_search / wait / 记忆 / 办公区 / 心灵）在这里分流 ——
	execute := func(runCtx context.Context, call llm.ToolCall, round int) (string, error) {
		stepHadTools = true
		if call.Function.Name == "work_task" {
			taskToolCalled = true
		}
		if toolCalls >= maxToolCalls {
			logger.Sugar.Warnw("[本地私聊] 工具调用次数达到上限",
				"round", round, "tool_calls", toolCalls, "max_tool_calls", maxToolCalls,
				"tool", call.Function.Name)
			guardAborted = true
			return "本次工具调用因额度或循环保护未执行；请基于已有信息继续。", nil
		}
		toolCalls++
		args, parseErr := parsePrivateToolArgs(call.Function.Arguments)
		if parseErr != nil {
			msg := "参数解析失败: " + parseErr.Error()
			toolNotes = append(toolNotes, msg)
			return msg, nil
		}

		if call.Function.Name == "tool_search" {
			toolSearchCalled = true
			calledTools["tool_search"] = true
			searchStarted := time.Now()
			query, _ := args["query"].(string)
			group, _ := args["group"].(string)
			limit := privateIntArg(args["limit"])
			var matched, newly []string
			if strings.TrimSpace(group) != "" {
				matched, newly = toolSet.switchGroup(group)
			} else {
				matched, newly = toolSet.discover(query, limit)
			}
			// S2：场景组/发现结果必须立刻反映到本轮 toolDefs，
			// 包括下面"直接查办公区"的提前返回分支。
			toolDefs = toolSet.llmDefinitions()
			evictNotice := ""
			if evicted := toolSet.takeEvicted(); len(evicted) > 0 {
				evictNotice = "（可见工具已满，已按 LRU 收起：" + strings.Join(evicted, "、") + "）"
			}
			resultText := ""
			switch {
			case len(matched) == 0 && strings.TrimSpace(group) != "":
				resultText = "没有找到场景组“" + group + "”。可用组：life / office / psyche / memory。"
			case len(matched) == 0:
				resultText = fmt.Sprintf("没有找到与“%s”匹配的工具。可以换用工具名或功能关键词再试。", query)
			case len(newly) < len(matched):
				resultText = "本轮可用工具已到上限，已加入：" + strings.Join(newly, "、") + "。其余工具请下一轮再查。" + evictNotice
			case strings.TrimSpace(group) != "":
				resultText = "已加入场景组 " + group + "：" + strings.Join(newly, "、") + "。请现在调用需要的工具。" + evictNotice
			default:
				resultText = "已加入本轮可用工具：" + strings.Join(newly, "、") + "。请现在调用需要的工具。" + evictNotice
			}
			toolNotes = append(toolNotes, resultText)
			if strings.TrimSpace(group) != "" {
				session.SetDiscoveredTools(newly)
			} else {
				session.MarkToolsDiscovered(newly)
			}
			// 用户问"当前办公区在哪"时，直接查办公区，别让弱模型误派成 work_task。
			if strings.EqualFold(strings.TrimSpace(group), "office") && privateWantsOfficeWorkspaceQuery(first.modelContent()) {
				officeText, _ := bot.privateOfficeToolResult("")
				officeAnswer = "当前办公区是：" + bot.privateOfficeWorkspace()
				toolNotes = append(toolNotes, officeText)
				if cfg.ShowToolTrace {
					session.AddToolTrace(webui.LocalChatToolTrace{
						Name:       "office_workspace",
						Arguments:  "{}",
						Result:     officeText,
						DurationMs: 0,
						Success:    true,
					})
				}
				return resultText + "\n" + officeText, nil
			}
			if cfg.ShowToolTrace {
				session.AddToolTrace(webui.LocalChatToolTrace{
					Name:       "tool_search",
					Arguments:  types.Truncate(call.Function.Arguments, 300),
					Result:     resultText,
					DurationMs: time.Since(searchStarted).Milliseconds(),
					Success:    len(matched) > 0,
				})
			}
			if len(newly) > 0 {
				lastDiscovered = append([]string{}, newly...)
				session.MarkToolsDiscovered(newly)
			}
			logger.Sugar.Infow("[本地私聊] 工具发现",
				"round", round, "query", query,
				"matched", strings.Join(matched, ","),
				"newly", strings.Join(newly, ","),
				"visible", len(toolDefs), "deferred", len(toolSet.deferred))
			return resultText, nil
		}
		// 模型直接点名了未展示的工具：按需加入本轮，不因为没先 search 就失败。
		if _, ok := toolSet.promote(call.Function.Name); ok {
			session.MarkToolsDiscovered([]string{call.Function.Name})
			toolDefs = toolSet.llmDefinitions()
			logger.Sugar.Infow("[本地私聊] 工具按需加入",
				"round", round, "tool", call.Function.Name, "visible", len(toolDefs))
		}
		if call.Function.Name == "wait" {
			calledTools["wait"] = true
			seconds := privateWaitSeconds(args, cfg)
			reason, _ := args["reason"].(string)
			started := time.Now()
			wakeReason, wakeInputs, _, waitErr := session.Wait(runCtx, seconds, reason)
			if waitErr != nil {
				if waitErr == errPrivateWaitLimit {
					guardAborted = true
					if cfg.ShowToolTrace {
						session.AddToolTrace(webui.LocalChatToolTrace{
							Name:       "wait",
							Arguments:  fmt.Sprintf("seconds=%d reason=%s", seconds, reason),
							Result:     "连续等待已达上限",
							DurationMs: time.Since(started).Milliseconds(),
							Success:    false,
						})
					}
					toolNotes = append(toolNotes, "连续等待已达上限")
					return "连续等待已达上限，本轮不再等待；请直接回复或结束本轮。", nil
				}
				abortErr = waitErr
				return "", waitErr
			}
			resultText := buildPrivateWaitResult(reason, time.Since(started), wakeReason)
			toolNotes = append(toolNotes, resultText)
			if cfg.ShowToolTrace {
				session.AddToolTrace(webui.LocalChatToolTrace{
					Name:       "wait",
					Arguments:  fmt.Sprintf("seconds=%d reason=%s", seconds, reason),
					Result:     resultText,
					DurationMs: time.Since(started).Milliseconds(),
					Success:    true,
				})
			}
			for _, input := range wakeInputs {
				bot.appendPrivateUserMessage(session, input)
				stepWake = append(stepWake, llm.ChatMessage{Role: "user", Content: input.modelContent()})
			}
			return resultText, nil
		}

		if reason, blocked := privatePluginBlockReason(call.Function.Name); blocked {
			resultText := "该工具在本地聊天不可用：" + reason + "。请不要重复调用。"
			toolNotes = append(toolNotes, resultText)
			if cfg.ShowToolTrace {
				session.AddToolTrace(webui.LocalChatToolTrace{
					Name:       call.Function.Name,
					Arguments:  types.Truncate(call.Function.Arguments, 300),
					Result:     resultText,
					DurationMs: 0,
					Success:    false,
				})
			}
			return resultText, nil
		}

		if call.Function.Name == "forget_memory" {
			calledTools["forget_memory"] = true
			started := time.Now()
			confirmed := privateConfirmArg(args["confirm"])
			resultText := ""
			success := false
			if !confirmed {
				resultText = "忘记长期记忆需要明确确认：请用 confirm=true 再调用一次。"
			} else {
				text, err := bot.forgetLocalMemory(session)
				if err != nil {
					resultText = "忘记长期记忆失败: " + err.Error()
				} else {
					resultText = text
					success = true
					session.ResetWaitCount()
				}
			}
			toolNotes = append(toolNotes, resultText)
			if cfg.ShowToolTrace {
				session.AddToolTrace(webui.LocalChatToolTrace{
					Name:       "forget_memory",
					Arguments:  "confirm=" + fmt.Sprintf("%t", confirmed),
					Result:     resultText,
					DurationMs: time.Since(started).Milliseconds(),
					Success:    success,
				})
			}
			return resultText, nil
		}

		if call.Function.Name == "office_workspace" {
			calledTools["office_workspace"] = true
			started := time.Now()
			workspace, _ := args["workspace"].(string)
			resultText, success := bot.privateOfficeToolResult(workspace)
			if success && strings.TrimSpace(workspace) != "" {
				toolSet.bctx.OfficeWorkspace = bot.privateOfficeWorkspace()
			}
			toolNotes = append(toolNotes, resultText)
			if cfg.ShowToolTrace {
				session.AddToolTrace(webui.LocalChatToolTrace{
					Name:       "office_workspace",
					Arguments:  types.Truncate(call.Function.Arguments, 300),
					Result:     resultText,
					DurationMs: time.Since(started).Milliseconds(),
					Success:    success,
				})
			}
			return resultText, nil
		}

		if call.Function.Name == "forum_agent" && bot.privateForumRunner != nil {
			calledTools["forum_agent"] = true
			instruction, _ := args["instruction"].(string)
			instruction = strings.TrimSpace(instruction)
			if instruction == "" {
				instruction = strings.TrimSpace(first.modelContent())
			}
			started := time.Now()
			report, ferr := bot.privateForumRunner(runCtx, instruction)
			success := ferr == nil
			resultText := ""
			if !success {
				resultText = "论坛智能体调用失败：" + ferr.Error()
			} else {
				resultText = strings.TrimSpace(report)
				if resultText == "" {
					resultText = "论坛智能体这次没有带回结果。"
				}
				resultText = "论坛智能体的执行报告（请用你自己的话转述，不要提“论坛智能体”这个名字）：\n" + resultText
			}
			toolNotes = append(toolNotes, resultText)
			if cfg.ShowToolTrace {
				session.AddToolTrace(webui.LocalChatToolTrace{
					Name:       "forum_agent",
					Arguments:  types.Truncate(instruction, 300),
					Result:     types.Truncate(resultText, 300),
					DurationMs: time.Since(started).Milliseconds(),
					Success:    success,
				})
			}
			tool.RecordToolCallEvent(&processedMsg.OriginalMessage, session.turnID, call.ID, call.Function.Name, call.Function.Arguments, round)
			tool.RecordToolResultEvent(&processedMsg.OriginalMessage, session.turnID, call.ID, call.Function.Name, success, resultText, started, round)
			logger.Sugar.Infow("[本地私聊] 论坛智能体已执行",
				"success", success, "chars", len([]rune(resultText)))
			return resultText, nil
		}

		if strings.HasPrefix(call.Function.Name, "psyche_") {
			calledTools[call.Function.Name] = true
			started := time.Now()
			resultText := privateRunPsycheAction(runCtx, bot, call.Function.Name, args)
			success := !strings.HasPrefix(resultText, "失败")
			toolNotes = append(toolNotes, resultText)
			if cfg.ShowToolTrace {
				session.AddToolTrace(webui.LocalChatToolTrace{
					Name:       call.Function.Name,
					Arguments:  types.Truncate(call.Function.Arguments, 300),
					Result:     resultText,
					DurationMs: time.Since(started).Milliseconds(),
					Success:    success,
				})
			}
			logger.Sugar.Infow("[本地私聊] 心灵动作",
				"round", round, "tool", call.Function.Name,
				"success", success, "duration_ms", time.Since(started).Milliseconds())
			return resultText, nil
		}

		count, cached := guard.check(call.Function.Name, args)
		if count >= 3 {
			logger.Sugar.Warnw("[本地私聊] 重复工具调用中止",
				"round", round, "tool", call.Function.Name, "count", count,
				"args", types.Truncate(call.Function.Arguments, 120))
			msg := fmt.Sprintf("工具 %s 用相同参数已重复调用 %d 次且没有新结果，本次已停止；请换工具或直接回复。", call.Function.Name, count)
			toolNotes = append(toolNotes, msg)
			guardAborted = true
			return msg, nil
		}
		if count == 2 {
			logger.Sugar.Warnw("[本地私聊] 重复工具调用命中缓存",
				"round", round, "tool", call.Function.Name, "count", count,
				"args", types.Truncate(call.Function.Arguments, 120))
			msg := fmt.Sprintf("工具 %s 用相同参数已调用过；本次不重复执行。上次结果：%s", call.Function.Name, cached)
			toolNotes = append(toolNotes, msg)
			return msg, nil
		}
		if failures[call.Function.Name] >= 3 {
			logger.Sugar.Warnw("[本地私聊] 工具连续失败跳过",
				"round", round, "tool", call.Function.Name,
				"failures", failures[call.Function.Name])
			msg := fmt.Sprintf("工具 %s 连续失败次数过多，本次已跳过；请换工具或直接回复。", call.Function.Name)
			toolNotes = append(toolNotes, msg)
			return msg, nil
		}

		calledTools[call.Function.Name] = true
		// 用户在本轮明确写了 language=ja/zh/en 时，覆盖模型自己填的 auto，
		// 避免弱模型把"用日语"听成默认偏好。
		if call.Function.Name == "send_voice" {
			if language := privateVoiceLanguageOverride(first.modelContent()); language != "" {
				args["language"] = language
			}
		}
		toolStarted := time.Now()
		// P2 影子写入：与群聊同一套 tool_call/tool_result 事件。
		tool.RecordToolCallEvent(&processedMsg.OriginalMessage, session.turnID, call.ID, call.Function.Name, call.Function.Arguments, round)
		toolCtx, cancel := context.WithTimeout(runCtx, toolTimeout)
		runToolCtx := *toolSet.bctx
		runToolCtx.Ctx = toolCtx
		results, execErr := bot.toolExecutor.ExecuteToolsWithNameCtx(&runToolCtx, &types.DecisionResult{}, processedMsg, call.Function.Name, args)
		cancel()
		resultText := privateToolResultText(results, execErr)
		success := execErr == nil && toolResultsSucceeded(results)
		if success {
			session.ResetWaitCount()
			failures[call.Function.Name] = 0
		} else {
			failures[call.Function.Name]++
		}
		durationMs := time.Since(toolStarted).Milliseconds()
		rawResultChars := len([]rune(resultText))
		inlineText, compressed := privateCompactToolResult(resultText, cfg.ToolResultInlineChars)
		logger.Sugar.Infow("[本地私聊] 工具调用",
			"round", round,
			"tool", call.Function.Name,
			"args", types.Truncate(call.Function.Arguments, 300),
			"result", types.Truncate(resultText, 300),
			"result_raw_chars", rawResultChars,
			"result_inline_chars", len([]rune(inlineText)),
			"result_compressed", compressed,
			"inline_limit", cfg.ToolResultInlineChars,
			"duration_ms", durationMs,
			"success", success)
		if cfg.ShowToolTrace {
			session.AddToolTrace(webui.LocalChatToolTrace{
				Name:       call.Function.Name,
				Arguments:  types.Truncate(call.Function.Arguments, 300),
				Result:     types.Truncate(resultText, 300),
				DurationMs: durationMs,
				Success:    success,
			})
		}
		tool.RecordToolResultEvent(&processedMsg.OriginalMessage, session.turnID, call.ID, call.Function.Name, success, inlineText, toolStarted, round)
		toolNotes = append(toolNotes, fmt.Sprintf("%s: %s", call.Function.Name, inlineText))
		guard.record(call.Function.Name, args, inlineText)
		if failures[call.Function.Name] >= 2 {
			roundNotices = append(roundNotices, fmt.Sprintf("工具 %s 已连续失败 %d 次；请换一种方法或直接回复。", call.Function.Name, failures[call.Function.Name]))
		}
		return inlineText, nil
	}

	onStepEnd := func(step int, messages []llm.ChatMessage) agentcore.StepDecision {
		tool.RecordStepEndEvent(&processedMsg.OriginalMessage, session.turnID, step)
		// 本步刚追加的 tool 消息是消息尾部连续的一段；记下位置用于后续折叠。
		end := len(messages)
		start := end
		for start > 0 && messages[start-1].Role == "tool" {
			start--
		}
		if start < end {
			batch := make([]int, 0, end-start)
			for i := start; i < end; i++ {
				batch = append(batch, i)
			}
			roundToolIdx = append(roundToolIdx, batch)
		}
		bot.foldPrivateToolResults(messages, roundToolIdx, cfg.ToolResultKeepRounds)
		if guardAborted {
			return agentcore.StepDecision{Action: agentcore.StepFinish, Reason: agentcore.StopGuard}
		}
		if abortErr != nil {
			return agentcore.StepDecision{Action: agentcore.StepFinish, Reason: agentcore.StopError}
		}
		if !stepHadTools {
			return agentcore.StepDecision{}
		}
		var inject []llm.ChatMessage
		// wait 唤醒带回的用户输入紧跟在工具结果后面。
		if len(stepWake) > 0 {
			inject = append(inject, stepWake...)
			stepWake = nil
		}
		if len(roundNotices) > 0 {
			inject = append(inject, llm.ChatMessage{Role: "user", Content: strings.Join(roundNotices, "\n")})
			roundNotices = nil
		}
		steerInputs := session.TakeSteer()
		if len(steerInputs) > 0 {
			steerText := buildPrivateSteerInput(steerInputs)
			if steerText != "" {
				for _, input := range steerInputs {
					bot.appendPrivateUserMessage(session, input)
				}
				inject = append(inject, llm.ChatMessage{Role: "user", Content: steerText})
				logger.Sugar.Infow("[本地私聊] steer 注入",
					"round", step, "count", len(steerInputs),
					"preview", types.Truncate(steerText, 160))
			}
		}
		if len(inject) > 0 {
			return agentcore.StepDecision{Action: agentcore.StepRetry, Messages: inject}
		}
		return agentcore.StepDecision{}
	}

	// —— 机械循环 ——
	// 工具额度由 maxToolCalls + guardAborted 策略管（要回灌提示并中止本步），这里不设上限。
	turn, turnErr := agentcore.RunTurn(ctx, provider, messages, toolDefs, execute, agentcore.TurnOptions{
		MaxSteps:     maxRounds,
		MaxTools:     -1,
		StepTimeout:  privateModelStepTimeout,
		ResolveTools: func(int) []llm.ToolDefinition { return toolDefs },
		OnStepStart:  onStepStart,
		OnResponse:   onResponse,
		OnStepEnd:    onStepEnd,
	})
	nextRound = turn.Steps + 1
	stopReason := turn.StopReason
	// RunTurn 内部追加的 assistant/tool 消息要带回本轮上下文，收尾器才看得到真实执行过程。
	messages = turn.Messages
	if turnErr != nil {
		lastErr = turnErr
		logger.Sugar.Warnw("私聊工具循环模型调用失败，转为最终回复", "error", turnErr)
	}
	if abortErr != nil {
		return "", stopReason, abortErr
	}

	logger.Sugar.Infow("[本地私聊] 工具循环结束",
		"rounds", nextRound-1, "max_rounds", maxRounds,
		"tool_calls", toolCalls, "max_tool_calls", maxToolCalls,
		"guard_aborted", guardAborted,
		"has_assistant_text", strings.TrimSpace(lastAssistant) != "",
		"last_error", privateErrorText(lastErr))

	// 回合已被取消/超时：直接向上返回 ctx 错误，让内核把状态记为 cancelled，
	// 不再走收尾与兜底（否则会把取消伪装成 completed 空回复）。
	if ctxErr := ctx.Err(); ctxErr != nil {
		logger.Sugar.Warnw("[本地私聊] 回合已取消，跳过收尾", "error", ctxErr)
		return "", stopReason, ctxErr
	}

	finalText, usable := privateReplyUsable(lastAssistant)
	if !usable {
		logger.Sugar.Infow("[本地私聊] 无可用正文，进入收尾", "fallback", "finalizer")
		finalText = bot.finalizePrivateReply(ctx, provider, messages, session, processedMsg, history, toolNotes, lastErr)
	}
	finalText = bot.cleanPrivateReply(finalText)
	finalText = privateStripSystemPrefix(finalText)
	if officeAnswer != "" && !strings.Contains(finalText, bot.privateOfficeWorkspace()) {
		finalText = officeAnswer
	}
	finalText, usable = privateReplyUsable(finalText)
	if usable && hasImage && imageDesc != "" && privateImageStall(finalText) {
		finalText = "我看到图片里是：" + imageDesc
		logger.Sugar.Warnw("[本地私聊] 图片回复仍是等待话术，改用图片描述", "fallback", "image_description")
	}
	if !usable {
		finalText = privateEmptyFallback
		logger.Sugar.Warnw("[本地私聊] 收尾仍为空，使用静态兜底", "fallback", "static")
	}
	// 语音回复限长：超过上限按句截断，不把半句话送进 TTS。
	if voiceReq := toolSet.bctx.Voice; voiceReq != nil && voiceReq.Requested {
		finalText = bot.voiceOutput.LimitText(finalText, voiceReq)
		// 去掉模型自带的"(语音)"标记；真正语音时统一用 [语音：...] 表示。
		finalText = stripVoiceMarkers(finalText)
	}
	// send_voice 只记录意图；等最终回复文本出来后再合成。
	// 语音成功时，落库/推送给前端的是 [语音：...] 表示，原文字不再作为该条消息发出；
	// 合成失败则 voiceMessage 为空，保持原文。
	// 消息时间取音频真正落盘就绪的时刻；语音失败回退文字时仍用文本就绪时刻。
	textReadyAt := time.Now()
	replyMs := textReadyAt.Sub(turnStarted).Milliseconds()
	voiceStarted := time.Now()
	voiceMessage, voiceReadyAt := bot.attachLocalVoice(ctx, session, finalText, toolSet.bctx.Voice, turnStarted)
	replyAt := textReadyAt
	if voiceMessage != "" && !voiceReadyAt.IsZero() {
		replyAt = voiceReadyAt
	}
	replyText := voiceReplyContent(finalText, voiceMessage)
	// SSE 与落库共用同一个清洗后的值，避免"看到的"和"刷新后的"不一致。
	if cleaned, usable := privateReplyUsable(replyText); usable {
		replyText = cleaned
	}
	voiceAttachMs := time.Since(voiceStarted).Milliseconds()
	logger.Sugar.Infow("[本地私聊] 语音分段时间",
		"reply_ms", replyMs, "voice_attach_ms", voiceAttachMs,
		"voice_requested", toolSet.bctx.Voice != nil && toolSet.bctx.Voice.Requested,
		"voice_message", voiceMessage != "")
	bot.appendPrivateAssistantMessage(session, replyText, session.TurnAttachments(), replyAt)
	session.chat.UpdateActiveTime()
	session.chat.TrimLocalMessages(cfg.ContextMessages)
	logger.Sugar.Infow("[本地私聊] 回合结束",
		"rounds_used", nextRound-1,
		"tool_calls", toolCalls,
		"reply_len", len([]rune(replyText)),
		"reply_preview", types.Truncate(replyText, 200))
	return replyText, stopReason, nil
}

// privateModelStepTimeout 单次模型调用上限（文档 §6 约定 120s）。
const privateModelStepTimeout = 120 * time.Second

// privateChatExCtx 与工具循环的单步调用相同，给收尾请求独立的超时上限。
func privateChatExCtx(ctx context.Context, provider llm.LLMProvider, messages []llm.ChatMessage) (*llm.ChatResponse, error) {
	stepCtx, cancel := context.WithTimeout(ctx, privateModelStepTimeout)
	defer cancel()
	return llm.ChatExWithContext(stepCtx, provider, messages)
}

func (bot *ChatBot) privateAgentProvider(pool string) (llm.ToolCallingProvider, bool) {
	if bot.privateAgentProviderOverride != nil {
		return bot.privateAgentProviderOverride(pool)
	}
	if strings.TrimSpace(pool) == "" {
		pool = "tool_use"
	}
	var provider llm.LLMProvider = llm.NewRandomModelProvider(pool)
	fc, ok := provider.(llm.ToolCallingProvider)
	return fc, ok
}

const privateEmptyFallback = "刚才没生成出可读的回复，你再跟我说一句好吗？"

func (bot *ChatBot) finalizePrivateReply(ctx context.Context, provider llm.ToolCallingProvider, messages []llm.ChatMessage, session *privateChatSession, processedMsg *platform.ProcessedMessage, history []llm.ChatMessage, toolNotes []string, lastErr error) string {
	if err := ctx.Err(); err != nil {
		logger.Sugar.Warnw("[本地私聊] 收尾被取消，不生成回复", "fallback", "cancelled")
		return ""
	}
	finalMessages := append([]llm.ChatMessage{}, messages...)
	finalMessages = appendPrivateFinalInstruction(finalMessages, privateFinalInstruction)

	// 同一模型直出：优先复用当前工具循环的模型，避免收尾多一次切换。
	if resp, err := privateChatExCtx(ctx, provider, finalMessages); err == nil && resp != nil {
		if content, usable := privateReplyUsable(resp.Content); usable {
			logger.Sugar.Infow("[本地私聊] 收尾完成",
				"path", "same_model", "chars", len([]rune(content)),
				"prompt_tokens", resp.PromptTokens, "completion_tokens", resp.CompletionTokens)
			return content
		}
	}

	// 同一模型直出为空/异常时，按 finalizer_pool 选择收尾池。
	// replyer 表示复用回复器（人设与后处理）；其他名字按模型任务池解析。
	cfg := bot.config.LocalChat
	finalizerPool := strings.TrimSpace(cfg.FinalizerPool)
	if finalizerPool == "" {
		finalizerPool = "replyer"
	}
	agentPool := strings.TrimSpace(cfg.AgentPool)
	if finalizerPool != "replyer" && finalizerPool != agentPool {
		if fp, ok := bot.privateFinalizerProvider(finalizerPool); ok {
			if resp, err := privateChatExCtx(ctx, fp, finalMessages); err == nil && resp != nil {
				if content, usable := privateReplyUsable(resp.Content); usable {
					logger.Sugar.Infow("[本地私聊] 收尾完成",
						"path", "finalizer_pool", "pool", finalizerPool,
						"chars", len([]rune(content)),
						"prompt_tokens", resp.PromptTokens, "completion_tokens", resp.CompletionTokens)
					return content
				}
			} else if err != nil {
				logger.Sugar.Warnw("[本地私聊] 收尾池调用失败，回退回复器", "pool", finalizerPool, "error", err)
			}
		}
	}

	toolContext := ""
	if len(toolNotes) > 0 {
		toolContext = "工具结果：\n" + strings.Join(toolNotes, "\n")
	}
	decision := &types.DecisionResult{
		ReplyNeeded: true,
		Actions:     []string{"reply"},
		DidAction:   len(toolNotes) > 0,
	}
	fallback, err := bot.generatePrivateFallbackReply(ctx, session, processedMsg, history, toolContext, decision)
	if err != nil {
		logger.Sugar.Warnw("[本地私聊] 私聊兜底失败",
			"pool", finalizerPool, "last_error", privateErrorText(lastErr), "error", err)
		return privateEmptyFallback
	}
	fallback, usable := privateReplyUsable(fallback)
	if !usable {
		logger.Sugar.Warnw("[本地私聊] 私聊兜底为空", "pool", finalizerPool)
		return privateEmptyFallback
	}
	logger.Sugar.Infow("[本地私聊] 收尾完成",
		"path", "private_fallback", "pool", finalizerPool, "chars", len([]rune(fallback)))
	return fallback
}

func (bot *ChatBot) privateFinalizerProvider(pool string) (llm.ToolCallingProvider, bool) {
	if bot.privateFinalizerProviderOverride != nil {
		return bot.privateFinalizerProviderOverride(pool)
	}
	return bot.privateAgentProvider(pool)
}

func appendPrivateFinalInstruction(messages []llm.ChatMessage, instruction string) []llm.ChatMessage {
	if len(messages) > 0 && messages[len(messages)-1].Role == "user" {
		messages[len(messages)-1].Content = strings.TrimSpace(messages[len(messages)-1].Content) + "\n\n" + instruction
		return messages
	}
	return append(messages, llm.ChatMessage{Role: "user", Content: instruction})
}

// 私聊独立的篇幅上限：不复用群聊 replyGenerator 的 500 字/3 句口径。
const (
	privateReplyMaxLen       = 900
	privateReplyMaxSentences = 6
)

// cleanPrivateReply 用私聊自己的上限清洗模型输出；整条无意义复读时返回空串，
// 由上层使用私聊静态兜底，而不是回退到群聊回复器文案。
func (bot *ChatBot) cleanPrivateReply(text string) string {
	nickname := ""
	if bot != nil && bot.config != nil {
		nickname = strings.TrimSpace(bot.config.Bot.Nickname)
	}
	cleaned, degenerate := expression.Clean(text, expression.CleanOptions{
		MaxLen:       privateReplyMaxLen,
		MaxSentences: privateReplyMaxSentences,
		Nickname:     nickname,
	})
	if degenerate {
		logger.Sugar.Warnw("[本地私聊] 回复整条判定为无意义复读，丢弃", "preview", types.Truncate(text, 80))
		return ""
	}
	return cleaned
}

// generatePrivateFallbackReply 私聊专属兜底：用私聊系统提示与历史直接请求收尾模型，
// 不使用群聊 replyGenerator（那里带着群聊人设与 500 字/3 句截断）。
func (bot *ChatBot) generatePrivateFallbackReply(ctx context.Context, session *privateChatSession, processedMsg *platform.ProcessedMessage, history []llm.ChatMessage, toolContext string, decision *types.DecisionResult) (string, error) {
	if session == nil || session.chat == nil {
		return "", fmt.Errorf("私聊会话不可用")
	}
	provider, ok := bot.privateFinalizerProvider(bot.config.LocalChat.FinalizerPool)
	if !ok {
		return "", fmt.Errorf("私聊收尾模型不可用")
	}
	system := bot.buildPrivateSystemPrompt()
	if summary := strings.TrimSpace(session.chat.ContextSummary); summary != "" {
		system += "\n\n【对话历史摘要】\n" + truncatePrivateRunes(summary, 400)
	}
	if toolContext != "" {
		system += "\n\n" + toolContext
	}
	if bot.emotionalState != nil {
		style := bot.emotionalState.ReplyStyle()
		system += fmt.Sprintf("\n\n【当前情绪】心情：%s；活力：%s；状态：%s；兴致：%s",
			style.Mood, style.Vitality, style.State, style.Interest)
	}
	messages := make([]llm.ChatMessage, 0, len(history)+1)
	messages = append(messages, llm.ChatMessage{Role: "system", Content: system})
	messages = append(messages, history...)
	messages = appendPrivateFinalInstruction(messages, privateFinalInstruction)
	resp, err := privateChatExCtx(ctx, provider, messages)
	if err != nil {
		return "", err
	}
	if resp == nil {
		return "", fmt.Errorf("私聊兜底模型返回空响应")
	}
	return resp.Content, nil
}

func (bot *ChatBot) appendPrivateUserMessage(session *privateChatSession, input *privateChatInput) {
	if session == nil || session.chat == nil || input == nil || strings.TrimSpace(input.modelContent()) == "" {
		return
	}
	message := input.Message
	if message.Timestamp == 0 {
		message.Timestamp = platform.NowMilliseconds()
	}
	pm := &platform.ProcessedMessage{
		OriginalMessage: message,
		Content:         input.modelContent(),
		Timestamp:       message.Timestamp,
	}
	applyPrivateAttachmentMeta(pm, input.Attachments)
	session.chat.SetContext(pm)
	session.chat.UpdateActiveTime()
	bot.savePrivateMessage(session, message, input.Content, "in", input.Attachments, input.Source != "system")
}

// applyPrivateAttachmentMeta 让内存上下文能区分图片/语音/表情，
// 而不是把所有附件都塞进 Images 字段。
func applyPrivateAttachmentMeta(pm *platform.ProcessedMessage, attachments []webui.LocalChatAttachment) {
	if pm == nil {
		return
	}
	for _, att := range attachments {
		url := strings.TrimSpace(att.URL)
		if url == "" {
			continue
		}
		switch att.Kind {
		case "image":
			pm.HasImage = true
			pm.Images = append(pm.Images, url)
			pm.OriginalMessage.HasImage = true
			pm.OriginalMessage.Images = append(pm.OriginalMessage.Images, platform.ImageInfo{URL: url})
		case "emoji":
			pm.HasSticker = true
			pm.OriginalMessage.HasSticker = true
		case "audio":
			pm.HasVoice = true
			pm.VoiceURL = url
			pm.OriginalMessage.HasVoice = true
			pm.OriginalMessage.VoiceURL = url
		}
	}
}

func (bot *ChatBot) savePrivateMessage(session *privateChatSession, message platform.Message, content, direction string, attachments []webui.LocalChatAttachment, ingest bool) {
	if session == nil || session.chat == nil {
		return
	}
	if direction == "out" {
		cleaned, usable := privateReplyUsable(content)
		if !usable {
			logger.Sugar.Warnw("[本地私聊] 拦截空助手消息落库", "fallback", "drop_empty_out")
			return
		}
		content = cleaned
	}
	var mediaURLs []string
	for _, att := range attachments {
		switch att.Kind {
		case "image", "emoji", "audio":
			mediaURLs = append(mediaURLs, att.URL)
		}
	}
	msgID, err := storage.SaveMessageReturningID(storage.MessageRecord{
		MessageID:  message.ID,
		Platform:   "local",
		SenderID:   message.SenderID,
		SenderName: message.SenderName,
		GroupID:    session.sessionID(),
		GroupName:  bot.privateChatStorageName(),
		Content:    content,
		Direction:  direction,
		HasImage:   len(mediaURLs) > 0,
		ImageURLs:  mediaURLs,
		Timestamp:  message.Timestamp,
	})
	if err != nil {
		logger.Sugar.Warnw("[本地私聊] 消息落库失败",
			"session", session.sessionID(), "message_id", message.ID,
			"direction", direction, "error", err)
	} else if ingest {
		bot.ingestStoredMessage(msgID, session.sessionID(), message.SenderID)
	}
}

func (bot *ChatBot) buildPrivateMemoryContext(session *privateChatSession, userID, query string) string {
	if session == nil || session.chat == nil || !bot.config.Memory.Enabled {
		return ""
	}
	cfg := bot.config.LocalChat
	identity := bot.privateIdentitySnapshot()
	wantsRecall := privateWantsMemoryRecall(query)
	var parts []string
	ctx := context.Background()
	mem := bot.memModule
	profile := ""
	// 画像只在用户问到自己或明确回忆时才注入；日常寒暄不把历史事实带成当前话题。
	if mem != nil && (wantsRecall || privateWantsProfile(query)) {
		if raw, err := mem.ProfileCard(ctx, userID, 20); err == nil {
			if raw = strings.TrimSpace(raw); raw != "" {
				profile = raw
				parts = append(parts, "【"+identity.UserAddress+"的画像】\n"+raw)
			}
		}
	}
	facts := ""
	if mem != nil && cfg.MemoryScope == "global_shared" {
		topK := cfg.MemoryTopK
		if topK <= 0 {
			topK = 3
		}
		items, err := mem.Recall(ctx, memory.RecallRequest{
			Query: query, AllScopes: true,
			Kinds: []memory.Kind{memory.KindFact}, TopK: topK,
		})
		if err == nil {
			if raw, _ := mem.RenderLines(ctx, items); strings.TrimSpace(raw) != "" {
				facts = strings.TrimSpace(raw)
				parts = append(parts, "【关于"+identity.UserAddress+"的相关事实】\n"+facts)
			}
		}
	}
	scopeGroup := session.sessionID()
	if cfg.MemoryScope == "global_shared" {
		scopeGroup = ""
	}
	topK := cfg.MemoryTopK
	if topK <= 0 {
		topK = 3
	}
	episodes := ""
	// 经历只在用户明确回忆往事时自动召回；日常寒暄不注入旧任务，
	// 否则弱模型会把无关旧事当成当前话题。
	if mem != nil && wantsRecall {
		req := memory.RecallRequest{
			Query: query, Kinds: []memory.Kind{memory.KindEpisode}, TopK: topK,
		}
		if cfg.MemoryScope == "global_shared" {
			req.AllScopes = true
		} else {
			req.Scope = memory.ScopeFor(session.sessionID(), userID)
		}
		if items, err := mem.Recall(ctx, req); err == nil {
			episodes, _ = mem.RenderLines(ctx, items)
			episodes = strings.TrimSpace(episodes)
		}
	}
	if episodes != "" {
		parts = append(parts, "【和"+identity.UserAddress+"的相关经历】\n"+episodes)
	}
	if len(parts) > 0 {
		// 规则只说"相关才参考"，不列举具体旧话题，避免把这些词当成提示。
		parts = append(parts, "【记忆使用规则】上面内容只在和当前这句话相关时参考；无关的旧事不要主动提起。")
	}
	joined := strings.Join(parts, "\n\n")
	logger.Sugar.Infow("[本地私聊] 记忆上下文",
		"user_id", userID, "memory_scope", cfg.MemoryScope, "scope_group", scopeGroup,
		"wants_recall", wantsRecall,
		"profile_chars", len([]rune(profile)),
		"facts_chars", len([]rune(facts)),
		"episodes_chars", len([]rune(episodes)),
		"context_chars", len([]rune(joined)),
		"context_preview", types.Truncate(joined, 200))
	return joined
}

func (bot *ChatBot) appendPrivateAssistantMessage(session *privateChatSession, content string, attachments []webui.LocalChatAttachment, at time.Time) {
	if session == nil || session.chat == nil {
		return
	}
	content, usable := privateReplyUsable(content)
	if !usable {
		logger.Sugar.Warnw("[本地私聊] 放弃写入空回复", "fallback", "drop_empty_out")
		return
	}
	if at.IsZero() {
		at = time.Now()
	}
	// 助手名字只来自配置人设，和群聊保持一致。
	message := platform.Message{
		ID:         platform.GenerateMessageID(),
		SenderID:   privateLocalBotID,
		SenderName: strings.TrimSpace(bot.config.Bot.Nickname),
		Platform:   "local",
		Timestamp:  at.UnixMilli(),
	}
	session.chat.SetContext(&platform.ProcessedMessage{
		OriginalMessage: message,
		Content:         content,
		Timestamp:       message.Timestamp,
	})
	bot.savePrivateMessage(session, message, content, "out", attachments, true)
	session.setTurnReplyAt(at)
}

// privateReplyUsable 判断一段文本是否是"可读回复"：去掉空白与零宽字符后非空。
// 空回复、纯空白、只有零宽字符的结果一律不落库。
func privateReplyUsable(raw string) (string, bool) {
	cleaned := strings.Map(func(r rune) rune {
		switch r {
		case '\u200b', '\u200c', '\u200d', '\ufeff', '\u2060':
			return -1
		}
		return r
	}, raw)
	cleaned = strings.TrimSpace(cleaned)
	return cleaned, cleaned != ""
}

// privateWantsMemoryRecall 判断用户这句话是否在主动回忆往事。
func privateWantsMemoryRecall(query string) bool {
	markers := []string{"记得", "还记得", "之前", "上次", "以前", "聊过", "回忆", "说过", "记不记得"}
	for _, marker := range markers {
		if strings.Contains(query, marker) {
			return true
		}
	}
	return false
}

// privateStripSystemPrefix 去掉模型复述的“【系统通知】”前缀；通知本身是内部事件，不该出现在给用户的回复里。
func privateStripSystemPrefix(text string) string {
	text = strings.TrimSpace(text)
	for _, prefix := range []string{"【系统通知】", "[系统通知]"} {
		text = strings.TrimSpace(strings.TrimPrefix(text, prefix))
	}
	return text
}

// privateImageStall 判断回复是不是"只说不做"的等待话术。
func privateImageStall(content string) bool {
	markers := []string{"正在分析", "稍等", "请等", "让我看看", "我看看", "马上", "稍后"}
	for _, marker := range markers {
		if strings.Contains(content, marker) {
			return true
		}
	}
	return false
}

// localPsycheActions 心灵模块提供给本地“本体”的动作入口；由 *psyche.Watcher 实现。
type localPsycheActions interface {
	WatchForLocal(ctx context.Context, input string, random bool) (string, error)
	ListenForLocal(ctx context.Context, input string, random bool) (string, error)
	ThinkForLocal(ctx context.Context, sourceGroup string) (string, error)
	DiaryForLocal(ctx context.Context, manual bool) (string, error)
}

// privateExecuteDirect 代执行点名工具：本地专属工具走自己的入口，其余走内置执行器。
func (bot *ChatBot) privateExecuteDirect(ctx context.Context, toolSet *privateToolSet, processedMsg *platform.ProcessedMessage, name string, args map[string]any, timeout time.Duration) (string, bool) {
	if strings.HasPrefix(name, "psyche_") {
		result := privateRunPsycheAction(ctx, bot, name, args)
		return result, !strings.HasPrefix(result, "失败")
	}
	if name == "office_workspace" {
		workspace, _ := args["workspace"].(string)
		result, ok := bot.privateOfficeToolResult(workspace)
		if ok && strings.TrimSpace(workspace) != "" {
			toolSet.bctx.OfficeWorkspace = bot.privateOfficeWorkspace()
		}
		return result, ok
	}
	toolCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	runCtx := *toolSet.bctx
	runCtx.Ctx = toolCtx
	results, err := bot.toolExecutor.ExecuteToolsWithNameCtx(&runCtx, &types.DecisionResult{}, processedMsg, name, args)
	return privateToolResultText(results, err), err == nil && toolResultsSucceeded(results)
}

// privatePsycheScope 本次本地会话的 scope，心灵派出的办公任务结果按这个回投。
func (bot *ChatBot) privatePsycheScope() string {
	if bot == nil {
		return "local:"
	}
	if session := bot.getPrivateChatSession(); session != nil {
		if id := strings.TrimSpace(session.sessionID()); id != "" {
			return "local:" + id
		}
	}
	return "local:"
}

// privateRunPsycheAction 执行本体触发的心灵动作，把结果整理成给模型看的一段话。
func privateRunPsycheAction(parent context.Context, bot *ChatBot, name string, args map[string]any) string {
	actions, ok := bot.psycheProvider.(localPsycheActions)
	if !ok {
		return "失败：心灵模块未启用或没有提供动作入口。"
	}
	timeout := 120 * time.Second
	if name == "psyche_watch" || name == "psyche_listen" {
		timeout = 240 * time.Second
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	switch name {
	case "psyche_watch":
		target, _ := args["target"].(string)
		random, _ := args["random"].(bool)
		if strings.TrimSpace(target) == "" {
			random = true
		}
		result, err := actions.WatchForLocal(ctx, target, random)
		if err != nil {
			return "失败：" + err.Error()
		}
		return result
	case "psyche_listen":
		query, _ := args["query"].(string)
		random, _ := args["random"].(bool)
		if strings.TrimSpace(query) == "" {
			random = true
		}
		result, err := actions.ListenForLocal(ctx, query, random)
		if err != nil {
			return "失败：" + err.Error()
		}
		return result
	case "psyche_think":
		result, err := actions.ThinkForLocal(ctx, bot.privatePsycheScope())
		if err != nil {
			return "失败：" + err.Error()
		}
		return result
	case "psyche_diary":
		result, err := actions.DiaryForLocal(ctx, true)
		if err != nil {
			return "失败：" + err.Error()
		}
		return result
	default:
		return "失败：未知的心灵动作。"
	}
}

// privateWantsOfficeWorkspaceQuery 判断用户是不是在问"当前办公区在哪"，不要误派成办公任务。
func privateWantsOfficeWorkspaceQuery(content string) bool {
	if !strings.Contains(content, "办公区") {
		return false
	}
	for _, marker := range []string{"哪个", "哪里", "当前", "查看", "在哪", "是啥"} {
		if strings.Contains(content, marker) {
			return true
		}
	}
	return false
}

// privateWantsProfile 判断用户是否在问到自己，需要参考画像。
func privateWantsProfile(query string) bool {
	markers := []string{"我是谁", "我叫什么", "我的事", "我喜欢", "你记得我", "了解我", "我这个人"}
	for _, marker := range markers {
		if strings.Contains(query, marker) {
			return true
		}
	}
	return false
}

// privateReplyRepeats 检测回复是否与最近的助手消息高度重复。
// 门槛按"共同片段 + 覆盖率"双条件，并跳过短回复，避免把正常寒暄误判成复读。
func privateReplyRepeats(content string, history []llm.ChatMessage) bool {
	trimmed := strings.TrimSpace(content)
	length := len([]rune(trimmed))
	if length < 14 {
		return false
	}
	seen := 0
	for i := len(history) - 1; i >= 0 && seen < 2; i-- {
		if history[i].Role != "assistant" {
			continue
		}
		seen++
		previous := len([]rune(strings.TrimSpace(history[i].Content)))
		if previous == 0 {
			continue
		}
		common := longestCommonSubstringRunes(trimmed, history[i].Content)
		shorter := length
		if previous < shorter {
			shorter = previous
		}
		if common >= 8 && common*3 >= shorter {
			return true
		}
	}
	return false
}

// privateCompactToolResult 把超长工具结果压成"开头要点 + 结尾要点"，
// 只让压缩后的版本进入上下文，原始长度留在日志里。
func privateCompactToolResult(text string, limit int) (string, bool) {
	if limit <= 0 {
		limit = 600
	}
	cleaned := strings.TrimSpace(text)
	runes := []rune(cleaned)
	if len(runes) <= limit {
		return cleaned, false
	}
	// JSON 结果按字段摘要，避免只截到开头一串内部字段，把真正有用的信息丢掉。
	if summary, ok := privateJSONSummary(cleaned, limit); ok {
		return summary, true
	}
	out, _ := agentcore.TruncateObservation(cleaned, limit, 0.75, "")
	return out, true
}

// privateJSONSummary 把 JSON 工具结果压成字段摘要：丢掉预算/调试类字段，
// 数组只保留长度和第一条，保证弱模型看到的是"发生了什么"。
func privateJSONSummary(raw string, limit int) (string, bool) {
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw), &obj); err != nil || len(obj) == 0 {
		return "", false
	}
	skip := map[string]bool{
		"budget": true, "usage": true, "debug": true, "raw": true,
		"meta": true, "trace": true, "bili_events": true,
	}
	priority := func(key string) int {
		switch key {
		case "recent_details", "status", "state", "activity", "title", "summary", "result", "reply":
			return 0
		}
		return 1
	}
	keys := make([]string, 0, len(obj))
	for key := range obj {
		if skip[key] {
			continue
		}
		keys = append(keys, key)
	}
	sort.SliceStable(keys, func(i, j int) bool {
		if priority(keys[i]) != priority(keys[j]) {
			return priority(keys[i]) < priority(keys[j])
		}
		return keys[i] < keys[j]
	})
	lines := make([]string, 0, len(keys))
	for _, key := range keys {
		switch value := obj[key].(type) {
		case []any:
			if len(value) == 0 {
				continue
			}
			first, _ := json.Marshal(value[0])
			lines = append(lines, fmt.Sprintf("%s（%d 条）：%s", key, len(value), truncatePrivateRunes(string(first), 180)))
		case map[string]any:
			compact, _ := json.Marshal(value)
			lines = append(lines, key+"："+truncatePrivateRunes(string(compact), 180))
		case string:
			if strings.TrimSpace(value) == "" {
				continue
			}
			lines = append(lines, key+"："+truncatePrivateRunes(value, 120))
		default:
			lines = append(lines, fmt.Sprintf("%s：%v", key, value))
		}
	}
	if len(lines) == 0 {
		return "", false
	}
	return truncatePrivateRunes(strings.Join(lines, "\n"), limit), true
}

func privateIntArg(value any) int {
	switch v := value.(type) {
	case float64:
		return int(v)
	case int:
		return v
	case json.Number:
		if parsed, err := v.Int64(); err == nil {
			return int(parsed)
		}
	}
	return 0
}

func longestCommonSubstringRunes(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 || len(rb) == 0 {
		return 0
	}
	prev := make([]int, len(rb)+1)
	curr := make([]int, len(rb)+1)
	best := 0
	for i := 1; i <= len(ra); i++ {
		for j := 1; j <= len(rb); j++ {
			if ra[i-1] == rb[j-1] {
				curr[j] = prev[j-1] + 1
				if curr[j] > best {
					best = curr[j]
				}
			} else {
				curr[j] = 0
			}
		}
		prev, curr = curr, prev
	}
	return best
}

// privateExplicitToolRequest 从用户这句话里识别"明确要求调用某个工具"。
func privateExplicitToolRequest(content string, tools []llm.ToolDefinition) (string, bool) {
	lower := strings.ToLower(content)
	if !privateExplicitToolIntent(content) {
		return "", false
	}
	// 一句话里可能同时点名多个工具（先 tool_search 再 query_facts），
	// 取句子里最后出现的那个，作为最终要执行的工具。
	bestName := ""
	bestIndex := -1
	for _, tool := range tools {
		name := strings.TrimSpace(tool.Function.Name)
		if name == "" {
			continue
		}
		if index := strings.LastIndex(lower, strings.ToLower(name)); index > bestIndex {
			bestName = name
			bestIndex = index
		}
	}
	if bestIndex >= 0 {
		return bestName, true
	}
	return "", false
}

// privateExplicitDeferredToolRequest 识别用户明确点名、但当前只在 deferred 里的工具。
// 弱模型看不到它的 schema 时不会真的调用，只会编造执行结果；识别出来后先提升为可见。
func privateExplicitDeferredToolRequest(content string, deferred []config.ToolDefData) (string, bool) {
	if !privateExplicitToolIntent(content) {
		return "", false
	}
	lower := strings.ToLower(content)
	bestName := ""
	bestIndex := -1
	for _, def := range deferred {
		name := strings.TrimSpace(def.Name)
		if name == "" {
			continue
		}
		if index := strings.LastIndex(lower, strings.ToLower(name)); index > bestIndex {
			bestName = name
			bestIndex = index
		}
	}
	if bestIndex >= 0 {
		return bestName, true
	}
	return "", false
}

// privateExplicitToolIntent 判断这句话是不是在明确要求调用工具（含否定排除）。
func privateExplicitToolIntent(content string) bool {
	lower := strings.ToLower(content)
	if !strings.Contains(lower, "调用") && !strings.Contains(lower, "必须") && !strings.Contains(lower, "请") {
		return false
	}
	// 只排除"不要调用/别用"这类直接否定；不能因为句子里别处出现"不要"就取消识别，
	// 例如"请调用 fetch_url……不要假装成功"仍然是在要求调用工具。
	for _, negative := range []string{"不要调用", "不要用", "不用调用", "别调用", "别用", "不需要调用", "无需调用"} {
		if strings.Contains(lower, negative) {
			return false
		}
	}
	return true
}

// privateToolSearchQuery 从"必须调用 tool_search，query 填 xxx"里取出检索词。
func privateToolSearchQuery(content string) string {
	lower := strings.ToLower(content)
	idx := strings.Index(lower, "query")
	if idx >= 0 {
		rest := content[idx+len("query"):]
		rest = strings.TrimLeft(rest, " \t=:：,，")
		for _, prefix := range []string{"填", "写", "设为", "等于", "是"} {
			if strings.HasPrefix(rest, prefix) {
				rest = strings.TrimLeft(rest[len(prefix):], " \t=:：,，\"“”'")
			}
		}
		rest = strings.TrimLeft(rest, "\"“”'")
		if end := strings.IndexAny(rest, " \t，。；,.;\n\"“”"); end > 0 {
			return rest[:end]
		}
		if strings.TrimSpace(rest) != "" {
			return strings.TrimSpace(rest)
		}
	}
	return content
}

// privateVoiceLanguageOverride 从用户话里取显式 language=ja/zh/en；
// 用户写了就覆盖模型自己填的 auto，避免弱模型把"用日语"当成默认偏好。
func privateVoiceLanguageOverride(content string) string {
	lower := strings.ToLower(content)
	for _, key := range []string{"language", "语言", "lang"} {
		idx := strings.Index(lower, key)
		if idx < 0 {
			continue
		}
		rest := lower[idx+len(key):]
		runes := []rune(rest)
		if len(runes) > 30 {
			rest = string(runes[:30])
		}
		for _, code := range []string{"ja", "zh", "en"} {
			if strings.Contains(rest, code) {
				return code
			}
		}
	}
	switch {
	case strings.Contains(content, "日语") || strings.Contains(content, "日文"):
		return "ja"
	case strings.Contains(content, "中文") || strings.Contains(content, "汉语"):
		return "zh"
	case strings.Contains(content, "英语") || strings.Contains(content, "英文"):
		return "en"
	}
	return ""
}

// privateDirectToolArgs 为"用户明确点名但模型不执行"的工具构造最小参数。
func privateDirectToolArgs(name, content string) (map[string]any, bool) {
	switch name {
	case "life_status", "life_recent", "query_profile", "psyche_think", "psyche_diary", "office_workspace":
		return map[string]any{}, true
	case "send_voice":
		language := privateVoiceLanguageOverride(content)
		if language == "" {
			if preferred := tts.NormalizeLanguage(config.AppConfig.LocalChat.VoiceLanguage); preferred != "" {
				if _, ok := config.AppConfig.TTS.VoiceFor(preferred); ok {
					language = preferred
				}
			}
		}
		// 默认语言没有音色时不再“挑第一个可用语言”（那会静默切到日语）。
		if language == "" {
			return nil, false
		}
		return map[string]any{"language": language}, true
	case "work_task":
		goal := strings.TrimSpace(content)
		if goal == "" {
			return nil, false
		}
		return map[string]any{"goal": goal, "mode": "async"}, true
	case "psyche_watch":
		target := privateExplicitArg(content, "target")
		if target == "" {
			target = privateExplicitArg(content, "bv")
		}
		return map[string]any{"target": target, "random": target == ""}, true
	case "psyche_listen":
		query := privateExplicitArg(content, "query")
		return map[string]any{"query": query, "random": query == ""}, true
	case "query_memory", "query_facts", "web_search":
		query := privateExplicitQueryValue(content)
		if query == "" {
			return nil, false
		}
		args := map[string]any{"query": query}
		if scope := privateExplicitArg(content, "scope"); scope != "" {
			args["scope"] = scope
		}
		if group := privateExplicitArg(content, "group_name"); group != "" {
			args["group_name"] = group
		}
		return args, true
	case "search_messages":
		query := privateExplicitQueryValue(content)
		args := map[string]any{}
		if query != "" {
			args["query"] = query
		}
		if scope := privateExplicitArg(content, "scope"); scope != "" {
			args["scope"] = scope
		}
		if group := privateExplicitArg(content, "group_name"); group != "" {
			args["group_name"] = group
		}
		return args, len(args) > 0
	case "fetch_url":
		for _, field := range strings.Fields(content) {
			if strings.HasPrefix(field, "http://") || strings.HasPrefix(field, "https://") {
				return map[string]any{"url": strings.TrimRight(field, "，。；,.;")}, true
			}
		}
	}
	return nil, false
}

// privateExplicitArg 从"scope=all / group_name=123"这类显式参数里取值。
func privateExplicitArg(content, key string) string {
	lower := strings.ToLower(content)
	idx := strings.Index(lower, strings.ToLower(key))
	if idx < 0 {
		return ""
	}
	rest := content[idx+len(key):]
	rest = strings.TrimLeft(rest, " \t=:：,，")
	for _, prefix := range []string{"填", "写", "设为", "等于", "是"} {
		if strings.HasPrefix(rest, prefix) {
			rest = strings.TrimLeft(rest[len(prefix):], " \t=:：,，\"“”'")
		}
	}
	rest = strings.TrimLeft(rest, "\"“”'")
	if end := strings.IndexAny(rest, " \t，。；,.;\n\"“”"); end > 0 {
		return rest[:end]
	}
	return strings.TrimSpace(rest)
}

// privateExplicitQueryValue 从用户句子里取出查询词：优先 query=xxx，
// 其次取"搜索/查询/查"之后的内容（支持「」“”引号包裹），避免弱模型只说不做时无法代执行。
func privateExplicitQueryValue(content string) string {
	if value := strings.TrimSpace(privateToolSearchQuery(content)); value != "" && value != content {
		if !strings.Contains(value, "_") && !strings.Contains(value, "工具") {
			return truncatePrivateRunes(value, 60)
		}
	}
	// 长词优先，避免"搜索"被"搜"截断。
	for _, marker := range []string{"搜索", "查询", "搜一下", "查一下", "搜", "查"} {
		idx := strings.LastIndex(content, marker)
		if idx < 0 {
			continue
		}
		rest := content[idx+len(marker):]
		rest = strings.Trim(rest, " \t，。；,.;：:")
		rest = strings.TrimLeft(rest, "「『“‘\"'")
		if end := strings.IndexAny(rest, "」』”’\"'\n"); end >= 0 {
			rest = rest[:end]
		} else if end := strings.IndexAny(rest, "，。；,.;：:"); end >= 0 {
			rest = rest[:end]
		}
		rest = strings.TrimSpace(strings.TrimSuffix(rest, "工具"))
		if rest != "" && !strings.Contains(rest, "工具") {
			return truncatePrivateRunes(rest, 60)
		}
	}
	return ""
}

func privateWantsTaskTool(content string) bool {
	lower := strings.ToLower(content)
	markers := []string{"后台任务", "派一个任务", "派个任务", "办公任务", "work_task", "写成一个", "整理成一个", "保存成", "生成一个文件"}
	for _, marker := range markers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func (bot *ChatBot) privateChatStorageName() string {
	identity := bot.privateIdentitySnapshot()
	if identity.UserNickname == "" {
		return "本地聊天"
	}
	return "本地聊天 · " + identity.UserNickname
}

func privateErrorText(err error) string {
	if err == nil {
		return ""
	}
	return types.Truncate(err.Error(), 200)
}

func privateToolCallNames(calls []llm.ToolCall) string {
	if len(calls) == 0 {
		return ""
	}
	names := make([]string, 0, len(calls))
	for _, call := range calls {
		names = append(names, call.Function.Name)
	}
	return strings.Join(names, ",")
}

func privateConfirmArg(value any) bool {
	switch v := value.(type) {
	case bool:
		return v
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true", "1", "yes", "确认", "是":
			return true
		}
	}
	return false
}

func (bot *ChatBot) forgetLocalMemory(session *privateChatSession) (string, error) {
	if session == nil {
		return "", fmt.Errorf("本地聊天会话未初始化")
	}
	if bot.memModule == nil {
		return "", fmt.Errorf("长期记忆未初始化")
	}
	scope := memory.ScopeFor(session.sessionID(), session.cfg.UserID)
	// 人物事实（person scope）在群聊与私聊之间共享，且事实表不区分来源，
	// 这里只清本会话作用域下的情景，避免私聊 forget_memory 把群聊事实一起抹掉。
	episodeCount, err := bot.memModule.DeleteEpisodesByScope(context.Background(), scope.String())
	if err != nil {
		return "", fmt.Errorf("删除本地经历失败: %w", err)
	}
	logger.Sugar.Infow("[本地私聊] 已忘记本地经历（人物事实保留）",
		"scope", scope.String(), "episodes", episodeCount)
	return fmt.Sprintf("已清空本地经历 %d 条。人物事实档案是群聊/私聊共享的，且现有数据无法区分来源，为避免误删群聊事实，本次未自动删除；如需清空，请在 WebUI 人物档案中手动删除（会影响所有场景）。聊天记录未删除。", episodeCount), nil
}

func parsePrivateToolArgs(raw string) (map[string]any, error) {
	if strings.TrimSpace(raw) == "" {
		return map[string]any{}, nil
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return nil, err
	}
	if args == nil {
		args = map[string]any{}
	}
	return args, nil
}

func privateWaitSeconds(args map[string]any, cfg config.LocalChatConfig) int {
	seconds := cfg.WaitDefaultSeconds
	if seconds <= 0 {
		seconds = 30
	}
	switch value := args["seconds"].(type) {
	case float64:
		seconds = int(value)
	case int:
		seconds = value
	case json.Number:
		if parsed, err := value.Int64(); err == nil {
			seconds = int(parsed)
		}
	}
	if seconds < 5 {
		seconds = 5
	}
	if cfg.WaitMaxSeconds > 0 && seconds > cfg.WaitMaxSeconds {
		seconds = cfg.WaitMaxSeconds
	}
	return seconds
}

func toolResultsSucceeded(results []types.ToolResult) bool {
	if len(results) == 0 {
		return false
	}
	for _, result := range results {
		if !result.Success {
			return false
		}
	}
	return true
}

func (bot *ChatBot) foldPrivateToolResults(messages []llm.ChatMessage, rounds [][]int, keepRounds int) {
	if keepRounds <= 0 {
		keepRounds = 2
	}
	for len(rounds) > keepRounds {
		old := rounds[0]
		rounds = rounds[1:]
		for _, idx := range old {
			if idx < 0 || idx >= len(messages) {
				continue
			}
			content := messages[idx].Content
			if len([]rune(content)) > 300 {
				messages[idx].Content = string([]rune(content)[:300]) + "…"
			}
		}
	}
}

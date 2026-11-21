package decision

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"YaraFlow/internal/agentcore"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/monitor"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/tool"
	"YaraFlow/internal/processor/types"
)

// planFinalState 模型已经给出的最终决策（经过所有入口策略校正后的那份）。
// 为空表示循环被上限/护栏结束，需要走强制收尾。
type planFinalState struct {
	actions      []string
	reason       string
	targetMsgID  string
	unknownWords []string
	replyNeeded  bool
	quote        bool
	needsAction  bool
}

// PlanFC 使用原生 Function Calling 的单会话规划器。
// 一次 LLM 会话内通过原生 Function Calling 调用工具，工具结果作为 tool role 消息在同一上下文中追加。
// LLM 通过工具获取信息后，用 inject_reply_context 将精选信息传递给 Replyer。
//
// 外层只负责回合边界（turn_start / turn_end{reason}）；机械循环在 agentcore.RunTurn，
// 这里只保留入口策略（追问、降级、收尾）与结果解释。
func (dm *DecisionMaker) PlanFC(
	processedMsg *platform.ProcessedMessage,
	baseContext string,
	chatMessages []llm.ChatMessage,
	contextSummary string,
	emotionalContext string,
	toolExecutor ToolExecutor,
	bctx *tool.BuiltinToolContext,
	toolSet ToolSet,
) (*types.LoopResult, error) {
	var eventMsg *platform.Message
	turnID := ""
	if processedMsg != nil {
		eventMsg = &processedMsg.OriginalMessage
		turnID = eventMsg.ID
	}
	tool.RecordTurnStartEvent(eventMsg, turnID)
	// turn/end 一定写（含 panic），原因取 completed / max_steps / guard / error。
	reason := agentcore.StopCompleted
	defer func() {
		if r := recover(); r != nil {
			tool.RecordTurnEndEvent(eventMsg, turnID, agentcore.StopError)
			panic(r)
		}
		tool.RecordTurnEndEvent(eventMsg, turnID, reason)
	}()
	res, stopReason, err := dm.planFCTurn(processedMsg, baseContext, chatMessages, contextSummary,
		emotionalContext, toolExecutor, bctx, toolSet)
	reason = stopReason
	if err != nil || res == nil {
		reason = agentcore.StopError
	}
	return res, err
}

// planFCTurn 跑一轮规划：策略在这里，机械循环在 agentcore.RunTurn。
// 第二个返回值是回合结束原因（见 agentcore.Stop*），供 turn_end 事件记录。
func (dm *DecisionMaker) planFCTurn(
	processedMsg *platform.ProcessedMessage,
	baseContext string,
	chatMessages []llm.ChatMessage,
	contextSummary string,
	emotionalContext string,
	toolExecutor ToolExecutor,
	bctx *tool.BuiltinToolContext,
	toolSet ToolSet,
) (*types.LoopResult, string, error) {

	// 检查 provider 是否支持 Function Calling
	fcProvider, ok := dm.llmProvider.(llm.ToolCallingProvider)
	if !ok {
		logger.Sugar.Warnw("PlanFC: LLM Provider 不支持 Function Calling，返回降级决策")
		return &types.LoopResult{
			Decision: &types.DecisionResult{
				Thought:     "（LLM Provider 不支持 Function Calling）",
				Actions:     []string{"reply"},
				ThinkLevel:  0,
				ReplyNeeded: true,
				Confidence:  0.3,
			},
			AccumulatedContext: baseContext,
			Signal:             types.SignalReply,
		}, agentcore.StopCompleted, nil
	}

	// 构建系统提示词
	systemContent := dm.buildDecisionSystem(processedMsg, contextSummary, emotionalContext)

	// 检查是否有扩展模块的上下文通知（纯内存，获取后自动清除）
	sessID := processedMsg.OriginalMessage.GroupID
	if sessID == "" {
		sessID = processedMsg.OriginalMessage.SenderID
	}
	// 记录本会话是否有"待执行任务"通知（跨群带话等）：有任务时必须执行，不得判 no_reply。
	hasPendingTask := false

	if notifications := dm.GetAndClearNotifications(sessID); len(notifications) > 0 {
		// 区分"已完成通知"(仅知悉) 与"待执行任务"(需在群里执行)。
		// 通知与任务分开列，任务以醒目措辞引导规划器真正执行。
		var noticeLines []string
		var taskLines []string
		for _, n := range notifications {
			if n.Kind == "task" {
				taskLines = append(taskLines, n.Content)
				hasPendingTask = true
			} else {
				noticeLines = append(noticeLines, n.Content)
			}
		}
		// 任务文本直接注入顶部（本次不注入聊天记录，任务即唯一内容）。
		// 点明"这是你要办的事、不是群里谁说的话"：跨群派过来的任务没有发送者，
		// 不写清归属时规划器会把它读成"群里有人说了这句话"，进而去回应它而不是去办。
		var notifyText strings.Builder
		if len(taskLines) > 0 {
			notifyText.WriteString("【任务】下面这件事是你要在群里办的（不是群里谁说的话，别把它当成别人的发言去回应）：\n")
			for _, t := range taskLines {
				notifyText.WriteString("- " + t + "\n")
			}
			notifyText.WriteString("（怎么措辞、要不要@人由你决定）\n\n")
		}
		if len(noticeLines) > 0 {
			notifyText.WriteString("【系统通知】以下异步任务已完成，请知悉（无需回复这些通知）：\n")
			for _, n := range noticeLines {
				notifyText.WriteString("- " + n + "\n")
			}
			notifyText.WriteString("\n")
		}
		systemContent = notifyText.String() + systemContent
		logger.Sugar.Infow("PlanFC: 注入上下文通知",
			"session_id", sessID, "count", len(notifications),
			"tasks", len(taskLines), "notices", len(noticeLines))
	}

	// 构建消息列表
	messages := []llm.ChatMessage{
		{Role: "system", Content: systemContent},
	}
	messages = append(messages, chatMessages...)

	// 构建 FC 模式专属用户指令（不含旧文本格式工具定义，工具通过 API 原生 Function Calling 提供）
	// 聊天记录由 chatMessages 单独注入；这里是规则 + 域入口 + 隐藏能力清单。
	inboundText := ""
	if processedMsg != nil {
		inboundText = processedMsg.Content
	}
	userContent := dm.buildDecisionUserFCFor(baseContext, toolSet, inboundText)
	// 系统事件不属于聊天历史，必须显式放到当轮输入最前面，否则规划器根本看不到
	// "办公任务已完成"这类指令，只会照着上一条闲聊去回。
	if processedMsg != nil && processedMsg.OriginalMessage.IsSystemEvent {
		if ev := strings.TrimSpace(processedMsg.OriginalMessage.Content); ev != "" {
			userContent = "【系统任务｜必须处理】" + ev + "\n\n" + userContent
		}
	}
	messages = append(messages, llm.ChatMessage{Role: "user", Content: userContent})

	// 转换工具定义为 LLM 格式（用本轮显式快照，不读共享字段）
	toolDefs := dm.buildFCToolDefinitionsFor(toolSet)
	tools := convertToLLMToolDefs(toolDefs)
	// 工具面留痕：给了什么、模型用了什么，排障时直接对照。
	logger.Sugar.Debugw("PlanFC: 本轮工具面",
		"session_id", sessID,
		"count", len(toolDefs),
		"tools", visibleToolNames(toolDefs))
	// 解析器与模型看到的工具表必须一致：buildFCToolDefinitionsFor 会动态挂回 tool_search，
	// 这份定义不在原 Visible 快照里；不同步的话，JSON 动作写了 tool_search 也解析不到。
	toolSet.Visible = mergeVisibleToolDefs(toolSet.Visible, toolDefs)

	sessName := processedMsg.OriginalMessage.SenderName
	if sessID != processedMsg.OriginalMessage.SenderID {
		sessName = sessID
	}

	// 工具事件统一挂到触发这轮的消息上（与入站/决策事件同一个 session_id/turn_id）。
	var eventMsg *platform.Message
	eventTurnID := ""
	if processedMsg != nil {
		eventMsg = &processedMsg.OriginalMessage
		eventTurnID = processedMsg.OriginalMessage.ID
	}

	var trace []types.RoundRecord
	toolCallCount := 0
	var lastThought string
	var toolCallNames []string         // 收集所有工具调用名，用于前端聚合显示
	var lastResp *llm.ToolCallResponse // 最后一轮的 LLM 响应，用于保存最终预览
	selfCheckUsed := false             // 本轮是否调用过 describe_image 判断"是不是自己"
	decisionRejected := false          // 是否已经拒绝过"声称要做事却没调用工具"的决策
	intentFallbackDone := false        // 是否已经按模型自己声称的工具意图补做过一次
	// 语音是否真的被接受由工具执行结果（bctx.Voice.Requested）判断，
	// 不能只看"工具调用成功"——音色缺失时工具也会返回可用提示，但并没发出语音。
	jsonRetried := false          // 是否已经因为"没有输出决策 JSON"提醒过一次
	emptyRetried := false         // 是否已经因为"工具跑完后正文为空"提醒过一次
	unknownActionRetried := false // 是否已经因为"kind 不是 reply/no_reply"重问过一次
	implicitRetried := false      // 是否已经因为"JSON 动作参数不成立"回灌过一次
	lastImplicitFailure := ""     // 最近一次 JSON 动作的失败原因，用于放弃前明确说"这次没执行"
	toolSucceeded := false        // 本轮是否至少有一次工具调用真的成功（失败不算做成了事）
	contradictionRetried := false // 是否已经因为"reason 说不该回、kind 却是 reply"提醒过一次
	// 是否已经因为"needs_action=true、kind 却是 reply"提醒过一次。
	needsActionReplyRetried := false
	// 本轮工具结果累积：成功分支回传给回复器，让 extractToolResultsOnly 兜底真正生效。
	// 只保留工具段（不含 baseContext），避免回复器拿到与聊天记录重复的内容。
	var accumulatedToolResults strings.Builder
	// 工具结果遮蔽（observation masking）：记录每轮 tool 消息在 messages 中的位置，
	// 只保留最近 keepToolRounds 轮全文，更早的折叠成占位行。
	// 上限是 fcMaxToolCalls 次调用，不设边界时 30 个网页正文会整段留在上下文里。
	toolIdxByRound := make([][]int, 0, fcMaxRounds)
	foldedRounds := 0

	// 循环护栏：同一「工具名 + 参数」重复调用分级干预（先提示、后强制）。
	loopGuard := newToolLoopGuard()
	toolBudgetExhausted := false // 工具额度已用尽且已给过收尾机会；再要工具就直接收尾
	prevThoughtTrim := ""        // 上一轮正文（去空白），用于探测"一字不变的复读"
	stalledRounds := 0
	lastDecision := "" // 模型最后一次输出的有效决策 JSON（强制收尾时优先沿用）
	finalState := (*planFinalState)(nil)
	unsupportedFC := false
	unsupportedContent := ""
	loopAborted := false

	// —— 入口策略：每步响应的处置 ——
	// RunTurn 只管"调用→执行→回填→再调用"；这里保留 PlanFC 的业务判断：
	// 协议漂移修复、追问一次、意图兜底、死循环收尾。
	onStepStart := func(step int) {
		tool.RecordStepStartEvent(eventMsg, eventTurnID, step)
		monitor.UpdateStage(sessID, sessName, "planner", fmt.Sprintf("规划器FC第%d轮", step), "", "decision")
	}

	onResponse := func(round int, resp *llm.ToolCallResponse, _ []llm.ChatMessage) agentcore.StepDecision {
		// 兼容部分模型把代码块标记当成工具名的异常输出（GLM-Z1 等）：
		// 它们以 name="```json"、arguments=决策 JSON 的形式返回，直接执行会得到
		// "tool `json not found in any loaded plugin"。识别后还原为最终决策文本。
		resp.ToolCalls, resp.Content = recoverFencedDecision(resp.ToolCalls, resp.Content, tools)
		// 空 ID / 重复 ID 会让 tool 消息无法配对；按轮次前缀补齐，禁止沿用上游每轮从 0 重编的 ID。
		resp.ToolCalls = ensureFCToolCallIDs(resp.ToolCalls, round)

		// 协议漂移兜底：小模型有时把工具名写进 kind（本该走原生 tool_calls）。
		// 防双执行：本轮已有原生 tool_call 时，JSON 动作只记录、不解析成第二次调用。
		// 没有原生调用时才接管，且只认可见工具或能映射回可见域入口的隐藏工具。
		if len(resp.ToolCalls) > 0 {
			if tc, _, ok := implicitToolCallFromAction(resp.Content, toolSet, round, processedMsg); ok {
				logger.Sugar.Infow("PlanFC: 原生 tool_call 与 JSON 动作同时出现，只执行原生调用",
					"round", round, "native_calls", len(resp.ToolCalls), "json_tool", tc.Function.Name)
			}
		} else if tc, detail, ok := implicitToolCallFromAction(resp.Content, toolSet, round, processedMsg); ok {
			logger.Sugar.Infow("PlanFC: kind 字段里出现工具名，转为隐式工具调用",
				"round", round, "tool", tc.Function.Name, "detail", detail,
				"content_preview", types.Truncate(resp.Content, 100))
			resp.ToolCalls = []llm.ToolCall{tc}
			lastImplicitFailure = ""
		} else if detail != "" {
			// 识别到工具但参数不成立（缺必填/类型不符）：不执行，把具体原因回灌一次。
			lastImplicitFailure = detail
			logger.Sugar.Warnw("PlanFC: JSON 动作参数不成立，未执行",
				"round", round, "retried", implicitRetried, "detail", detail,
				"content_preview", types.Truncate(resp.Content, 100))
			if !implicitRetried {
				implicitRetried = true
				// 同一次失败不要同时又触发"零 tool_call"追问，避免连续两轮都在纠同一件事。
				decisionRejected = true
				trace = append(trace, types.RoundRecord{
					Round: round, Phase: "thinking",
					Thought: "JSON 动作参数不成立，未执行：" + types.Truncate(detail, 120),
				})
				return agentcore.StepDecision{
					Action: agentcore.StepRetry,
					Messages: []llm.ChatMessage{
						{Role: "assistant", Content: strings.TrimSpace(resp.Content)},
						{Role: "user", Content: buildImplicitFailureHint(detail)},
					},
				}
			}
			// 回灌过一次仍不成立：放弃这个动作，不再追问，也不猜参数执行；
			// 直接按"未知 kind"降级成普通文字回复，避免整轮静默。
			decisionRejected = true
			intentFallbackDone = true
			unknownActionRetried = true
		}

		logger.Sugar.Debugw("PlanFC 第N轮LLM响应", "round", round, "content", types.Truncate(resp.Content, 200), "tool_calls", len(resp.ToolCalls))
		for _, tc := range resp.ToolCalls {
			logger.Sugar.Debugw("PlanFC 工具调用", "round", round, "tool", tc.Function.Name, "args", types.Truncate(tc.Function.Arguments, 300))
		}

		// 记录当前轮次的思考内容
		if resp.Content != "" {
			lastThought = resp.Content
		}
		lastResp = resp
		// 记下模型明确表态过的决策：强制收尾时按它判断该回还是不回，避免凭空强制回复。
		if strings.Contains(resp.Content, `"kind"`) {
			if js := extractJSONBlock(resp.Content); js != "" {
				lastDecision = js
			}
		}
		// 无进展探测：连续多轮正文一字不变却还在要工具，说明模型在原地打转。
		if trimmed := strings.TrimSpace(resp.Content); trimmed != "" {
			if trimmed == prevThoughtTrim {
				stalledRounds++
			} else {
				stalledRounds = 0
				prevThoughtTrim = trimmed
			}
		}
		if stalledRounds >= contentStallRounds && len(resp.ToolCalls) > 0 {
			logger.Sugar.Warnw("PlanFC 连续多轮正文无变化，判定卡死，强制收尾",
				"round", round, "stalled_rounds", stalledRounds)
			return agentcore.StepDecision{Action: agentcore.StepFinish, Reason: agentcore.StopGuard}
		}

		// 有工具调用 → 检查工具额度
		if len(resp.ToolCalls) > 0 {
			if toolCallCount >= fcMaxToolCalls || toolBudgetExhausted {
				// 已经给过一次"基于已有信息收尾"的机会，模型仍要调工具 → 不再消耗轮次，直接收尾。
				if toolBudgetExhausted {
					logger.Sugar.Warnw("PlanFC 工具额度用尽后仍请求工具，强制收尾",
						"tool_call_count", toolCallCount)
					return agentcore.StepDecision{Action: agentcore.StepFinish, Reason: agentcore.StopMaxTools}
				}
				toolBudgetExhausted = true
				logger.Sugar.Warnw("PlanFC 工具调用达上限，强制结束", "tool_call_count", toolCallCount)
				// 每个 tool_call 都必须有对应的 tool 消息，否则消息链不合法，下一轮直接报错。
				exhausted := []llm.ChatMessage{llm.NewAssistantToolCalls(resp.Content, resp.ToolCalls)}
				for _, tc := range resp.ToolCalls {
					const exhaustedMsg = "工具调用额度已用尽，本次未执行。请基于已获取的信息直接给出最终决策。"
					tool.RecordToolCallEvent(eventMsg, eventTurnID, tc.ID, tc.Function.Name, tc.Function.Arguments, round)
					tool.RecordToolResultEvent(eventMsg, eventTurnID, tc.ID, tc.Function.Name, false, exhaustedMsg, time.Now(), round)
					exhausted = append(exhausted, llm.NewToolMessage(tc.ID, tc.Function.Name, exhaustedMsg))
				}
				exhausted = append(exhausted, llm.ChatMessage{
					Role:    "user",
					Content: "工具调用已达上限。请基于已获取的信息，直接给出你的最终思考和回复决策。",
				})
				return agentcore.StepDecision{Action: agentcore.StepRetry, Messages: exhausted}
			}
			return agentcore.StepDecision{Action: agentcore.StepProceed}
		}

		// 没有工具调用 → LLM 完成思考，提取最终决策
		// 空响应处理：model 返回空正文（content 为空）且无工具调用。
		// 这不代表"不支持 FC"（deepseek-pro 这类原生支持 FC 的模型也可能偶发空正文，
		// 常见于 thinking 类模型把内容写在 reasoning_content 但正文未提交被吞掉）。
		// 记录诊断信息后注入重试提示让模型重输；任何轮次都重试一次，之后统一降级回复，
		// 不再出现"工具跑完 → 后续轮空正文 → 静默不回复"。
		if strings.TrimSpace(resp.Content) == "" && !emptyRetried {
			logger.Sugar.Warnw("PlanFC: 模型返回空正文，注入重试提示",
				"finish_reason", resp.FinishReason,
				"reasoning_content_preview", types.Truncate(resp.ReasoningContent, 200))
			return agentcore.StepDecision{
				Action: agentcore.StepRetry,
				Messages: []llm.ChatMessage{{
					Role:    "user",
					Content: "（你上一条回复为空）请基于以上上下文继续：要么调用需要的工具，要么直接输出你的决策JSON。",
				}},
			}
		}

		// 有些模型（尤其小模型）会在工具跑完后直接复述一条聊天记录当"最终决策"。
		// 决策必须是 JSON；不是就提醒一次，别把聊天原文塞进 reason。
		if !strings.Contains(resp.Content, `"kind"`) && !jsonRetried {
			jsonRetried = true
			logger.Sugar.Infow("PlanFC: 最终输出不是决策 JSON，提醒一次",
				"content_preview", types.Truncate(resp.Content, 100))
			return agentcore.StepDecision{
				Action: agentcore.StepRetry,
				Messages: []llm.ChatMessage{
					{Role: "assistant", Content: strings.TrimSpace(resp.Content)},
					{Role: "user", Content: "请输出决策 JSON（必须包含 \"kind\" 字段），不要复述聊天记录，也不要在 JSON 后面追加正文。"},
				},
			}
		}

		// 检测：模型是否支持 Function Calling
		// 判定必须放在"一次 JSON 重试之后"：第一轮散文输出会先被上面的 jsonRetried
		// 分支拦下重试；重试后仍拿不到决策 JSON，才按弱模型降级，避免空转到强制收尾后静默失败。
		// 条件不再限定 round==1，否则第二轮散文会让降级分支永远不可达。
		if toolCallCount == 0 && jsonRetried {
			content := strings.TrimSpace(resp.Content)
			if !strings.Contains(content, `"kind"`) {
				// 模型没有输出决策 JSON，也没有使用 Function Calling → 可能不支持 FC
				logger.Sugar.Warnw("PlanFC: 模型可能不支持 Function Calling，返回降级决策",
					"content_preview", types.Truncate(content, 100))
				unsupportedFC = true
				unsupportedContent = content
				return agentcore.StepDecision{Action: agentcore.StepFinish, Reason: agentcore.StopCompleted}
			}
		}

		// 解析 LLM 最终输出中的 kind 字段，支持 reply / no_reply。
		// 必须以本轮实际输出为准：收尾轮正文为空时再回退到最近一次明确表态，
		// 否则会拿上一轮的旧决策（可能已被推翻）去回复。
		finalContent := resp.Content
		if strings.TrimSpace(finalContent) == "" {
			finalContent = lastDecision
		}
		if strings.TrimSpace(finalContent) == "" {
			finalContent = lastThought
		}
		// 协议容错：kind 写了未知值（含工具名没能转成工具调用的情况）。
		// 先按输出契约重问一次；仍不合法就降级成普通文字回复，绝不静默。
		unknownAction := finalActionUnknown(finalContent)
		if unknownAction && !unknownActionRetried && round < fcMaxRounds {
			unknownActionRetried = true
			logger.Sugar.Infow("PlanFC: kind 不是 reply/no_reply，要求按契约重写",
				"round", round, "content_preview", types.Truncate(finalContent, 120))
			return agentcore.StepDecision{
				Action: agentcore.StepRetry,
				Messages: []llm.ChatMessage{
					{Role: "assistant", Content: strings.TrimSpace(finalContent)},
					{Role: "user", Content: "你输出的 kind 不在允许范围。要动手：本轮必须输出原生 tool call（function.name 写真实工具名，arguments 按它的 schema 填）。不需要动手：kind 只能是 reply 或 no_reply。请按此重写决策 JSON。"},
				},
			}
		}
		if unknownAction {
			logger.Sugar.Warnw("PlanFC: kind 仍非法，降级为普通文字回复",
				"round", round, "content_preview", types.Truncate(finalContent, 120))
		}
		actions, reason, targetMsgID, unknownWords, replyNeeded, quote := parseFinalAction(finalContent)
		if unknownAction {
			// 不静默：结构化动作解析不出来时至少走普通回复，让回复器基于上下文说一句。
			replyNeeded = true
			actions = []string{"reply"}
		}
		// did_action 不再由模型填：做没做成只有工具结果说了算，
		// 让模型自己声明只会出现"没成功也说做完了"。
		needsAction, _ := parseActionFlags(finalContent)
		// 意图判定只读本轮输出的自然语言部分（reason/thought 等），不扫整段 JSON：
		// 字段名本身可能含工具名子串（如 kind / needs_action），弱模型一行 no_reply
		// 曾因此被误判成"声称要调用工具"。
		// 也不扫描 messages/工具定义/历史，不沿用更早轮次的 thought/decision——
		// 否则上下文里出现过的工具名会被误判成本轮意图。
		// kind=no_reply 且 needs_action=false 一律不触发。
		thisRoundText := strings.TrimSpace(resp.Content)
		intentText := decisionNarrativeText(thisRoundText)
		intendedTool := explicitToolCallIntent(intentText, toolSet)
		if !needsAction && actionStatementDone(intentText) {
			intendedTool = ""
		}
		actionIntent := manualActionIntent(intentText)
		claimsToolUse := thisRoundText != "" &&
			(needsAction || (replyNeeded && (intendedTool != "" || actionIntent)))
		// needs_action=true 却 kind=reply：嘴上说要做事，决定却只回复。判为无效并重问一次。
		// 只在"本轮没调过工具、reason 也没点名具体工具"时才算矛盾：
		// reason 点名了工具（如"我需要调用 send_voice"）交给下面的零 tool_call 追问处理。
		// 已经动过手（toolCallCount>0）也不矛盾——needs_action 描述的是"这轮要不要做事"，
		// 做完之后仍写 true 是允许的。
		needActionButReply := needsAction && replyNeeded && len(resp.ToolCalls) == 0 &&
			toolCallCount == 0 && intendedTool == "" && !actionIntent
		if needActionButReply {
			if !needsActionReplyRetried {
				needsActionReplyRetried = true
				logger.Sugar.Infow("PlanFC: needs_action 与 kind=reply 矛盾，要求模型二选一",
					"round", round, "reason", types.Truncate(reason, 100))
				return agentcore.StepDecision{
					Action: agentcore.StepRetry,
					Messages: []llm.ChatMessage{
						{Role: "assistant", Content: strings.TrimSpace(resp.Content)},
						{Role: "user", Content: buildNeedsActionReplyHint(toolSet.Visible, reason)},
					},
				}
			}
			// 重问一次仍矛盾：不再追问，按 kind 放行，避免同一件事无限纠。
			// 但要把"模型想动手却没选任何工具"记清楚，否则事后只能看到一句普通回复。
			logger.Sugar.Warnw("PlanFC: needs_action 与 kind=reply 仍矛盾，按 kind 放行",
				"round", round,
				"reason", types.Truncate(reason, 100),
				"visible_tools", visibleToolNames(toolSet.Visible))
			needsAction = false
			// claimsToolUse 是按改前的 needsAction 算的，必须一起收回，
			// 否则下面还会再触发一次零 tool_call 追问。
			claimsToolUse = false
		}
		// 结构化校验：模型自己说 needs_action=true（或明确说要调用某工具），却一个工具都没调。
		// 拒绝一次，带着"你刚说要调用 X"的追问让它真正输出 tool_call。
		// 判据只看"本轮是否输出了 tool_call"，不看整场累计的 toolCallCount：
		// 先成功调用过 tool_search、下一轮才声称要发语音的情况也必须能兜住。
		if claimsToolUse && len(resp.ToolCalls) == 0 && !decisionRejected {
			decisionRejected = true
			logger.Sugar.Infow("PlanFC: 模型声称要调用工具但零 tool_call，拒绝该决策并要求动作",
				"needs_action", needsAction, "intended_tool", intendedTool,
				"action_intent", actionIntent,
				"reason", types.Truncate(reason, 100))
			retryHint := buildZeroToolCallHint(intendedTool, needsAction)
			return agentcore.StepDecision{
				Action: agentcore.StepRetry,
				Messages: []llm.ChatMessage{
					{Role: "assistant", Content: strings.TrimSpace(resp.Content)},
					{Role: "user", Content: retryHint},
				},
			}
		}
		// 追问一次后仍然只有"想用工具"的声明、没有 tool_call：
		// 若这个工具的参数能从上下文安全推断（目前只有 send_voice），直接按模型意图执行；
		// 其余工具不猜参数，只把"未实际调用"回给模型，让它正常收尾。
		if claimsToolUse && len(resp.ToolCalls) == 0 && decisionRejected && !intentFallbackDone {
			intentFallbackDone = true
			toolName := intendedTool
			if toolName == "" && needsAction && voiceCallIntent(intentText) &&
				hasVisibleTool(toolSet.Visible, "send_voice") {
				toolName = "send_voice"
			}
			if toolName == "send_voice" && bctx != nil && toolExecutor != nil &&
				hasVisibleTool(toolSet.Visible, "send_voice") {
				if language := inferVoiceLanguage(reason, inboundText); language != "" {
					toolArgs := map[string]any{"language": language}
					results, execErr := toolExecutor.ExecuteToolsWithNameCtx(
						bctx, &types.DecisionResult{}, processedMsg, "send_voice", toolArgs)
					toolResult := "工具执行完成，无返回结果"
					toolShow := true
					if execErr != nil {
						toolResult = fmt.Sprintf("工具执行失败: %v", execErr)
						toolShow = false
					} else {
						var succeeded, show bool
						toolResult, succeeded, show = formatToolResults(results)
						if succeeded {
							toolSucceeded = true
						}
						if !show {
							toolShow = false
						}
					}
					appendAccumulatedToolResult(&accumulatedToolResults, round, "send_voice", toolResult, toolShow)
					toolCallCount++
					toolCallNames = append(toolCallNames, "send_voice")
					tc := llm.ToolCall{
						ID:   fmt.Sprintf("intent_fallback_%d", round),
						Type: "function",
						Function: llm.ToolCallFunction{
							Name:      "send_voice",
							Arguments: fmt.Sprintf(`{"language":%q}`, language),
						},
					}
					trace = append(trace, types.RoundRecord{
						Round:      round,
						Phase:      "tool_exec",
						ToolName:   "send_voice",
						ToolResult: types.Truncate(toolResult, 200),
					})
					logger.Sugar.Infow("[语音工具] 模型声称要调用但未输出 tool_call，已按意图执行",
						"language", language, "round", round,
						"reason", types.Truncate(reason, 100))
					return agentcore.StepDecision{
						Action: agentcore.StepRetry,
						Messages: []llm.ChatMessage{
							llm.NewAssistantToolCalls(resp.Content, []llm.ToolCall{tc}),
							llm.NewToolMessage(tc.ID, "send_voice", toolResult),
						},
					}
				}
			}
			// 不可安全直执行：明确告诉模型这次没执行，让它基于已有信息收尾。
			notice := "这次没有执行：本轮没有实际输出任何工具调用。"
			if toolName != "" {
				notice = fmt.Sprintf("这次没有执行：你说了要用 %s，但本轮没有实际输出任何工具调用。", toolName)
			}
			if lastImplicitFailure != "" {
				notice += "上次工具调用的参数没有通过校验：" + lastImplicitFailure + "。"
			}
			notice += "请直接基于已有信息输出最终决策 JSON（可以 kind=reply）。"
			logger.Sugar.Infow("PlanFC: 模型声称要调用工具但未输出 tool_call，未执行",
				"intended_tool", toolName, "reason", types.Truncate(reason, 100))
			return agentcore.StepDecision{
				Action: agentcore.StepRetry,
				Messages: []llm.ChatMessage{
					{Role: "assistant", Content: strings.TrimSpace(resp.Content)},
					{Role: "user", Content: notice},
				},
			}
		}
		// 决策自相矛盾：reason 里明确说"不该开口"（继续观察/没针对我），kind 却写了 reply。
		// 提示词要求过一致，但模型仍会写反——实测出现过"没有明确针对我，继续观察对话"+reply，
		// 结果它在群里抢了话。先让模型自己对齐一次；对齐不了就按失败关闭，宁可不开口。
		if replyNeeded && replyReasonNegation(reason) {
			if !contradictionRetried {
				contradictionRetried = true
				logger.Sugar.Infow("PlanFC: kind 与 reason 矛盾，要求模型对齐",
					"reason", types.Truncate(reason, 100))
				return agentcore.StepDecision{
					Action: agentcore.StepRetry,
					Messages: []llm.ChatMessage{
						{Role: "assistant", Content: strings.TrimSpace(resp.Content)},
						{Role: "user", Content: "你的 kind 和 reason 矛盾：reason 里认为这轮不该开口。真不打算说话就把 kind 改成 no_reply；确实要开口就改 reason，别写成相反的话。只输出 JSON。"},
					},
				}
			}
			logger.Sugar.Warnw("PlanFC: kind 与 reason 仍然矛盾，按不回复处理",
				"reason", types.Truncate(reason, 100))
			replyNeeded = false
			actions = nil
		}
		// 已成功执行的语音意图必须保留：send_voice 一旦执行，本轮就一定要有台词去合成，
		// 不能因为后续轮次写了 no_reply / needs_action=false 就把语音悄悄丢掉。
		// 注意只是"保留已执行的意图"，后续轮次的 false 仍然不会被当成本轮声称要工具。
		voiceExecutedThisTurn := bctx != nil && bctx.Voice != nil && bctx.Voice.Requested
		if voiceExecutedThisTurn && !replyNeeded {
			logger.Sugar.Infow("PlanFC: 保留已执行的语音意图，本轮必须回复", "round", round)
			replyNeeded = true
			if !slices.Contains(actions, "reply") {
				actions = append(actions, "reply")
			}
		}

		trace = append(trace, types.RoundRecord{
			Round:   round,
			Phase:   "thinking",
			Thought: types.Truncate(lastThought, 80),
		})
		finalState = &planFinalState{
			actions:      actions,
			reason:       reason,
			targetMsgID:  targetMsgID,
			unknownWords: unknownWords,
			replyNeeded:  replyNeeded,
			quote:        quote,
			needsAction:  needsAction,
		}
		return agentcore.StepDecision{Action: agentcore.StepProceed}
	}

	// —— 工具执行（RunTurn 的机械回填只负责顺序，业务记账都在这里） ——
	execute := func(_ context.Context, tc llm.ToolCall, round int) (string, error) {
		toolName := tc.Function.Name

		// 护栏已判定死循环：同一批里剩下的调用全部补一条"未执行"，
		// 保证 assistant tool_calls 与 tool 消息仍然配对（不再计数）。
		if loopAborted {
			const abortMsg = "检测到工具重复调用死循环，本次未执行。"
			tool.RecordToolCallEvent(eventMsg, eventTurnID, tc.ID, toolName, tc.Function.Arguments, round)
			tool.RecordToolResultEvent(eventMsg, eventTurnID, tc.ID, toolName, false, abortMsg, time.Now(), round)
			return abortMsg, nil
		}

		toolCallCount++
		toolCallNames = append(toolCallNames, toolName)

		toolArgs, parseErr := parseToolArgs(tc.Function.Arguments)
		if parseErr != nil {
			logger.Sugar.Warnw("PlanFC 解析工具参数失败", "tool", toolName, "error", parseErr)
			failMsg := fmt.Sprintf("参数解析失败: %v", parseErr)
			tool.RecordToolCallEvent(eventMsg, eventTurnID, tc.ID, toolName, tc.Function.Arguments, round)
			tool.RecordToolResultEvent(eventMsg, eventTurnID, tc.ID, toolName, false, failMsg, time.Now(), round)
			return failMsg, nil
		}

		// 循环护栏：同一工具 + 完全相同的参数已经调用过，就不再重复执行。
		// 第 2 次回放上次结果并提示换策略；第 3 次判定死循环，直接硬停收尾。
		verdict, times, cached := loopGuard.check(toolName, toolArgs)
		if verdict != loopOK {
			var notice string
			if verdict == loopAbort {
				notice = loopAbortNotice(toolName, times)
			} else {
				notice = loopWarnNotice(toolName, times, cached)
			}
			logger.Sugar.Warnw("PlanFC 循环护栏拦截重复工具调用",
				"tool", toolName, "times", times, "verdict", int(verdict))
			tool.RecordToolCallEvent(eventMsg, eventTurnID, tc.ID, toolName, tc.Function.Arguments, round)
			tool.RecordToolResultEvent(eventMsg, eventTurnID, tc.ID, toolName, false, notice, time.Now(), round)
			trace = append(trace, types.RoundRecord{
				Round:      round,
				Phase:      "tool_exec",
				ToolName:   toolName,
				ToolResult: types.Truncate(notice, 200),
			})
			if verdict == loopAbort {
				loopAborted = true
			}
			return notice, nil
		}

		logger.Sugar.Infow("PlanFC 执行工具", "tool", toolName, "round", round, "total_calls", toolCallCount)
		// P2 影子写入：先记调用（arguments 保留模型原始 JSON），执行完再记结果。
		toolStartedAt := time.Now()
		tool.RecordToolCallEvent(eventMsg, eventTurnID, tc.ID, toolName, tc.Function.Arguments, round)

		if toolName == "describe_image" {
			if check, ok := toolArgs["check_self"].(bool); ok && check {
				selfCheckUsed = true
			}
		}

		var toolResult string
		// toolShow 决定这份结果是否进入回调给回复器的上下文：
		// 失败结果不进去，避免回复器把"调用失败"当成事实依据。
		toolShow := true
		if toolExecutor != nil {
			results, execErr := toolExecutor.ExecuteToolsWithNameCtx(
				bctx, &types.DecisionResult{}, processedMsg, toolName, toolArgs)
			if execErr != nil {
				toolResult = fmt.Sprintf("工具执行失败: %v", execErr)
				toolShow = false
			} else {
				var succeeded, show bool
				toolResult, succeeded, show = formatToolResults(results)
				if succeeded {
					// 只有 done 才算"做成了事"；started/skipped 不算，避免 DidAction 虚高。
					toolSucceeded = true
				}
				if !show {
					toolShow = false
				}
			}
		} else {
			toolResult = "工具执行器不可用"
			toolShow = false
		}

		logger.Sugar.Debugw("PlanFC 工具执行结果", "round", round, "tool", toolName, "result_preview", types.Truncate(toolResult, 300))

		// 动态注入 tool_search 发现的隐藏工具，使其在后续轮次可被真正调用
		if toolName == "tool_search" {
			if q, _ := toolArgs["query"].(string); q != "" {
				discovered := dm.findDeferredToolsByQueryFor(q, toolSet.All)
				if len(discovered) > 0 {
					tools = mergeToolDefs(tools, discovered)
					toolSet.Visible = mergeVisibleToolDefs(toolSet.Visible, discovered)
					logger.Sugar.Infow("PlanFC 动态注入 tool_search 发现的工具",
						"query", q, "discovered", len(discovered))
					// tool_search 的内置实现只遍历内置工具表，看不到扩展的 deferred 工具，
					// 因此它返回的"未找到"与这里的真实注入相矛盾——模型读到"未找到"会误以为
					// 工具不可用而反复搜索（实测绕了 4 圈）。这里用注入结果覆盖 tool_result，
					// 让模型看到"已发现工具组"这一一致的成功信号，直接上手调用已注入的工具。
					var grpName, guideMsg string
					var names []string
					dup := map[string]bool{}
					appendName := func(n string) {
						k := strings.ToLower(n)
						if !dup[k] {
							dup[k] = true
							names = append(names, n)
						}
					}
					for _, d := range discovered {
						if d.Group != "" {
							if grpName == "" {
								grpName = d.Group
							}
							appendName(d.Group)
						}
						appendName(d.Name)
					}
					if grpName != "" {
						toolResult = fmt.Sprintf("已发现并注册隐藏工具组「%s」（共 %d 个工具：%s），可直接调用。用法见下方「已发现的工具组使用指南」。",
							grpName, len(discovered), strings.Join(names, ","))
					} else {
						toolResult = fmt.Sprintf("已发现并注册 %d 个隐藏工具：%s",
							len(discovered), strings.Join(names, ","))
					}
					// 总纲跟随发现注入：把被注册工具组的使用教程拼进当轮消息，让模型读到即可上手
					if guide := collectToolGuides(discovered); guide != "" {
						guideMsg = "【已发现的工具组使用指南】按此教程操作，其余不用理会：\n\n" + guide
					} else {
						guideMsg = toolResult
					}
					// 注意：不在此处单独追加 user 消息——OpenAI 兼容 API 要求 role=tool 结果必须
					// 紧跟带 tool_calls 的 assistant 消息，中间插入 user 会破坏该链导致
					// "Messages with role 'tool' must be a response to a preceding message with 'tool_calls'"。
					// 因此把指南内容合并进 toolResult，随 tool 消息一起返回。
					toolResult = guideMsg
				}
			}
		}

		tool.RecordToolResultEvent(eventMsg, eventTurnID, tc.ID, toolName, toolShow, toolResult, toolStartedAt, round)
		appendAccumulatedToolResult(&accumulatedToolResults, round, toolName, toolResult, toolShow)
		// 记下结果：护栏下次拦到同一调用时直接回放，不用再执行一遍。
		loopGuard.recordResult(toolName, toolArgs, toolResult)

		trace = append(trace, types.RoundRecord{
			Round:      round,
			Phase:      "tool_exec",
			ToolName:   toolName,
			ToolResult: types.Truncate(toolResult, 200),
		})
		return toolResult, nil
	}

	onStepEnd := func(step int, messages []llm.ChatMessage) agentcore.StepDecision {
		tool.RecordStepEndEvent(eventMsg, eventTurnID, step)
		if loopAborted {
			return agentcore.StepDecision{Action: agentcore.StepFinish, Reason: agentcore.StopGuard}
		}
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
			toolIdxByRound = append(toolIdxByRound, batch)
		}
		// 本轮结束后折叠更早的工具结果：最近 keepToolRounds 轮保全文，更早的只留开头。
		for foldedRounds < len(toolIdxByRound)-keepToolRounds {
			for _, idx := range toolIdxByRound[foldedRounds] {
				if idx >= 0 && idx < len(messages) {
					messages[idx].Content = foldToolResult(messages[idx].Content)
				}
			}
			foldedRounds++
		}
		return agentcore.StepDecision{}
	}

	// —— 机械循环 ——
	// 工具额度由本函数的 toolBudgetExhausted 策略管（要回灌事件与提示），这里不设上限。
	turn, err := agentcore.RunTurn(context.Background(), fcProvider, messages, tools, execute, agentcore.TurnOptions{
		MaxSteps:     fcMaxRounds,
		MaxTools:     -1,
		ResolveTools: func(int) []llm.ToolDefinition { return tools },
		OnStepStart:  onStepStart,
		OnResponse:   onResponse,
		OnStepEnd:    onStepEnd,
	})
	roundsUsed := turn.Steps
	stopReason := turn.StopReason
	if err != nil {
		logger.Sugar.Errorw("PlanFC ChatWithTools 失败", "round", roundsUsed, "error", err)
		trace = append(trace, types.RoundRecord{
			Round: roundsUsed, Phase: "thinking",
			Thought: fmt.Sprintf("LLM调用失败: %v", err),
		})
		return dm.fallbackReplyResult(fmt.Sprintf("（推理循环LLM失败，降级回复: %v）", err), trace), agentcore.StopError, nil
	}

	// 模型没输出决策 JSON、也没用过工具：按弱模型降级，避免空转后静默。
	if unsupportedFC {
		return &types.LoopResult{
			Decision: &types.DecisionResult{
				Thought:     fmt.Sprintf("（模型不支持 Function Calling: %s）", types.Truncate(unsupportedContent, 80)),
				Actions:     []string{"reply"},
				ThinkLevel:  0,
				ReplyNeeded: true,
				Confidence:  0.3,
			},
			AccumulatedContext: baseContext,
			Signal:             types.SignalReply,
		}, stopReason, nil
	}

	// 达到最大轮次 / 护栏硬停 → 强制收尾（不再由代码替模型决定"一定要回"）
	if finalState == nil {
		logger.Sugar.Warnw("PlanFC 循环结束，强制收尾",
			"rounds_used", roundsUsed, "max_rounds", fcMaxRounds, "tool_calls", toolCallCount)
		dm.saveFCAggregatedTrace(processedMsg, sessID, roundsUsed, toolCallCount, toolCallNames, lastThought)
		if lastResp != nil {
			dm.saveFCPreview(sessID, sessName, processedMsg, turn.Messages, lastResp, roundsUsed)
		}
		var replyCtx *types.ReplyContextBuffer
		if bctx != nil {
			replyCtx = bctx.ReplyContextBuffer
		} else if toolExecutor != nil {
			replyCtx = toolExecutor.GetReplyContextBuffer()
		}
		note := fmt.Sprintf("（推理循环强制收尾：共%d轮、%d次工具调用）", roundsUsed, toolCallCount)
		// 语音只在"真的被接受、会进入合成"时才算已执行；音色不可用等 skipped 状态不会被保留。
		voiceExecuted := bctx != nil && bctx.Voice != nil && bctx.Voice.Requested
		res := dm.finishFCResult(lastDecision, lastThought, hasPendingTask, voiceExecuted, replyCtx, trace, note)
		if res != nil && res.Decision != nil {
			// 收尾时也以工具结果为准：只有 done 才算做成，否则别让回复器替它宣称完成。
			res.Decision.DidAction = toolSucceeded
			res.Decision.ToolCallNeeded = toolCallCount > 0
			res.AccumulatedContext = accumulatedToolResults.String()
		}
		return res, stopReason, nil
	}

	// 保存聚合追踪（前端只显示一个 Planner 处理）
	dm.saveFCAggregatedTrace(processedMsg, sessID, roundsUsed, toolCallCount, toolCallNames, lastThought)
	// 保存最终预览（只在 FC 结束时保存一次，避免前端显示多个 Planner）
	if lastResp != nil {
		dm.saveFCPreview(sessID, sessName, processedMsg, turn.Messages, lastResp, roundsUsed)
	}

	// 收集 ReplyContextBuffer：用本轮显式上下文里的那份，
	// 不读执行器上的共享缓冲区（跨群并发时那份可能已经属于别的会话）。
	var replyCtx *types.ReplyContextBuffer
	if bctx != nil {
		replyCtx = bctx.ReplyContextBuffer
	} else if toolExecutor != nil {
		replyCtx = toolExecutor.GetReplyContextBuffer()
	}

	actions := finalState.actions
	reason := finalState.reason
	replyNeeded := finalState.replyNeeded
	needsAction := finalState.needsAction
	confidence := 0.8
	if !replyNeeded {
		confidence = 0.6
	}
	// 有"待执行任务"（如跨群带话）：无论模型是否判定 no_reply，都强制回复执行，
	// 否则跨群任务会因"没有新的用户发言"被跳过，任务无法传达。
	if hasPendingTask {
		replyNeeded = true
		confidence = 0.9
		if !slices.Contains(actions, "reply") {
			actions = append(actions, "reply")
		}
	}

	// 将 PlanFC 中调用的工具名填入 ActionObjects，供终端日志显示
	var actionObjects []types.ActionObject
	for _, name := range toolCallNames {
		actionObjects = append(actionObjects, types.ActionObject{ToolName: name})
	}

	return &types.LoopResult{
		Decision: &types.DecisionResult{
			Thought:         reason,
			Actions:         actions,
			ActionObjects:   actionObjects,
			ThinkLevel:      0,
			TargetMessageID: finalState.targetMsgID,
			Quote:           finalState.quote,
			UnknownWords:    finalState.unknownWords,
			ReplyNeeded:     replyNeeded,
			NeedsAction:     needsAction,
			DidAction:       toolSucceeded,
			ToolCallNeeded:  toolCallCount > 0,
			Confidence:      confidence,
			ReplyReference:  dm.formatReplyContextForDecision(replyCtx),
			SelfCheckUsed:   selfCheckUsed,
		},
		// 工具结果回传：回复器在 reply_reference 为空时用 extractToolResultsOnly 兜底。
		// 只含工具段、不含聊天记录，避免与 chatHistory 重复。
		AccumulatedContext: accumulatedToolResults.String(),
		Signal:             types.SignalReply,
		Trace:              trace,
	}, stopReason, nil
}

// formatToolResults 把工具执行结果收成唯一的结果文本，并回报"是否做成/是否可展示"。
// 与私聊、办公共用 agentcore.FormatToolOutcomes，不再各自拼 parts。
func formatToolResults(results []types.ToolResult) (text string, succeeded, show bool) {
	show = true
	outcomes := make([]agentcore.ToolOutcome, 0, len(results))
	for _, r := range results {
		switch r.EffectiveStatus() {
		case types.ToolStatusDone:
			succeeded = true
			outcomes = append(outcomes, agentcore.ToolOutcome{OK: true, Content: r.Result})
		case types.ToolStatusStarted, types.ToolStatusSkipped:
			outcomes = append(outcomes, agentcore.ToolOutcome{OK: true, Content: r.Result})
		default:
			show = false
			outcomes = append(outcomes, agentcore.ToolOutcome{OK: false, Content: r.Error})
		}
	}
	return agentcore.FormatToolOutcomes(outcomes), succeeded, show
}

// Package agentcore 的回合循环：调用模型、执行工具、把结果回填、再调用，
// 直到模型不再要工具或触达上限。
//
// 它只做机械部分，不解释业务语义：要不要回、回什么、怎么措辞由入口决定。
// 一次请求是一步，工具结果作为下一步的输入；步数与工具次数是保险丝，不是业务闸门。
package agentcore

import (
	"context"
	"strings"
	"time"

	"YaraFlow/internal/llm"
)

// 回合结束原因。
const (
	StopCompleted = "completed" // 模型不再要工具
	StopMaxSteps  = "max_steps"
	StopMaxTools  = "max_tools"
	StopGuard     = "guard"   // 入口策略判定卡死/死循环，主动收尾
	StopBlocked   = "blocked" // pre-step 拒绝，这一步不花模型调用
	StopError     = "error"
	StopAborted   = "aborted"
)

// ToolFunc 执行一次工具调用，返回要回填给模型的最终内容。
// step 是这次调用发生在回合内的第几步，用于事件与追踪。
// 返回 error 时，循环会把它变成 `Error: <message>`，不中断回合。
type ToolFunc func(ctx context.Context, call llm.ToolCall, step int) (string, error)

// StepAction 入口策略对一步的处置。
type StepAction int

const (
	// StepProceed 走机械默认：有工具调用就执行，没有就收尾。
	StepProceed StepAction = iota
	// StepRetry 追加 Messages 后进入下一步，不执行本轮工具。
	// 调用方负责补齐协议配对（带 tool_calls 的 assistant 后面必须跟 tool 消息）。
	StepRetry
	// StepFinish 立即结束回合，不再请求模型。
	StepFinish
)

// StepDecision 一步的处置结果。
type StepDecision struct {
	Action StepAction
	// Messages StepRetry 时追加到上下文末尾的消息。
	Messages []llm.ChatMessage
	// Reason StepFinish 时的结束原因，空则按 completed。
	Reason string
}

// TurnOptions 一次回合的机械参数与入口策略钩子；零值使用默认值（8 步 / 12 次工具）。
type TurnOptions struct {
	MaxSteps int
	// MaxTools 工具调用总次数上限；负数表示不设上限，由入口策略自己管。
	MaxTools int
	// StepTimeout 单步模型调用上限；0 表示只受 ctx 约束。
	StepTimeout time.Duration
	// ResolveTools 每步重新解析工具面。
	// nil 时使用 RunTurn 传入的静态列表。
	ResolveTools func(step int) []llm.ToolDefinition
	// BeforeStep 每步请求前调用：可改写上下文（压缩/裁剪），
	// 或返回 StepFinish 直接拒绝这一步——拒绝不消耗步数、不花模型调用。
	// 返回的 messages 为 nil 表示不修改。
	BeforeStep func(step int, messages []llm.ChatMessage) ([]llm.ChatMessage, StepDecision)
	// OnStepStart 每次请求模型前调用（step 从 1 开始）。
	OnStepStart func(step int)
	// OnResponse 拿到模型响应后、执行工具前调用。可以就地修正响应
	// （归一 tool_call ID、把漂移的 JSON 动作还原成调用），并决定这一步怎么走。
	OnResponse func(step int, resp *llm.ToolCallResponse, messages []llm.ChatMessage) StepDecision
	// OnStepEnd 一步结束（重试/工具执行完）后调用，messages 是该步结束时的上下文，
	// 可原地修改已追加的消息（如折叠过期的工具结果）。
	// 返回 StepFinish 立即收尾；返回 StepRetry 会把 Messages 注入下一步
	// （等待结果、steer 输入都在这个边界进入）。
	OnStepEnd func(step int, messages []llm.ChatMessage) StepDecision
}

// TurnResult 一次回合的结果。
type TurnResult struct {
	// Content 模型最后一次不带工具调用的正文（已去空白）。
	Content string
	// Steps 实际走了几步。
	Steps int
	// ToolCalls 实际执行的工具次数（不含被上限拦下的）。
	ToolCalls int
	// Tokens 本回合累计的 prompt + completion。
	Tokens int
	// StopReason 见 Stop* 常量。
	StopReason string
	// Response 最后一次模型响应（收尾轮或最后一轮工具调用轮）；调用失败时为 nil。
	Response *llm.ToolCallResponse
	// Messages 回合结束时的完整上下文（含追加的 assistant/tool 消息）。
	Messages []llm.ChatMessage
}

const (
	defaultTurnSteps = 8
	defaultTurnTools = 12
)

// RunTurn 跑完一个回合。
//
// 返回的 Messages 是回合结束时的完整上下文（原 messages + 追加的工具往返）。
func RunTurn(
	ctx context.Context,
	provider llm.ToolCallingProvider,
	messages []llm.ChatMessage,
	tools []llm.ToolDefinition,
	execute ToolFunc,
	opts TurnOptions,
) (*TurnResult, error) {
	maxSteps := opts.MaxSteps
	if maxSteps <= 0 {
		maxSteps = defaultTurnSteps
	}
	maxTools := opts.MaxTools
	if maxTools == 0 {
		maxTools = defaultTurnTools
	}

	res := &TurnResult{StopReason: StopMaxSteps}
	for step := 1; step <= maxSteps; step++ {
		if err := ctx.Err(); err != nil {
			res.StopReason = StopAborted
			res.Messages = messages
			return res, err
		}
		if opts.BeforeStep != nil {
			rewritten, decision := opts.BeforeStep(step, messages)
			if decision.Action == StepFinish {
				res.StopReason = decision.Reason
				if res.StopReason == "" {
					res.StopReason = StopBlocked
				}
				res.Messages = messages
				return res, nil
			}
			if rewritten != nil {
				messages = rewritten
			}
		}
		res.Steps = step
		stepTools := tools
		if opts.ResolveTools != nil {
			stepTools = opts.ResolveTools(step)
		}
		if opts.OnStepStart != nil {
			opts.OnStepStart(step)
		}

		stepCtx := ctx
		cancelStep := func() {}
		if opts.StepTimeout > 0 {
			stepCtx, cancelStep = context.WithTimeout(ctx, opts.StepTimeout)
		}
		resp, err := llm.ChatWithToolsWithContext(stepCtx, provider, messages, stepTools)
		cancelStep()
		if err != nil {
			res.StopReason = StopError
			res.Messages = messages
			if opts.OnStepEnd != nil {
				opts.OnStepEnd(step, messages)
			}
			return res, err
		}
		if resp == nil {
			res.StopReason = StopError
			if opts.OnStepEnd != nil {
				opts.OnStepEnd(step, messages)
			}
			break
		}
		res.Response = resp
		res.Tokens += resp.PromptTokens + resp.CompletionTokens

		decision := StepDecision{}
		if opts.OnResponse != nil {
			decision = opts.OnResponse(step, resp, messages)
		}
		switch decision.Action {
		case StepFinish:
			res.Content = strings.TrimSpace(resp.Content)
			res.StopReason = decision.Reason
			if res.StopReason == "" {
				res.StopReason = StopCompleted
			}
			res.Messages = messages
			if opts.OnStepEnd != nil {
				opts.OnStepEnd(step, messages)
			}
			return res, nil
		case StepRetry:
			messages = append(messages, decision.Messages...)
			var finished bool
			var reason string
			messages, finished, reason = applyStepEnd(opts, step, messages)
			if finished {
				res.Content = strings.TrimSpace(resp.Content)
				res.StopReason = reason
				res.Messages = messages
				return res, nil
			}
			continue
		}

		// 没有工具调用 = 模型给出结论，回合结束。
		if len(resp.ToolCalls) == 0 {
			var finished bool
			var reason string
			messages, finished, reason = applyStepEnd(opts, step, messages)
			res.Content = strings.TrimSpace(resp.Content)
			res.StopReason = StopCompleted
			if finished {
				res.StopReason = reason
			}
			res.Messages = messages
			return res, nil
		}

		messages = append(messages, llm.NewAssistantToolCalls(resp.Content, resp.ToolCalls))
		for _, call := range resp.ToolCalls {
			if maxTools > 0 && res.ToolCalls >= maxTools {
				// 每个 tool_call 都必须有配对的 tool 消息，否则下一轮请求不合法。
				messages = append(messages, llm.NewToolMessage(call.ID, call.Function.Name,
					"Error: 工具调用次数到上限，先收尾，把已经看到的信息汇报出来"))
				res.StopReason = StopMaxTools
				continue
			}
			res.ToolCalls++
			out, execErr := execute(ctx, call, step)
			if execErr != nil {
				out = toolErrorContent(execErr)
			}
			if strings.TrimSpace(out) == "" {
				out = "工具执行完成，无返回结果"
			}
			messages = append(messages, llm.NewToolMessage(call.ID, call.Function.Name, out))
		}
		var finished bool
		var reason string
		messages, finished, reason = applyStepEnd(opts, step, messages)
		if finished {
			res.StopReason = reason
			res.Messages = messages
			return res, nil
		}
	}
	res.Messages = messages
	return res, nil
}

// applyStepEnd 调用步结束钩子：Finish 立刻收尾，Retry 把消息注入下一步。
// 返回追加后的上下文、是否收尾、收尾原因。
func applyStepEnd(opts TurnOptions, step int, messages []llm.ChatMessage) ([]llm.ChatMessage, bool, string) {
	if opts.OnStepEnd == nil {
		return messages, false, ""
	}
	decision := opts.OnStepEnd(step, messages)
	switch decision.Action {
	case StepFinish:
		if decision.Reason == "" {
			return messages, true, StopCompleted
		}
		return messages, true, decision.Reason
	case StepRetry:
		return append(messages, decision.Messages...), false, ""
	}
	return messages, false, ""
}

// toolErrorContent 把执行错误变成模型能读的工具结果。
// 工具失败是普通结果，用 `Error: <message>` 表达，不结束回合。
func toolErrorContent(err error) string {
	return "Error: " + err.Error()
}

package agentbase

// observer.go 模型调用的实况推送与计量回调。
//
// 各智能体传入自己的角色标签（如「视觉理解」「文献解析」），控制台据此在同一块
// 实况屏里区分来源；计量回调让 Go 侧智能体的模型调用一并进入「运行实况」统计。

import (
	"strings"
	"time"
	"unicode/utf8"
)

// Observer 实况观察者与模型计量回调
type Observer struct {
	// Begin 实况开始
	Begin func(role string)
	// Model 本轮实际使用的模型名（解析端点后上报，实况屏据此显示「当前模型」）
	Model func(role, model string)
	// Delta 实况增量（kind: think/content）
	Delta func(role, kind, text string)
	// End 实况结束
	End func(role string)
	// Tool 工具调用登记（名称 + 原始参数串），由装配层桥接到控制台实况。
	Tool func(role, name, args string)
	// ToolResult 工具结果登记（名称 + 三态 + 一句人话），与 Tool 成对出现；nil 时行为不变。
	ToolResult func(role, name string, state ToolResultState, summary string)
	// Meter 模型调用计量（model 为实际路由模型名，agent 为该次调用的智能体标识，
	// promptGen 为预填充耗时，generation 为生成耗时，firstToken 为首个增量延迟）
	Meter func(model, agent string, prompt, completion, cached int64, promptGen, generation, firstToken time.Duration, estimated bool)
	// Context 最近一次调用的上下文占用（model 为实测模型名，tokens 为输入 token 数）
	Context func(model string, tokens int64)
	// KV 引擎 KV 前缀缓存的运行统计（仅进程内引擎回传时触发；agent 为该次调用的智能体标识）
	KV func(agent string, stats KVCacheStats)
}

// ToolResultState 工具结果三态：只描述「动作是否有证据表明在桌面上生效」。
//
// 未知不是失败：超时、取消、证据不足都归入 Unknown，既不当成功也不当失败。
type ToolResultState string

const (
	// ToolApplied 有证据（前后指纹变化、查询式核对成功）表明动作已生效。
	ToolApplied ToolResultState = "applied"
	// ToolNotApplied 有证据表明动作未生效（工具明确拒绝/失败）。
	ToolNotApplied ToolResultState = "not_applied"
	// ToolUnknown 证据不足（超时、取消、无法观测），既不当成功也不当失败。
	ToolUnknown ToolResultState = "unknown"
)

// Label 返回三态的实况显示文案。
func (s ToolResultState) Label() string {
	switch s {
	case ToolApplied:
		return "已生效"
	case ToolNotApplied:
		return "未生效"
	default:
		return "⚠ 状态未确认"
	}
}

// Normalize 把空值/非法值归一为 Unknown，避免调用方误把未知当成功。
func (s ToolResultState) Normalize() ToolResultState {
	switch s {
	case ToolApplied, ToolNotApplied:
		return s
	default:
		return ToolUnknown
	}
}

// ReportToolCall 上报一次真正派发的工具调用（名称 + 原始参数串）。
//
// 供不经过模型、但确实执行了桌面查询的链级动作登记实况，必须与
// ReportToolResult 成对使用；未注入 Tool 回调时静默（行为不变）。
func ReportToolCall(role, name, args string) {
	observeTool(strings.TrimSpace(role), strings.TrimSpace(name), args)
}

// ReportToolResult 上报一次工具结果（名称 + 三态 + 一句人话）。
//
// 与 observeTool 上报的调用行成对出现；未注入 ToolResult 回调时静默（行为不变）。
func ReportToolResult(role, name string, state ToolResultState, summary string) {
	observerMu.Lock()
	fn := observer.ToolResult
	observerMu.Unlock()
	if fn == nil {
		return
	}
	fn(strings.TrimSpace(role), strings.TrimSpace(name), state.Normalize(), strings.TrimSpace(summary))
}

// SetObserver 注入实况观察者与计量回调（app 层启动时调用）
func SetObserver(o Observer) {
	observerMu.Lock()
	defer observerMu.Unlock()
	observer = o
}

// observeBegin 通知实况开始
func observeBegin(role string) {
	observerMu.Lock()
	fn := observer.Begin
	observerMu.Unlock()
	if fn != nil {
		fn(role)
	}
}

// observeModel 通知本轮实际使用的模型名
func observeModel(role, model string) {
	observerMu.Lock()
	fn := observer.Model
	observerMu.Unlock()
	if fn != nil {
		fn(role, model)
	}
}

// observeDelta 通知实况增量（kind: think/content）
func observeDelta(role, kind, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	observerMu.Lock()
	fn := observer.Delta
	observerMu.Unlock()
	if fn != nil {
		fn(role, kind, text)
	}
}

// observeTool 通知一次工具调用（未注入 Tool 回调时静默）。
func observeTool(role, name, args string) {
	observerMu.Lock()
	fn := observer.Tool
	observerMu.Unlock()
	if fn != nil {
		fn(role, name, args)
	}
}

// observeEnd 通知实况结束
func observeEnd(role string) {
	observerMu.Lock()
	fn := observer.End
	observerMu.Unlock()
	if fn != nil {
		fn(role)
	}
}

// observeContext 通知一次模型调用的上下文占用（未注入 Context 回调时静默）。
func observeContext(model string, tokens int64) {
	if tokens <= 0 {
		return
	}
	observerMu.Lock()
	fn := observer.Context
	observerMu.Unlock()
	if fn != nil {
		fn(model, tokens)
	}
}

// reportModelCall 把一次调用计入「运行实况」的模型计量：
// 优先用服务端回传的真实 usage，缺失时按请求体与输出文本长度估算（标记 estimated）。
// agent 为该次调用的智能体标识，供调用频次统计与热点白名单自动维护使用。
func reportModelCall(agent, model string, requestBody []byte, reply Reply, elapsed time.Duration) {
	observerMu.Lock()
	fn := observer.Meter
	kvFn := observer.KV
	observerMu.Unlock()
	// KV 统计独立于 token 计量：没有 usage 的调用同样可能是缓存命中。
	if kvFn != nil && reply.Usage != nil && reply.Usage.KV != nil {
		kvFn(agent, *reply.Usage.KV)
	}
	if reply.Usage != nil && reply.Usage.Prompt > 0 {
		observeContext(model, reply.Usage.Prompt)
	}
	if fn == nil {
		return
	}
	if reply.Usage != nil && (reply.Usage.Prompt > 0 || reply.Usage.Completion > 0) {
		cached := reply.Usage.PromptCacheHitTokens
		if cached <= 0 {
			cached = reply.Usage.CachedTokens
		}
		if reply.Usage.PromptTokensDetails != nil {
			cached = reply.Usage.PromptTokensDetails.CachedTokens
		}
		// 速度按纯生成耗时计：优先用引擎回报的 gen_ms，避免把预填充
		// 与模型装载算进 token/s（长上下文下会把速度压到三分之一）。
		generation := elapsed
		if reply.Usage.GenerationMS > 0 {
			generation = time.Duration(reply.Usage.GenerationMS * float64(time.Millisecond))
		}
		// 输入速度同理只算预填充：prefill_ms 缺失（外部服务）时记 0，不拿总耗时顶替。
		var promptGen time.Duration
		if reply.Usage.PromptMS > 0 {
			promptGen = time.Duration(reply.Usage.PromptMS * float64(time.Millisecond))
		}
		var firstToken time.Duration
		if reply.Usage.FirstTokenMS > 0 {
			firstToken = time.Duration(reply.Usage.FirstTokenMS * float64(time.Millisecond))
		}
		fn(model, agent, reply.Usage.Prompt, reply.Usage.Completion, cached, promptGen, generation, firstToken, false)
		return
	}
	completion := int64(utf8.RuneCountInString(StringOf(reply.Message.Content)) +
		utf8.RuneCountInString(reply.Reasoning))
	for _, call := range reply.Message.ToolCalls {
		completion += int64(utf8.RuneCountInString(call.Function.Arguments))
	}
	prompt := int64(utf8.RuneCountInString(string(requestBody))) / 3
	fn(model, agent, prompt, completion, 0, 0, elapsed, 0, true)
}

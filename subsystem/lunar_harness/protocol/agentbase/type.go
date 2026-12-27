package agentbase

// type.go 共享智能体模型调用的类型定义（OpenAI v1 兼容）。
//
// 本包只承载「模型怎么调用」这一层基础设施：视觉理解与文献解析等智能体各自
// 持有自己的提示词、工具与处理管线，但不必再各写一份 SSE 解析与工具调用回填。

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"time"

	"LunarSubsystem/LunarHarness/protocol/loopguard"
)

// Message OpenAI v1 协议中的单条对话消息
type Message struct {
	// Role 角色（system/user/assistant/tool）
	Role string `json:"role"`
	// Content 内容（文本或图文片段数组）
	Content any `json:"content"`
	// ToolCalls 模型请求的工具调用（assistant 消息）
	ToolCalls []ToolCall `json:"tool_calls,omitempty"`
	// ToolCallID 工具结果对应的调用 ID（tool 消息）
	ToolCallID string `json:"tool_call_id,omitempty"`
}

// ContentPart 图文混排内容片段
type ContentPart struct {
	// Type 内容类型（text/image_url/video）
	Type string `json:"type"`
	// Text 文本内容（type=text）
	Text string `json:"text,omitempty"`
	// ImageURL 图片地址（type=image_url）
	ImageURL *ImageURL `json:"image_url,omitempty"`
	// Video 视频地址（type=video）
	Video *VideoURL `json:"video,omitempty"`
}

// ImageURL 图片地址；缩放由原生媒体层完成，句柄叠印只用于视觉理解
type ImageURL struct {
	// URL 原始资源地址或 data URI
	URL string `json:"url"`
	// Handle 资源句柄；仅在视觉理解路径由引擎叠印到画面，
	// 生成/放大的参考图不得携带（它们直接读取原图字节）。
	Handle string `json:"handle,omitempty"`
	// Detail 视觉细节档位（对应 OpenAI image_url.detail 语义）：
	// "low" 走缩略图档（长边 512），空 / "auto" / "high" 保持默认档（长边 1024）；
	// 具体像素仍由原生媒体层定档，调用方只声明用途档位。
	Detail string `json:"detail,omitempty"`
}

// VideoURL 视频地址；抽帧尺寸/数量/帧率由原生媒体层自动定档
type VideoURL struct {
	URL    string  `json:"url"`
	Handle string  `json:"handle,omitempty"`
	Start  float64 `json:"start,omitempty"`
	End    float64 `json:"end,omitempty"`
}

// ToolCall 模型返回的工具调用
type ToolCall struct {
	// ID 调用 ID
	ID string `json:"id"`
	// Type 调用类型（function）
	Type string `json:"type"`
	// Function 函数名与 JSON 参数串
	Function ToolFunction `json:"function"`
}

// ToolFunction 工具调用的函数体
type ToolFunction struct {
	// Name 函数名
	Name string `json:"name"`
	// Arguments JSON 参数串
	Arguments string `json:"arguments"`
}

// ToolDefinition 暴露给模型的工具定义
type ToolDefinition struct {
	// Type 工具类型（function）
	Type string `json:"type"`
	// Function 函数描述
	Function ToolFunctionDef `json:"function"`
}

// ToolFunctionDef 工具的函数描述体
type ToolFunctionDef struct {
	// Name 函数名
	Name string `json:"name"`
	// Description 函数说明
	Description string `json:"description"`
	// Parameters JSON Schema 参数结构
	Parameters map[string]any `json:"parameters"`
}

// ChatOptions 单次模型调用的可选项
type ChatOptions struct {
	// Agent 智能体标识：同时决定 KV 快照的 cache_key 与计量统计的桶名。
	// 空时回落到 Role（显示名），中文就会混进计量表与热点名单；
	// 按次执行的智能体（视觉理解、文献解析）必须显式填写自己的 ID。
	Agent string
	// Model 覆盖模型名（空 = 主多模态模型）
	Model string
	// Temperature 采样温度（nil = 沿用服务端默认）
	Temperature *float64
	// HoldLease 调用方已持有模型切换租约（如轻量扫描通道），
	// 不再获取普通调用租约，避免写锁与读锁在同一协程上重入死锁。
	HoldLease bool
	// Extra 额外请求参数（如思考开关），原样并入请求体。
	Extra map[string]any
}

// Reply 一次模型调用的结果（助手消息 + 纯文本 + 思考文本 + 服务端用量）
type Reply struct {
	// Message 助手消息（可能携带工具调用）
	Message Message
	// Text 助手正文的纯文本（已去除首尾空白）
	Text string
	// Reasoning 思考全文（仅流式响应有值）
	Reasoning string
	// AppendOnly 引擎报告该模型只能按「纯追加」复用上下文（混合 / 循环架构）：
	// 调用方必须原样保留已生成段（含思考），下一轮才能命中前缀复用。
	AppendOnly bool
	// ToolCalls 本次响应中的工具调用（按 index 顺序）
	ToolCalls []ToolCall
	// Usage 服务端回传的 token 用量（未回传时为 nil）
	Usage *Usage
	// FinishReason 服务端给出的结束原因（可能为空）
	FinishReason string
}

// StreamRequest 统一模型调用请求：消息与工具允许传入各智能体自己的结构，
// 只要可 JSON 序列化即可，避免每个智能体再写一份 SSE / 实况 / 循环监管。
type StreamRequest struct {
	// Agent 智能体标识（空时用 Role）
	Agent string
	// Role 实况角色标签（推理实况屏显示名）
	Role string
	// Messages 完整消息数组（任意可 JSON 序列化的结构）
	Messages any
	// Tools 工具定义数组（空或 nil 表示不启用工具）
	Tools any
	// ToolChoice 工具选择模式（空 = auto；可传 required / none 强制或禁用工具调用）
	ToolChoice string
	// Model 覆盖模型名（空 = 主多模态模型）
	Model string
	// Temperature 采样温度（nil = 服务端默认）
	Temperature *float64
	// TopP 核采样（nil = 服务端默认）
	TopP *float64
	// RepeatPenalty 重复惩罚（nil = 服务端默认）
	RepeatPenalty *float64
	// Extra 额外请求参数，原样并入请求体（不会覆盖 messages / tools / stream / model）
	Extra map[string]any
	// Headers 额外请求头（如 X-Lunar-Role）
	Headers map[string]string
	// NonStream 为 true 时强制非流式调用
	NonStream bool
	// Silent 为 true 时不登记推理实况（仍执行循环监管与计量）
	Silent bool
	// ManageLive 为 true 时由调用方自行管理实况起止（循环内多轮合并为一轮）
	ManageLive bool
	// Display 仅用于实况推送的正文变换（返回空串表示不推送这段）
	Display func(text string) string
	// DisplayAtEnd 为 true 时正文不逐段推送，流结束后统一规整再推送一次
	DisplayAtEnd bool
	// OnDelta 增量回调：kind 为 "content" 或 "think"，text 为本次新增原文。
	// 仅用于调用方自行消费流式内容（如逐行解析结构化结果），不替代实况推送。
	OnDelta func(kind, text string)
	// OnRestart 人工强制重启后、重新发起同一请求前调用。
	// 用于清空上一次尝试中已经交给 OnDelta 的部分解析结果。
	OnRestart func()
	// HoldLease 调用方已持有模型切换租约
	HoldLease bool
	// InsecureTLS 跳过 TLS 校验（本地自签代理等场景）
	InsecureTLS bool
	// Timeout 单次调用超时（0 = 默认）
	Timeout time.Duration
	// LoopOptions 循环输出检测参数（零值回退默认）
	LoopOptions loopguard.Options
	// ReportTools 为 true 时把工具调用同步登记到推理实况
	ReportTools bool
}

// StatusError 模型服务返回非 200 状态。
type StatusError struct {
	// Status HTTP 状态码
	Status int
	// Body 响应正文（截断后）
	Body string
}

// activeModelCall 一次进行中的模型调用。
// TUI 的「推理实况」用它定位当前调用，并在人工要求时取消本轮请求、原地重新执行。
type activeModelCall struct {
	// id 递增登记序号：并发调用时以最新一条为「当前推理」
	id uint64
	// role 实况角色标签（中断回执展示用）
	role string
	// cancel 取消本轮 HTTP 请求
	cancel context.CancelFunc
	// restarted 是否已请求重启（区分人工中断与上游取消）
	restarted atomic.Bool
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("模型 HTTP %d: %s", e.Status, TruncateRunes(e.Body, 512))
}

// RetryOptions 统一重试策略：循环输出 / 5xx / 网络错误可按需重试。
type RetryOptions struct {
	// MaxAttempts 总尝试次数（含首次；<1 视为 1）
	MaxAttempts int
	// RetryLoop 命中循环输出时重试
	RetryLoop bool
	// RetryStatus 命中 5xx 时重试
	RetryStatus bool
	// RetryNetwork 网络错误（非 StatusError）时重试
	RetryNetwork bool
	// Backoff 第 n 次失败后的等待（n 从 1 开始；nil 不等待）
	Backoff func(attempt int) time.Duration
	// OnRetry 每次将要重试时回调
	OnRetry func(attempt int, err error)
	// Accept 校验成功响应；返回错误视为本次尝试失败并继续重试。
	// 用于「传输成功但内容不可用」的场景（如正文为空），避免调用方再套一层重试。
	Accept func(Reply) error
}

// AgentConfig 标准智能体基座的元数据。
type AgentConfig struct {
	// ID 智能体标识
	ID string
	// Label 实况角色标签
	Label string
	// Timeout 默认模型调用超时
	Timeout time.Duration
	// MaxRounds 工具循环默认上限
	MaxRounds int
	// MaxToolResultRunes 单条工具结果回填上限（负值 = 关闭截断）
	MaxToolResultRunes int
}

// Agent 统一智能体基座：所有 Go 智能体共享的流式调用、实况登记、
// 循环监管与重试入口。
type Agent struct {
	// Config 基座配置
	Config AgentConfig
}

// Usage OpenAI 兼容响应中的 token 用量
type Usage struct {
	// Prompt 上下文 token 数
	Prompt int64 `json:"prompt_tokens"`
	// Completion 输出 token 数
	Completion int64 `json:"completion_tokens"`
	// PromptTokensDetails 输入 token 的细分（提示缓存命中数）
	PromptTokensDetails *PromptTokenDetails `json:"prompt_tokens_details,omitempty"`
	// PromptCacheHitTokens 部分服务端使用的缓存命中字段
	PromptCacheHitTokens int64 `json:"prompt_cache_hit_tokens,omitempty"`
	// CachedTokens 部分服务端使用的缓存命中字段
	CachedTokens int64 `json:"cached_tokens,omitempty"`
	// PromptMS 引擎报告的预填充耗时（毫秒，不含模型装载）
	PromptMS float64 `json:"prefill_ms,omitempty"`
	// GenerationMS 引擎报告的实际生成耗时（毫秒，不含预填充与模型装载）
	GenerationMS float64 `json:"generation_ms,omitempty"`
	// FirstTokenMS 引擎报告的首个增量延迟（毫秒，含预填充）
	FirstTokenMS float64 `json:"first_token_ms,omitempty"`
	// DraftAccepted 投机解码被接受的草稿 token 数
	DraftAccepted int `json:"draft_accepted,omitempty"`
	// DraftProposed 投机解码提出的草稿 token 数
	DraftProposed int `json:"draft_proposed,omitempty"`
	// KV 引擎 KV 前缀缓存的运行统计（进程内引擎每次调用回传的当前值）
	KV *KVCacheStats `json:"kv_cache,omitempty"`
}

// KVCacheStats 引擎 KV 前缀缓存的运行统计。
//
// 这是引擎侧的进程级累计值（不是单次调用的增量），字段名与原生响应里的
// kv_cache 对象一一对应，界面据此判断「快照有没有真的存下来、恢复值不值得」。
type KVCacheStats struct {
	// Tier 本次调用实际使用的保留档位：2 人格 / 1 热点 / 0 一次性
	Tier int `json:"tier"`
	// LiveHits 换 key 前就地命中现场 seq 的次数（零拷贝）
	LiveHits int64 `json:"live_hits"`
	// Saved 惰性保存落成快照的次数
	Saved int64 `json:"saved"`
	// SavedMB 已保存快照的累计体积（MiB）
	SavedMB float64 `json:"saved_mb"`
	// Restored 从快照恢复成功的次数
	Restored int64 `json:"restored"`
	// RestoredMB 恢复搬运的累计体积（MiB）
	RestoredMB float64 `json:"restored_mb"`
	// SkipOversize 单份快照超预算而放弃保存的次数
	SkipOversize int64 `json:"skip_oversize"`
	// SkipShort 公共前缀太短而放弃恢复的次数
	SkipShort int64 `json:"skip_short"`
	// SkipMissing 没有该 key 的快照而回退全量预填充的次数
	SkipMissing int64 `json:"skip_missing"`
	// DroppedBad 快照与当前上下文不兼容被丢弃的次数
	DroppedBad int64 `json:"dropped_bad"`
	// Evicted 预算不足被淘汰的快照数
	Evicted int64 `json:"evicted"`
	// ResidentMB 当前驻留快照总体积（MiB）
	ResidentMB float64 `json:"resident_mb"`
	// Entries 当前驻留快照份数
	Entries int `json:"entries"`
}

// PromptTokenDetails 输入 token 的细分
type PromptTokenDetails struct {
	// CachedTokens 命中提示缓存的输入 token 数
	CachedTokens int64 `json:"cached_tokens"`
}

// ==== 智能体上下文快照（数据导出用） ====

// ContextCall 一次模型调用的上下文快照。
//
// 只在基座内产生：请求 messages 是**当时实际发给模型的那一份**，
// 回复、工具调用与工具结果按发生顺序补齐，供离线还原完整上下文。
type ContextCall struct {
	// Agent 智能体标识（调用方未声明时为空，导出端按显示名兜底匹配）
	Agent string
	// Role 实况角色标签
	Role string
	// Round 该智能体在本进程内的第几次模型调用（从 1 开始，淘汰后仍保持真实序号）
	Round int
	// StartedAt 调用开始时刻
	StartedAt time.Time
	// Elapsed 调用耗时
	Elapsed time.Duration
	// Messages 请求消息快照（JSON 数组）
	Messages json.RawMessage
	// MessagesNote 快照说明（为空表示完整；否则说明省略原因）
	MessagesNote string
	// Reasoning 思考全文
	Reasoning string
	// Content 回复正文
	Content string
	// ToolCalls 回复中的工具调用
	ToolCalls []ToolCall
	// ToolResults 本轮工具调用的执行结果（工具循环回填时登记）
	ToolResults []ContextToolResult
	// Usage 服务端 token 用量
	Usage *Usage
	// FinishReason 服务端结束原因
	FinishReason string
	// Error 调用失败原因（成功时为空）
	Error string
}

// ContextToolResult 一次工具调用的结果快照
type ContextToolResult struct {
	// CallID 对应的工具调用 ID
	CallID string
	// Name 工具名
	Name string
	// Content 回填给模型的工具结果文本
	Content string
	// Done 工具声明任务已达成
	Done bool
	// Error 工具循环中止原因（执行失败时非空）
	Error string
}

// ContextSnapshot 某个智能体的上下文快照集合
type ContextSnapshot struct {
	// Agent 智能体标识
	Agent string
	// Role 实况角色标签
	Role string
	// Calls 保留的调用快照（按发生顺序）
	Calls []ContextCall
	// Created 进程内累计调用次数
	Created int
	// Dropped 因环形上限被淘汰的调用次数
	Dropped int
	// Cap 每个智能体保留的调用次数上限
	Cap int
}

// chatResponse 非流式响应体
type chatResponse struct {
	// Choices 选择项
	Choices []struct {
		// Message 助手消息
		Message Message `json:"message"`
	} `json:"choices"`
	// Usage token 用量
	Usage *Usage `json:"usage"`
	// Error 错误信息
	Error *ChatError `json:"error"`
}

// ChatError 模型错误信息
type ChatError struct {
	// Message 错误文本
	Message string `json:"message"`
}

// streamChunk 流式响应分片
type streamChunk struct {
	// Choices 选择项
	Choices []struct {
		// Delta 增量
		Delta struct {
			// Content 正文增量
			Content string `json:"content"`
			// ReasoningContent 思考增量
			ReasoningContent string `json:"reasoning_content"`
			// Reasoning 部分服务端使用的思考增量字段
			Reasoning string `json:"reasoning"`
			// ToolCalls 工具调用增量
			ToolCalls []struct {
				// Index 调用序号
				Index int `json:"index"`
				// ID 调用 ID（首个分片携带）
				ID string `json:"id"`
				// Type 调用类型
				Type string `json:"type"`
				// Function 函数增量
				Function struct {
					// Name 函数名
					Name string `json:"name"`
					// Arguments 参数串增量
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		// FinishReason 结束原因
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	// Usage token 用量（include_usage 时随最后一个分片回传）
	Usage *Usage `json:"usage"`
	// Error 错误信息
	Error *ChatError `json:"error"`
}

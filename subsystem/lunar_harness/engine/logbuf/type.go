package logbuf

// type.go 可观测核心的数据类型：日志环形缓冲、智能体轮次缓冲、模型调用计量与导出结构。
// 这些类型不依赖任何 TUI 组件，供 console 视图、debugsnap 与 HTTP 导出层共用。

import (
	"time"
)

// ==== 日志管线类型 ====

// LogLine 统一日志管线的单行记录
type LogLine struct {
	Time   time.Time `json:"time"`   // 到达时刻
	Source string    `json:"source"` // 来源通道：stdout / log
	Level  string    `json:"level"`  // 级别：INFO / WARN / ERROR / FATAL（stdout 原始行为 RAW）
	Module string    `json:"module"` // 模块名
	Sub    string    `json:"sub"`    // 子模块名
	Text   string    `json:"text"`   // 纯文本消息体
}

// LogSource 日志视图来源枚举（同时作为「系统日志」屏的分类编号）
type LogSource int

// ==== 智能体流式事件类型 ====

// StreamKind 流式增量类别
type StreamKind string

// StreamEvent 智能体流式事件（由 syncFetch 流式桥推送）
type StreamEvent struct {
	Role string     `json:"role"` // 角色标签：对话者/绘制者/音乐 MV/记忆者/视觉理解/文献解析/网络搜索/主循环
	Kind StreamKind `json:"kind"` // 事件类别
	Text string     `json:"text"` // 增量文本或工具信息
}

// ToolCall 是一次结构化工具调用（名称、完整参数、返回摘要与执行态）。
type ToolCall struct {
	Name   string    `json:"name"`
	Args   string    `json:"args"`
	Result string    `json:"result,omitempty"`
	State  string    `json:"state"` // running / done / failed
	At     time.Time `json:"at"`
}

// AgentTurn 智能体实况屏的单轮渲染内容
type AgentTurn struct {
	Role       string     `json:"role"`       // 角色标签
	Model      string     `json:"model"`      // 本轮实测模型名（由 protocol/agentbase 上报；未知时为空）
	Thinking   string     `json:"thinking"`   // 思考累计文本（完整保留）
	Content    string     `json:"content"`    // 输出累计文本
	Tools      []string   `json:"tools"`      // 工具调用记录（名称+参数摘要）
	Calls      []ToolCall `json:"calls"`      // 结构化工具调用（完整参数与结果）
	Active     bool       `json:"active"`     // 是否进行中
	Phase      string     `json:"phase"`      // 当前步骤（思考中 / 输出中 / 等待工具 / 已结束）
	StartedAt  time.Time  `json:"started_at"` // 开始时刻
	FinishedAt time.Time  `json:"finished_at"`

	// pendingTools 本轮已上报调用、尚未收到结果的工具数。
	// 仅用于判断「轮次结束后是否仍在等工具」，不导出。
	pendingTools int
}

// TurnStoreInfo 实况轮次缓冲的容量与淘汰情况（数据导出写进元信息用）
type TurnStoreInfo struct {
	HistoryCap int // 历史轮次保留上限
	HistoryLen int // 当前保留的历史轮次条数（不含进行中轮次）
	Created    int // 进程启动以来累计完成（归档）的轮数
	Dropped    int // 因上限被淘汰的轮数
	TextCap    int // 单轮思考/输出文本上限（字符；0 表示不截断）
	HasActive  bool
}

// ==== 运行状态类型 ====

// AgentUsage 单个智能体的实测 token 用量。
//
// 只由回传了 usage 的调用累加：命中率的分母与分子必须来自同一批真实 token，
// 否则估算调用会把某个智能体的命中率算歪。
type AgentUsage struct {
	Calls              int64 `json:"calls"`                // 有实测用量的调用次数
	PromptTokens       int64 `json:"prompt_tokens"`        // 输入 token 累计
	CachedPromptTokens int64 `json:"cached_prompt_tokens"` // 命中提示缓存的输入 token 累计
}

// CacheHitRate 该智能体的提示缓存命中率（命中 token / 输入 token），0~1。
func (u AgentUsage) CacheHitRate() float64 {
	if u.PromptTokens == 0 {
		return 0
	}
	return float64(u.CachedPromptTokens) / float64(u.PromptTokens)
}

// DecodedTokens 实际需要预填充的输入 token（输入减去命中）。
func (u AgentUsage) DecodedTokens() int64 {
	return u.PromptTokens - u.CachedPromptTokens
}

// ModelUsage 单个模型的实测生成吞吐（按调用时实际路由的模型名归集）。
type ModelUsage struct {
	Calls            int64         `json:"calls"`             // 有实测用量的调用次数
	CompletionTokens int64         `json:"completion_tokens"` // 输出 token 累计
	GenerationNanos  int64         `json:"generation_nanos"`  // 生成耗时累计（纳秒）
	LastFirstToken   time.Duration `json:"last_first_token"`  // 最近一次首个增量延迟
}

// SpeedTokensPerSec 该模型的输出平均速度（tokens/s）。
func (u ModelUsage) SpeedTokensPerSec() float64 {
	if u.GenerationNanos <= 0 || u.CompletionTokens <= 0 {
		return 0
	}
	return float64(u.CompletionTokens) / (float64(u.GenerationNanos) / float64(time.Second))
}

// ModelCallStats 模型调用累计计量。
//
// 所有累计值都只来自引擎回传的实测 usage 与耗时：没有 usage 的调用不计入
// （只记 UnmeteredCalls），因此界面上的总量、速度、命中率都是可以逐项复核的实测值。
type ModelCallStats struct {
	Calls               int64                 `json:"calls"`                 // 有实测用量的调用次数
	PromptTokens        int64                 `json:"prompt_tokens"`         // 输入（上下文）token 累计
	CompletionTokens    int64                 `json:"completion_tokens"`     // 输出 token 累计
	CachedPromptTokens  int64                 `json:"cached_prompt_tokens"`  // 命中提示缓存的输入 token 累计
	MaxPromptTokens     int64                 `json:"max_prompt_tokens"`     // 单次调用输入 token 峰值
	MaxCompletionTokens int64                 `json:"max_completion_tokens"` // 单次调用输出 token 峰值
	PromptNanos         int64                 `json:"prompt_nanos"`          // 预填充耗时累计（纳秒，仅含有耗时的调用）
	PrefillTokens       int64                 `json:"prefill_tokens"`        // 预填充实际解码的输入 token 累计（与 PromptNanos 同一批调用）
	GenerationNanos     int64                 `json:"generation_nanos"`      // 生成耗时累计（纳秒）
	UnmeteredCalls      int64                 `json:"unmetered_calls"`       // 未回传用量的调用次数（不计入以上任何累计）
	LastCallAt          time.Time             `json:"last_call_at"`          // 最近一次调用时刻
	LastDuration        time.Duration         `json:"last_duration"`         // 最近一次生成耗时
	LastFirstToken      time.Duration         `json:"last_first_token"`      // 最近一次首个增量延迟（首字）
	LastCompletion      int64                 `json:"last_completion"`       // 最近一次输出 token
	AgentCalls          map[string]int64      `json:"agent_calls,omitempty"` // 按智能体标识累计的调用次数（含无用量调用）
	AgentUsage          map[string]AgentUsage `json:"agent_usage,omitempty"` // 按智能体标识拆分的实测 token 用量
	ModelUsage          map[string]ModelUsage `json:"model_usage,omitempty"` // 按实测模型名拆分的生成吞吐
}

// Total 消耗总量（prompt + completion）
func (s ModelCallStats) Total() int64 {
	return s.PromptTokens + s.CompletionTokens
}

// AvgPerCall 平均每次调用消耗
func (s ModelCallStats) AvgPerCall() float64 {
	if s.Calls == 0 {
		return 0
	}
	return float64(s.Total()) / float64(s.Calls)
}

// AvgContext 平均上下文 token 数
func (s ModelCallStats) AvgContext() float64 {
	if s.Calls == 0 {
		return 0
	}
	return float64(s.PromptTokens) / float64(s.Calls)
}

// AvgCompletionPerCall 平均每轮输出 token 数
func (s ModelCallStats) AvgCompletionPerCall() float64 {
	if s.Calls == 0 {
		return 0
	}
	return float64(s.CompletionTokens) / float64(s.Calls)
}

// CacheHitRate 提示缓存命中率（命中 token / 输入 token），0~1
func (s ModelCallStats) CacheHitRate() float64 {
	if s.PromptTokens == 0 {
		return 0
	}
	return float64(s.CachedPromptTokens) / float64(s.PromptTokens)
}

// SpeedTokensPerSec 模型输出平均速度（tokens/s）
func (s ModelCallStats) SpeedTokensPerSec() float64 {
	if s.GenerationNanos <= 0 {
		return 0
	}
	return float64(s.CompletionTokens) / (float64(s.GenerationNanos) / float64(time.Second))
}

// InputSpeedTokensPerSec 模型输入（预填充）平均速度（tokens/s）。
//
// 分子与分母只取同一批「报告了预填充耗时」的调用：命中提示缓存的前缀不再解码，
// 把它算进分子会让命中率越高、输入速度越虚高；旧版累计数据没有耗时，也就不会
// 用它们的 token 量去摊薄或抬高新数据的速度。
func (s ModelCallStats) InputSpeedTokensPerSec() float64 {
	if s.PromptNanos <= 0 || s.PrefillTokens <= 0 {
		return 0
	}
	return float64(s.PrefillTokens) / (float64(s.PromptNanos) / float64(time.Second))
}

// ==== 实况导出结构 ====

// TranscriptTurn 一轮模型调用的导出结构
//
// 不含思考字段：思考只在 TUI 实况屏显示，不进入任何导出与对外接口。
type TranscriptTurn struct {
	Role       string   `json:"role"`
	Active     bool     `json:"active"`      // 进行中（未收到结束事件）
	StartedAt  string   `json:"started_at"`  // 本地时间（毫秒），如 2026-10-16 21:20:31.482
	FinishedAt string   `json:"finished_at"` // 进行中时为空
	DurationMS int64    `json:"duration_ms"`
	Content    string   `json:"content"`
	Tools      []string `json:"tools"`
	ToolCount  int      `json:"tool_count"`
	ContentLen int      `json:"content_len"`
	// Truncated 兼容字段：单轮文本不再截断，恒为 false
	Truncated bool `json:"truncated"`
}

// TranscriptMeta 导出的元信息：说明这份数据的完整性与来源
type TranscriptMeta struct {
	Kind        string         `json:"kind"`
	GeneratedAt string         `json:"generated_at"`
	Source      string         `json:"source"`
	Note        string         `json:"note"`
	HistoryCap  int            `json:"history_cap"`
	HistoryLen  int            `json:"history_len"`
	Created     int            `json:"created_total"`
	Dropped     int            `json:"dropped"`
	TextCap     int            `json:"text_cap"` // 0 表示单轮文本不截断
	TurnCount   int            `json:"turn_count"`
	HasActive   bool           `json:"has_active_turn"`
	ModelCalls  ModelCallStats `json:"model_calls"`
}

// Snapshot 运行实况快照（运行实况屏渲染数据源）
type Snapshot struct {
	BuildVersion string         `json:"build_version"`  // 构建版本号（宿主注入，取自端点自述文档）
	Uptime       time.Duration  `json:"uptime"`         // 运行时间
	CPUPercent   float64        `json:"cpu_percent"`    // 进程 CPU 占用（%）
	WorkingSetMB float64        `json:"working_set_mb"` // 进程工作集内存（MB）
	HeapMB       float64        `json:"heap_mb"`        // Go 堆占用（MB）
	SysAvailMB   float64        `json:"sys_avail_mb"`   // 系统可用物理内存（MB）
	Goroutines   int            `json:"goroutines"`     // goroutine 数量
	Stats        ModelCallStats `json:"stats"`          // 模型调用计量
	HasKV        bool           `json:"has_kv"`         // 是否已收到引擎的 KV 缓存统计
	KV           KVStats        `json:"kv"`             // KV 前缀缓存统计（HasKV 为 false 时无意义）
	KVAgent      string         `json:"kv_agent"`       // 最近一次回传统计的智能体标识
}

// TranscriptDump 实况导出的完整载荷
type TranscriptDump struct {
	Meta  TranscriptMeta   `json:"meta"`
	Turns []TranscriptTurn `json:"turns"`
}

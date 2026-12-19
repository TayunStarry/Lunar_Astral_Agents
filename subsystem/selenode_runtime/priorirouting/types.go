// Package priorirouting 定义 Priori Routing Tool（先验路由工具模型）的调用协议、
// 能力路由表与任务执行编排。
//
// 工具模型是一个常驻 CPU 槽位（cpu_tool）的 0.8B 双模态模型：同一个权重句柄
// 通过文本主干、视觉/音频投影与按需挂载的专项 LoRA，承接文本嵌入、视觉嵌入、
// 语音识别、图片指令、人声提取、搜索判定与搜索摘要等轻量任务。本包只负责
// 「能力 → 权重/LoRA/适配器 → 后端调用」的路由与请求编排，原生推理由 Backend
// 实现（宿主注入，运行期由 runtime 包接到 Selenode 原生库）。
package priorirouting

import (
	"context"
	"encoding/json"
	"errors"
)

// ErrInvalidRequest 请求不符合协议（缺字段、未知任务、未知参数等）。
var ErrInvalidRequest = errors.New("先验路由请求无效")

// ErrUnsupportedTask 任务类型不在先验路由工具能力清单内。
var ErrUnsupportedTask = errors.New("先验路由不支持该任务类型")

// ErrCPUOnly 工具模型只允许 CPU 推理，拒绝任何非 CPU 后端请求。
var ErrCPUOnly = errors.New("先验路由工具只允许 CPU 推理")

// ErrLoRANotAvailable 请求的专项 LoRA 未在工具模型配置中注册。
var ErrLoRANotAvailable = errors.New("先验路由专项 LoRA 不可用")

// Capability 工具模型的一种能力，对应请求 JSON 里的 task 字段。
type Capability string

const (
	// CapVocalSeparate 人声提取（内置 selenode_spleeter 子能力，可单独调用，
	// 也可作为歌词匹配/语音转写的前置步骤）。
	CapVocalSeparate Capability = "vocal_separate"
	// CapTextEmbed 语义文本嵌入（文本主干 mean pooling + normalize）。
	CapTextEmbed Capability = "text_embed"
	// CapVisionEmbed 视觉嵌入（视觉投影直接进入同一文本主干，输出与文本嵌入
	// 同一空间的向量；表情包等视觉内容入库一步完成，不再经过独立视觉模型转写）。
	CapVisionEmbed Capability = "vision_embed"
	// CapASRTranscribe 语音转写（ASR mmproj 输出经音频适配器直接映射为
	// Qwen3.5 格式 token，不落回文本再二次分词）。
	CapASRTranscribe Capability = "asr_transcribe"
	// CapVisionChat 图片内容转写与图片指令输入。
	CapVisionChat Capability = "vision_chat"
	// CapEngramChat 启用 Engram（n-gram）检索增强的轻量生成。
	CapEngramChat Capability = "engram_chat"
	// CapSearchRoute 搜索提示词路由判定：区分天气搜索与网页检索。
	CapSearchRoute Capability = "search_route"
	// CapSearchDigest 网页原始数据摘要：提取式（嵌入向量选句）或生成式。
	CapSearchDigest Capability = "search_digest"
	// CapWatchImpression 视频印象：基于公开元信息与社区互动生成第一人称观感。
	CapWatchImpression Capability = "watch_impression"
	// CapWatchSelect 观影选片：按条件从候选中选择一条并返回 JSON。
	CapWatchSelect Capability = "watch_select"
	// CapWatchKeywords 观影关键词：提炼本轮站内检索关键词。
	CapWatchKeywords Capability = "watch_keywords"
)

// Valid 判断能力名是否在清单内。
func (c Capability) Valid() bool {
	_, ok := capabilityPolicies[c]
	return ok
}

// String 返回能力名的字符串形式。
func (c Capability) String() string { return string(c) }

// Message 一条对话消息；同一消息可以携带文本与单个音频或图片输入。
type Message struct {
	Role        string `json:"role"`
	Content     string `json:"content,omitempty"`
	ImageBase64 string `json:"image_base64,omitempty"`
	ImageMime   string `json:"image_mime,omitempty"`
	AudioBase64 string `json:"audio_base64,omitempty"`
	AudioFormat string `json:"audio_format,omitempty"`
}

// Input 任务输入。不同能力使用其中不同字段，未用到的字段必须为空。
type Input struct {
	Text        string    `json:"text,omitempty"`
	Texts       []string  `json:"texts,omitempty"`
	Prompt      string    `json:"prompt,omitempty"`
	ImageBase64 string    `json:"image_base64,omitempty"`
	ImageMime   string    `json:"image_mime,omitempty"`
	AudioBase64 string    `json:"audio_base64,omitempty"`
	AudioFormat string    `json:"audio_format,omitempty"`
	WAVPath     string    `json:"wav_path,omitempty"`
	Messages    []Message `json:"messages,omitempty"`
}

// Options 调用级可选项：显式参数化调用的入口。
type Options struct {
	// Backend 只接受空值或 "cpu"；任何其他值都返回 ErrCPUOnly。
	Backend string `json:"backend,omitempty"`
	// LoRA 取值："auto"（缺省，按任务策略）、"none"（强制基座权重）或已注册的
	// 专项 LoRA 名称/ID。只有需要专项 LoRA 的任务才会启用路由层。
	LoRA string `json:"lora,omitempty"`
	// Engram 覆盖任务默认的 Engram 开关；nil 表示按任务策略。
	Engram *bool `json:"engram,omitempty"`
	// MaxTokens 生成类任务的输出上限。
	MaxTokens int `json:"max_tokens,omitempty"`
	// Temperature 生成类任务的采样温度；nil 表示按任务默认（确定性任务为 0）。
	Temperature *float64 `json:"temperature,omitempty"`
}

// InvokeRequest 先验路由工具的显式参数化调用协议（JSON）。
//
// 示例：
//
//	{"task":"vision_embed","input":{"image_base64":"...","image_mime":"image/png"}}
//	{"task":"search_digest","input":{"texts":["..."]},
//	 "params":{"query":"今天的新闻","strategy":"auto","origin":"persona"}}
type InvokeRequest struct {
	Task    Capability      `json:"task"`
	Input   Input           `json:"input"`
	Params  json.RawMessage `json:"params,omitempty"`
	Options Options         `json:"options,omitempty"`
}

// TextEmbedParams 文本嵌入参数。
type TextEmbedParams struct {
	Normalize *bool `json:"normalize,omitempty"`
}

// VisionEmbedParams 视觉嵌入参数。
type VisionEmbedParams struct {
	Prompt    string `json:"prompt,omitempty"`
	Normalize *bool  `json:"normalize,omitempty"`
}

// TranscribeParams 语音转写参数。
type TranscribeParams struct {
	Language string `json:"language,omitempty"`
	Prompt   string `json:"prompt,omitempty"`
	// VocalsOnly 为 true 时先走人声提取子链路，再把提取出的人声送入转写。
	VocalsOnly bool `json:"vocals_only,omitempty"`
}

// VisionChatParams 图片指令参数。
type VisionChatParams struct {
	MaxTokens   int      `json:"max_tokens,omitempty"`
	Temperature *float64 `json:"temperature,omitempty"`
	System      string   `json:"system,omitempty"`
}

// EngramChatParams Engram 轻量生成参数。
type EngramChatParams struct {
	MaxTokens   int      `json:"max_tokens,omitempty"`
	Temperature *float64 `json:"temperature,omitempty"`
	System      string   `json:"system,omitempty"`
}

// VocalSeparateParams 人声提取参数。
type VocalSeparateParams struct {
	OutputDir string `json:"output_dir,omitempty"`
	// Stems 目前只提供 "vocals"（默认）：selenode_spleeter 输出 16 kHz 单声道人声。
	Stems string `json:"stems,omitempty"`
}

// SearchRouteParams 搜索路由判定参数。
type SearchRouteParams struct {
	Instruction string `json:"instruction,omitempty"`
	City        string `json:"city,omitempty"`
	// UseModel 为 true 时在规则无法确定时调用带 router LoRA 的模型复核；
	// 规则高置信度命中仍直接返回，保证人格发起搜索时的速度优先。
	UseModel bool `json:"use_model,omitempty"`
}

// SearchDigestParams 搜索摘要参数。
type SearchDigestParams struct {
	Query    string `json:"query,omitempty"`
	Strategy string `json:"strategy,omitempty"` // auto | extractive | abstractive
	// Origin 摘要发起方："persona"（人格自动发起，速度优先）或 "interactive"
	// （用户显式请求，质量优先）。strategy=auto 时由它决定提取式或生成式。
	Origin      string   `json:"origin,omitempty"`
	TopK        int      `json:"top_k,omitempty"`
	MaxChars    int      `json:"max_chars,omitempty"`
	MinSim      *float64 `json:"min_sim,omitempty"`
	MaxTokens   int      `json:"max_tokens,omitempty"`
	Temperature *float64 `json:"temperature,omitempty"`
	Instruction string   `json:"instruction,omitempty"`
}

// Backend 先验路由执行后端；由宿主注入（runtime 包实现为 Selenode 原生调用）。
type Backend interface {
	EmbedText(ctx context.Context, model, text string, normalize bool) ([]float64, error)
	EmbedVision(ctx context.Context, model string, req VisionEmbedRequest) ([]float64, error)
	Transcribe(ctx context.Context, model string, req TranscribeRequest) (string, error)
	Chat(ctx context.Context, model string, req ChatRequest) (ChatResponse, error)
	Separate(ctx context.Context, model string, req SeparateRequest) (SeparateResult, error)
}

// VisionEmbedRequest 视觉嵌入后端请求。
type VisionEmbedRequest struct {
	ImageBase64 string
	ImageMime   string
	Prompt      string
	Normalize   bool
}

// TranscribeRequest 语音转写后端请求。
type TranscribeRequest struct {
	AudioBase64 string
	AudioFormat string
	WAVPath     string
	Language    string
	Prompt      string
	LoRA        string
	Engram      bool
}

// ChatRequest 生成类后端请求。
type ChatRequest struct {
	Messages    []Message
	LoRA        string
	Engram      bool
	MaxTokens   int
	Temperature float64
	Thinking    bool
}

// ChatResponse 生成类后端结果。
type ChatResponse struct {
	Text              string
	EngramHits        int
	EngramEntries     int
	EngramGateMean    float64
	EngramTop1Changed uint64
}

// SeparateRequest 人声提取后端请求。
type SeparateRequest struct {
	WAVPath   string
	OutputDir string
	Stems     string
}

// SeparateResult 人声提取结果。
type SeparateResult struct {
	VocalsPath string `json:"vocals_path,omitempty"`
	Stems      string `json:"stems,omitempty"`
}

// RoutePlan 本次调用的路由结果：使用的模型、投影适配器、LoRA 与 Engram 状态。
type RoutePlan struct {
	Model   string `json:"model"`
	Weight  string `json:"weight"`
	Adapter string `json:"adapter,omitempty"`
	LoRA    string `json:"lora,omitempty"`
	Engram  bool   `json:"engram"`
	Backend string `json:"backend"`
	Reason  string `json:"reason,omitempty"`
}

// Response 调用结果。
type Response struct {
	Task      Capability `json:"task"`
	Route     RoutePlan  `json:"route"`
	Result    any        `json:"result"`
	ElapsedMS int64      `json:"elapsed_ms"`
}

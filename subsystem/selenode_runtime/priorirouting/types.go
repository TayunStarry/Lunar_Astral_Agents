// Package priorirouting 实现 Lunar-UniTool（PR09）显式能力工具协议的引擎分支。
//
// PR09 能力集合严格限定为显式调用，不存在自动路由、正则路由或 n-gram 机制：
//   - asr：语音转写（core + audio + bridge.audio + adapter.asr）
//   - embed：文本/图片/多帧序列向量化（文本 core / 图片 core + vision，共享 1024 维空间）
//   - abstract：兼容宿主搜索摘要的纯模型有损摘要（core + adapter.abstract，无 n-gram）
//   - spleeter：人声提取（tool.spleeter）
//   - reverse：嵌入向量集合反向理解（adapter.reverse 投影 soft token 前缀，
//     core + adapter.abstract 生成粗粒度全局印象）
//
// 本包只负责「显式能力规划 → 单一入口分派 → 统一 JSON 响应」，原生推理由 Backend
// 注入（运行期由 runtime 包接到 Selenode 原生库）。
package priorirouting

import (
	"context"
	"encoding/json"
	"strings"
)

// Capability 工具模型保留的五项能力之一。
type Capability string

const (
	// CapASR 语音转写。
	CapASR Capability = "asr"
	// CapEmbed 文本/图片向量化（同一 type，按输入模态分派）。
	CapEmbed Capability = "embed"
	// CapAbstract 长文有损摘要。
	CapAbstract Capability = "abstract"
	// CapSpleeter 人声提取。
	CapSpleeter Capability = "spleeter"
	// CapReverse 嵌入向量反向理解：从文本/图片嵌入向量生成粗粒度全局印象。
	CapReverse Capability = "reverse"
)

// RequestType 请求 type 字段：必须显式为五项能力之一。
type RequestType string

const (
	TypeASR      RequestType = RequestType(CapASR)
	TypeEmbed    RequestType = RequestType(CapEmbed)
	TypeAbstract RequestType = RequestType(CapAbstract)
	TypeSpleeter RequestType = RequestType(CapSpleeter)
	TypeReverse  RequestType = RequestType(CapReverse)
)

// ProtocolVersion 统一 JSON 协议版本，同时写入模型根元数据 priori.protocol.version。
const ProtocolVersion = "unitool-json-v1"

// Valid 判断能力名是否属于模型保留能力（不含 auto 调用动作）。
func (c Capability) Valid() bool {
	_, ok := capabilitySpecs[c]
	return ok
}

// String 返回能力名的字符串形式。
func (c Capability) String() string { return string(c) }

// ParseCapability 解析模型能力名（仅五项能力，不接受 auto）。
func ParseCapability(s string) (Capability, bool) {
	c := Capability(strings.ToLower(strings.TrimSpace(s)))
	if !c.Valid() {
		return "", false
	}
	return c, true
}

// Valid 判断请求 type 是否合法（五项显式能力，不接受 auto）。
func (t RequestType) Valid() bool {
	switch t {
	case TypeASR, TypeEmbed, TypeAbstract, TypeSpleeter, TypeReverse:
		return true
	default:
		return false
	}
}

// Capability 把显式 type 转为能力。
func (t RequestType) Capability() (Capability, bool) {
	return ParseCapability(string(t))
}

// ValidTypes 返回 type 允许值（稳定顺序，无自动路由）。
func ValidTypes() []string {
	return []string{"asr", "embed", "abstract", "spleeter", "reverse"}
}

// InvokeTypes 返回 type 允许值（ValidTypes 的别名，供错误详情与文档引用）。
func InvokeTypes() []string { return ValidTypes() }

// AllowedTypeList 返回逗号分隔的 type 允许值，供错误消息使用。
func AllowedTypeList() string { return strings.Join(ValidTypes(), ", ") }

// Message 一条文本对话消息（仅内部摘要与路由推理使用）。
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content,omitempty"`
}

// Input 统一输入体。不同能力使用其中不同字段；未用到的字段必须为空。
type Input struct {
	Text         string   `json:"text,omitempty"`
	Texts        []string `json:"texts,omitempty"`
	Prompt       string   `json:"prompt,omitempty"`
	ImageBase64  string   `json:"image_base64,omitempty"`
	Images       []string `json:"images,omitempty"`
	ImageMime    string   `json:"image_mime,omitempty"`
	AudioBase64 string   `json:"audio_base64,omitempty"`
	AudioFormat string   `json:"audio_format,omitempty"`
	WAVPath     string   `json:"wav_path,omitempty"`
	// Embedding / Embeddings 供 reverse 直接消费已算好的文本或图片嵌入向量：
	// embedding 为单向量，embeddings 为多窗口向量数组（按文档窗口顺序）。
	Embedding  []float64   `json:"embedding,omitempty"`
	Embeddings [][]float64 `json:"embeddings,omitempty"`
}

// Options 调用级可选项。
type Options struct {
	// Backend 只接受空值或 "cpu"；任何其他值都返回 ERR_CPU_ONLY。
	Backend string `json:"backend,omitempty"`
	// LoRA 取值："auto"（缺省）、"none"（仅限不挂适配器的能力）或本能力对应的
	// 已注册专项适配器名称/ID；不接受跨能力适配器。
	LoRA string `json:"lora,omitempty"`
	// MaxTokens 生成类能力（abstract / reverse）的输出上限。
	MaxTokens int `json:"max_tokens,omitempty"`
	// Temperature 生成类能力的采样温度；nil 表示按能力默认。
	Temperature *float64 `json:"temperature,omitempty"`
}

// InvokeRequest 唯一统一输入协议（JSON）。
//
// 所有能力调用必须通过 type 显式指定（asr/embed/abstract/spleeter/reverse），不存在旧版
// task 字段，也不存在任何按能力拆分的独立接口或自动路由分支。
type InvokeRequest struct {
	Type    RequestType     `json:"type"`
	Input   Input           `json:"input"`
	Params  json.RawMessage `json:"params,omitempty"`
	Options Options         `json:"options,omitempty"`
}

// EmbedParams embed 能力参数。
type EmbedParams struct {
	// Modality 可选空/auto（默认按输入字段自动判定）、text、image。
	Modality  string `json:"modality,omitempty"`
	Prompt    string `json:"prompt,omitempty"`
	Normalize *bool  `json:"normalize,omitempty"`
}

// TranscribeParams asr 能力参数。
type TranscribeParams struct {
	Language string `json:"language,omitempty"`
	Prompt   string `json:"prompt,omitempty"`
	// VocalsOnly 为 true 时先调用 spleeter 提取人声，再送入转写。
	VocalsOnly bool `json:"vocals_only,omitempty"`
}

// AbstractParams abstract 能力参数。
type AbstractParams struct {
	Query       string   `json:"query,omitempty"`
	Instruction string   `json:"instruction,omitempty"`
	TopK        int      `json:"top_k,omitempty"`
	MinSim      *float64 `json:"min_sim,omitempty"`
	MaxTokens   int      `json:"max_tokens,omitempty"`
	Temperature *float64 `json:"temperature,omitempty"`
}

// SpleeterParams spleeter 能力参数。
type SpleeterParams struct {
	OutputDir string `json:"output_dir,omitempty"`
	// Stems 目前只提供 "vocals"（默认）：输出 16 kHz 单声道人声。
	Stems string `json:"stems,omitempty"`
}

// ReverseParams reverse 能力参数。
type ReverseParams struct {
	// Modality text（默认）/ image：image 时先经 adapter.reverse 的图文对齐器映射。
	Modality string `json:"modality,omitempty"`
	// MaxTokens 全局印象输出上限（默认 64）。
	MaxTokens int `json:"max_tokens,omitempty"`
	// Temperature 生成温度；缺省 0（确定性全局印象）。
	Temperature *float64 `json:"temperature,omitempty"`
}

// Backend 先验路由执行后端；由宿主注入（runtime 包实现为 Selenode 原生调用）。
type Backend interface {
	EmbedText(ctx context.Context, model, text string, normalize bool) ([]float64, error)
	EmbedVision(ctx context.Context, model string, req VisionEmbedRequest) ([]float64, error)
	Transcribe(ctx context.Context, model string, req TranscribeRequest) (string, error)
	Chat(ctx context.Context, model string, req ChatRequest) (ChatResponse, error)
	Separate(ctx context.Context, model string, req SeparateRequest) (SeparateResult, error)
	// PrepareImage 引擎层图片预处理：大图（任一边 > maxEdge）用引擎 ffmpeg 等比缩放，
	// 小图原样返回。模型层不实现缩放，只消费引擎处理后的图片。
	PrepareImage(ctx context.Context, model string, req ImagePrepareRequest) (PreparedImage, error)
}

// ImagePrepareRequest 图片预处理输入。
type ImagePrepareRequest struct {
	ImageBase64 string
	ImageMime   string
	MaxEdge     int
}

// ImagePreprocessInfo 图片预处理观测信息（写入响应结果，便于引擎层核验）。
type ImagePreprocessInfo struct {
	OriginalWidth  int  `json:"original_width,omitempty"`
	OriginalHeight int  `json:"original_height,omitempty"`
	Width          int  `json:"width,omitempty"`
	Height         int  `json:"height,omitempty"`
	MaxEdge        int  `json:"max_edge,omitempty"`
	Resized        bool `json:"resized"`
}

// PreparedImage 引擎层预处理后的图片。
type PreparedImage struct {
	ImageBase64 string
	ImageMime   string
	Info        ImagePreprocessInfo
}

// VisionEmbedRequest 视觉嵌入后端请求。
type VisionEmbedRequest struct {
	ImageBase64 string
	ImageMime   string
	Prompt      string
	Normalize   bool
	Preprocess  *ImagePreprocessInfo
}

// TranscribeRequest 语音转写后端请求。
type TranscribeRequest struct {
	AudioBase64 string
	AudioFormat string
	WAVPath     string
	Language    string
	Prompt      string
	LoRA        string
}

// ChatRequest 文本生成后端请求（abstract 与 reverse 内部使用）。
type ChatRequest struct {
	Messages    []Message
	LoRA        string
	MaxTokens   int
	Temperature float64
	Thinking    bool
	// Reverse 非空时表示嵌入向量前缀注入请求：后端把向量经 C++ adapter.reverse
	// 投影为 soft token 前缀送入主干。
	Reverse *ReversePrefix
}

// ReversePrefix 嵌入向量回退到主干的前缀描述。
type ReversePrefix struct {
	Vectors  []float64 // 行主序 [Count, dim] 展平
	Count    int
	Modality string // text | image
}

// ChatResponse 文本生成后端结果。
type ChatResponse struct {
	Text              string
	ReverseUsed       bool
	ReverseSoftTokens int
	ReverseModality   string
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

// RoutePlan 本次显式能力调用的执行计划：模块组合、专项适配器、引擎预处理。
// 保留 route 字段名仅为响应结构兼容；tier 恒为 explicit，不存在自动路由判定。
type RoutePlan struct {
	Model      string   `json:"model"`
	Tier       string   `json:"tier"` // 固定 explicit
	Modules    []string `json:"modules"`
	LoRA       string   `json:"lora,omitempty"`
	Backend    string   `json:"backend"`
	Preprocess []string `json:"preprocess,omitempty"`
	Reason     string   `json:"reason,omitempty"`
}

// Response 唯一统一响应协议：成功与失败都返回同一 JSON 结构（ok + type + route + error）。
type Response struct {
	OK            bool        `json:"ok"`
	Type          string      `json:"type"`
	RequestedType RequestType `json:"requested_type"`
	Route         RoutePlan   `json:"route"`
	Result        any         `json:"result,omitempty"`
	Error         *ErrorInfo  `json:"error,omitempty"`
	ElapsedMS     int64       `json:"elapsed_ms"`
}

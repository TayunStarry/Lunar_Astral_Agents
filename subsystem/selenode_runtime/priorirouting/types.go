// Package priorirouting 实现 Lunar-QuadCore（PR11）显式四能力工具协议的引擎分支。
//
// PR11 只有四个显式能力，由高层引擎按任务类型直接调度，不存在自动路由：
//   - asr：语音转写（core + audio + bridge.audio + adapter.asr）
//   - embed：单段/多段文本、单张/多帧图片 → 1024 维 L2 嵌入向量数组
//            （文本 core + embed.text；图片 core + vision + embed.image）
//   - reverse：单向量逐个反向理解（reverse.concept 概念头 + 同模态记忆检索，
//              core 按固定提示词逐条语言化为“印象”；不做多向量融合）
//   - spleeter：人声提取（tool.spleeter）
//
// 协议里若 embed 请求同时混入 embedding/embeddings/vector/vectors 等向量字段，
// 引擎自动清洗过滤：仅处理其中的文本/图片并逐项输出嵌入向量，忽略向量部分。
package priorirouting

import (
	"context"
	"encoding/json"
	"strings"
)

// Capability 工具模型保留的四项能力之一。
type Capability string

const (
	// CapASR 语音转写。
	CapASR Capability = "asr"
	// CapEmbed 图文嵌入（文本与图片共用一个 type，按输入模态分别处理）。
	CapEmbed Capability = "embed"
	// CapReverse 逐向量反向语义理解。
	CapReverse Capability = "reverse"
	// CapSpleeter 人声分离。
	CapSpleeter Capability = "spleeter"
)

// RequestType 请求 type 字段：必须显式为四项能力之一。
type RequestType string

const (
	TypeASR      RequestType = RequestType(CapASR)
	TypeEmbed    RequestType = RequestType(CapEmbed)
	TypeReverse  RequestType = RequestType(CapReverse)
	TypeSpleeter RequestType = RequestType(CapSpleeter)
)

// ProtocolVersion 统一 JSON 协议版本，同时写入模型根元数据 priori.protocol.version。
const ProtocolVersion = "quadcore-json-v1"

// Valid 判断能力名是否属于模型保留能力。
func (c Capability) Valid() bool {
	_, ok := capabilitySpecs[c]
	return ok
}

// String 返回能力名的字符串形式。
func (c Capability) String() string { return string(c) }

// ParseCapability 解析模型能力名（仅四项能力，不接受 auto）。
func ParseCapability(s string) (Capability, bool) {
	c := Capability(strings.ToLower(strings.TrimSpace(s)))
	if !c.Valid() {
		return "", false
	}
	return c, true
}

// Valid 判断请求 type 是否合法（四项显式能力，不接受 auto）。
func (t RequestType) Valid() bool {
	switch t {
	case TypeASR, TypeEmbed, TypeReverse, TypeSpleeter:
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
	return []string{"asr", "embed", "reverse", "spleeter"}
}

// InvokeTypes 返回 type 允许值（ValidTypes 的别名）。
func InvokeTypes() []string { return ValidTypes() }

// AllowedTypeList 返回逗号分隔的 type 允许值，供错误消息使用。
func AllowedTypeList() string { return strings.Join(ValidTypes(), ", ") }

// Message 一条对话消息（仅内部提示词语言化使用）。
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content,omitempty"`
}

// Input 统一输入体。不同能力使用其中不同字段。
type Input struct {
	Text        string   `json:"text,omitempty"`
	Texts       []string `json:"texts,omitempty"`
	ImageBase64 string   `json:"image_base64,omitempty"`
	Images      []string `json:"images,omitempty"`
	ImageMime   string   `json:"image_mime,omitempty"`
	AudioBase64 string   `json:"audio_base64,omitempty"`
	AudioFormat string   `json:"audio_format,omitempty"`
	WAVPath     string   `json:"wav_path,omitempty"`
	// 向量输入（reverse 使用；embed 遇到这些字段自动清洗忽略）：
	Embedding  []float64     `json:"embedding,omitempty"`
	Embeddings [][]float64   `json:"embeddings,omitempty"`
	Vector     []float64     `json:"vector,omitempty"`
	Vectors    [][]float64   `json:"vectors,omitempty"`
	VectorSets [][][]float64 `json:"vector_sets,omitempty"`
}

// Options 调用级可选项。
type Options struct {
	// Backend 只接受空值或 "cpu"；任何其他值都返回 ERR_CPU_ONLY。
	Backend string `json:"backend,omitempty"`
	// LoRA 取值："auto"（缺省）、"none"（仅限不挂适配器的能力）或本能力对应的
	// 已注册专项适配器名称/ID；PR11 只有 asr 一个 LoRA 角色。
	LoRA string `json:"lora,omitempty"`
	// MaxTokens 生成类能力（reverse）的输出上限。
	MaxTokens int `json:"max_tokens,omitempty"`
	// Temperature 生成类能力的采样温度；nil 表示按能力默认。
	Temperature *float64 `json:"temperature,omitempty"`
}

// InvokeRequest 唯一统一输入协议（JSON）。
//
// 四项能力都必须通过 type 显式指定（asr/embed/reverse/spleeter），不存在 task 字段，
// 也不存在自动路由分支。
type InvokeRequest struct {
	Type    RequestType     `json:"type"`
	Input   Input           `json:"input"`
	Params  json.RawMessage `json:"params,omitempty"`
	Options Options         `json:"options,omitempty"`
}

// EmbedParams embed 能力参数。
type EmbedParams struct {
	// Modality 可选空/auto、text、image。空/auto 时处理所有非空文本与图片字段；
	// 显式 text 仅处理文本，显式 image 仅处理图片。嵌入向量始终 L2 归一化输出。
	Modality string `json:"modality,omitempty"`
	// Purpose 文本用途：query（检索查询）/ document（入库文档）/ symmetric（默认，
	// 对称相似度）。模型需要任务指令前缀时（EmbeddingGemma 2）据此拼装提示词。
	Purpose string `json:"purpose,omitempty"`
}

// TranscribeParams asr 能力参数。
type TranscribeParams struct {
	Language string `json:"language,omitempty"`
	Prompt   string `json:"prompt,omitempty"`
	// VocalsOnly 为 true 时先调用 spleeter 提取人声，再送入转写。
	VocalsOnly bool `json:"vocals_only,omitempty"`
}

// SpleeterParams spleeter 能力参数。
type SpleeterParams struct {
	OutputDir string `json:"output_dir,omitempty"`
	// Stems 目前只提供 "vocals"（默认）：输出 16 kHz 单声道人声。
	Stems string `json:"stems,omitempty"`
}

// ReverseParams reverse 能力参数。
type ReverseParams struct {
	// Modality auto（默认：两概念头平均 + 全记忆库）/ text / image。
	Modality string `json:"modality,omitempty"`
	// MaxTokens 单向量印象输出上限（默认 64）。
	MaxTokens int `json:"max_tokens,omitempty"`
	// Temperature 生成温度；缺省 0（确定性印象）。
	Temperature *float64 `json:"temperature,omitempty"`
}

// Backend PR11 显式能力执行后端；由宿主注入（runtime 包实现为 Selenode 原生调用）。
type Backend interface {
	// EmbedText 文本原始语义向量（已按 PR11 embed.text 投影并 L2 归一化）。
	EmbedText(ctx context.Context, model, text string, normalize bool) ([]float64, error)
	// EmbedImage 单帧/多帧图片嵌入（每帧一个向量；C++ 侧完成 PR10 预算缩放与 embed.image 对齐）。
	EmbedImage(ctx context.Context, model string, req VisionEmbedRequest) (VisionEmbedResult, error)
	// ReverseConcepts 批量逐向量概念头 + 同模态语义记忆检索（不生成文本）。
	ReverseConcepts(ctx context.Context, model string, req ReverseConceptRequest) (ReverseConceptResult, error)
	Transcribe(ctx context.Context, model string, req TranscribeRequest) (string, error)
	// Chat 文本主干生成（reverse 的印象语言化使用）。
	Chat(ctx context.Context, model string, req ChatRequest) (ChatResponse, error)
	Separate(ctx context.Context, model string, req SeparateRequest) (SeparateResult, error)
}

// VisionEmbedRequest 视觉嵌入后端请求：单张图片（data URI 或路径）。
type VisionEmbedRequest struct {
	ImageDataURL string
}

// VisionEmbedFrame 一帧的尺寸信息。
type VisionEmbedFrame struct {
	Width     int `json:"width,omitempty"`
	Height    int `json:"height,omitempty"`
	SrcWidth  int `json:"src_width,omitempty"`
	SrcHeight int `json:"src_height,omitempty"`
}

// VisionEmbedResult 视觉嵌入后端结果：每帧一个 1024 维向量。
type VisionEmbedResult struct {
	Embeddings [][]float64
	Frames     []VisionEmbedFrame
	Dim        int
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

// ChatRequest 文本生成后端请求。
type ChatRequest struct {
	Messages    []Message
	LoRA        string
	MaxTokens   int
	Temperature float64
	Thinking    bool
}

// ChatResponse 文本生成后端结果。
type ChatResponse struct {
	Text string
}

// ReverseConceptRequest 逐向量反向概念请求（每个向量独立推理）。
type ReverseConceptRequest struct {
	Vectors  [][]float64
	Modality string // auto | text | image
}

// ReverseConceptItem 向量级反向概念结果。
type ReverseConceptItem struct {
	Index            int      `json:"index"`
	Modality         string   `json:"modality"`
	Concepts         []string `json:"concepts"`
	MemoryRef        string   `json:"memory_ref"`
	MemorySimilarity float64  `json:"memory_similarity"`
	TopConceptProb   float64  `json:"top_concept_prob"`
}

// ReverseConceptResult 批量逐向量概念结果。
type ReverseConceptResult struct {
	Dim      int                  `json:"dim"`
	Count    int                  `json:"count"`
	Modality string               `json:"modality"`
	Results  []ReverseConceptItem `json:"results"`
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
// 保留 route 字段名仅为响应结构；tier 恒为 explicit，不存在自动路由判定。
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
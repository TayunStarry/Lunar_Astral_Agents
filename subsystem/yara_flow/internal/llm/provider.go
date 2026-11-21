package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// ── 核心接口 ──

type LLMProvider interface {
	Chat(messages []ChatMessage) (string, error)
	ChatEx(messages []ChatMessage) (*ChatResponse, error)
}

// ChatResponse LLM 调用完整响应，包含内容和性能指标
type ChatResponse struct {
	Model        string `json:"model"`
	Content      string `json:"content"`
	FinishReason string `json:"finish_reason,omitempty"` // 结束原因：length/max_tokens 表示输出被上限截断
	PromptTokens int    `json:"prompt_tokens"`
	// PromptCacheHitTokens 服务端命中的前缀缓存 token（DeepSeek/SiliconFlow 都按此字段返回）。
	// 为 0 表示这次请求没有吃到缓存，或供应商不支持缓存。
	PromptCacheHitTokens int     `json:"prompt_cache_hit_tokens,omitempty"`
	CompletionTokens     int     `json:"completion_tokens"`
	LatencyMs            int64   `json:"latency_ms"`
	TokensPerSecond      float64 `json:"tokens_per_second"`
}

// ── Function Calling 类型 ──

// ToolDefinition 原生 Function Calling 工具定义（OpenAI 兼容格式）
type ToolDefinition struct {
	Type     string             `json:"type"` // "function"
	Function ToolFunctionSchema `json:"function"`
}

type ToolFunctionSchema struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  ToolParameters `json:"parameters"`
}

type ToolParameters struct {
	Type       string                   `json:"type"` // "object"
	Properties map[string]ToolParamProp `json:"properties"`
	Required   []string                 `json:"required,omitempty"`
}

type ToolParamProp struct {
	Type        string   `json:"type"`
	Description string   `json:"description"`
	Enum        []string `json:"enum,omitempty"`
	// Items / Properties 描述数组元素与嵌套对象参数（如待办清单）。
	// 只支持对象套对象一层；更深的 schema 办公工具用不到。
	Items      *ToolParamProp           `json:"items,omitempty"`
	Properties map[string]ToolParamProp `json:"properties,omitempty"`
	Required   []string                 `json:"required,omitempty"`
}

// ToolCall LLM 返回的工具调用
type ToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"` // "function"
	Function ToolCallFunction `json:"function"`
}

type ToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // JSON 字符串
}

// ToolCallingProvider 支持原生 Function Calling 的 LLM Provider
type ToolCallingProvider interface {
	LLMProvider
	ChatWithTools(messages []ChatMessage, tools []ToolDefinition) (*ToolCallResponse, error)
}

// ContextChatProvider 支持带 context 的完整对话调用；取消/超时可穿透到 HTTP 请求。
type ContextChatProvider interface {
	LLMProvider
	ChatExCtx(ctx context.Context, messages []ChatMessage) (*ChatResponse, error)
}

// ContextToolCallingProvider 支持带 context 的原生工具调用；取消/超时可穿透到 HTTP 请求。
type ContextToolCallingProvider interface {
	ToolCallingProvider
	ChatWithToolsCtx(ctx context.Context, messages []ChatMessage, tools []ToolDefinition) (*ToolCallResponse, error)
}

// ChatExWithContext 优先走 provider 的 ctx 路径；旧 provider 没有 ctx 方法时，
// 用 goroutine 兜底，保证调用方仍能在 ctx 取消后立即返回（后台请求自行结束）。
func ChatExWithContext(ctx context.Context, provider LLMProvider, messages []ChatMessage) (*ChatResponse, error) {
	if provider == nil {
		return nil, fmt.Errorf("LLM provider 未初始化")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if p, ok := provider.(ContextChatProvider); ok {
		return p.ChatExCtx(ctx, messages)
	}
	type result struct {
		resp *ChatResponse
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		resp, err := provider.ChatEx(messages)
		ch <- result{resp: resp, err: err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		return r.resp, r.err
	}
}

// ChatWithToolsWithContext 优先走 provider 的 ctx 路径；旧 provider 没有 ctx 方法时，
// 用 goroutine 兜底，保证 agent 回合取消后不会再被挂起的模型请求拖住。
func ChatWithToolsWithContext(ctx context.Context, provider ToolCallingProvider, messages []ChatMessage, tools []ToolDefinition) (*ToolCallResponse, error) {
	if provider == nil {
		return nil, fmt.Errorf("LLM provider 未初始化")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if p, ok := provider.(ContextToolCallingProvider); ok {
		return p.ChatWithToolsCtx(ctx, messages, tools)
	}
	type result struct {
		resp *ToolCallResponse
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		resp, err := provider.ChatWithTools(messages, tools)
		ch <- result{resp: resp, err: err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		return r.resp, r.err
	}
}

// ToolCallResponse 原生 Function Calling 返回结果
type ToolCallResponse struct {
	Content          string
	ReasoningContent string // 思考型模型的推理内容，用于诊断空正文场景
	FinishReason     string // 结束原因，用于诊断被截断/过滤的空响应
	ToolCalls        []ToolCall
	PromptTokens     int // 服务端返回的真实输入 token 数
	// PromptCacheHitTokens 服务端命中的前缀缓存 token；0 表示未命中或供应商不支持缓存。
	PromptCacheHitTokens int
	// PromptCacheReported 表示服务端本次是否真的返回了缓存字段（用于命中率统计）。
	PromptCacheReported bool
	CompletionTokens    int // 服务端返回的真实输出 token 数
}

type ChatMessage struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"` // tool 角色消息的工具调用 ID
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`   // assistant 角色的工具调用列表
	Name       string     `json:"name,omitempty"`         // tool 角色消息的工具名称
	// Parts 非空时，content 改写成多模态数组（文本 + 图片/音频/视频）。
	// 目前只有本地全模态模型（llama.cpp / OpenAI 兼容）会用到。
	Parts []ContentPart `json:"-"`
}

// ContentPart OpenAI 兼容的多模态内容段。
// llama.cpp 支持的写法（本地文件必须放在 --media-path 目录下，并以 file:// 开头）：
//   - {"type":"text","text":"..."}
//   - {"type":"image_url","image_url":{"url":"file://a.jpg"}}
//   - {"type":"input_audio","input_audio":{"url":"file://a.wav"}}
//   - {"type":"input_video","input_video":{"url":"file://a.mp4"}}
type ContentPart struct {
	Type       string    `json:"type"`
	Text       string    `json:"text,omitempty"`
	ImageURL   *MediaURL `json:"image_url,omitempty"`
	InputAudio *MediaURL `json:"input_audio,omitempty"`
	InputVideo *MediaURL `json:"input_video,omitempty"`
}

// MediaURL 多模态资源。
// 本地 llama-server 用 url（file:// 相对路径）；远端 OpenAI 兼容服务用 data + format
// （音频规范：{"input_audio":{"data":"<base64>","format":"wav"}}）或 url 的 data URI（图片）。
type MediaURL struct {
	URL    string `json:"url,omitempty"`
	Data   string `json:"data,omitempty"`
	Format string `json:"format,omitempty"`
}

// TextPart 纯文本段。
func TextPart(text string) ContentPart { return ContentPart{Type: "text", Text: text} }

// ImagePart 图片段。
func ImagePart(url string) ContentPart {
	return ContentPart{Type: "image_url", ImageURL: &MediaURL{URL: url}}
}

// AudioPart 音频段。
func AudioPart(url string) ContentPart {
	return ContentPart{Type: "input_audio", InputAudio: &MediaURL{URL: url}}
}

// VideoPart 视频段。
func VideoPart(url string) ContentPart {
	return ContentPart{Type: "input_video", InputVideo: &MediaURL{URL: url}}
}

// mediaURL 返回内容段携带的多媒体地址（没有则返回空串）。
func (p ContentPart) mediaURL() string {
	if p.ImageURL != nil {
		return p.ImageURL.URL
	}
	if p.InputAudio != nil {
		return p.InputAudio.URL
	}
	if p.InputVideo != nil {
		return p.InputVideo.URL
	}
	return ""
}

// MarshalJSON 有 Parts 时把 content 序列化成多模态数组；没有时保持原来的纯字符串格式，
// 不影响现有聊天、工具调用等纯文本请求。
func (m ChatMessage) MarshalJSON() ([]byte, error) {
	if len(m.Parts) == 0 {
		type plain ChatMessage
		return json.Marshal(plain(m))
	}

	content := make([]ContentPart, 0, len(m.Parts)+1)
	if strings.TrimSpace(m.Content) != "" {
		content = append(content, TextPart(m.Content))
	}
	content = append(content, m.Parts...)

	return json.Marshal(struct {
		Role       string        `json:"role"`
		Content    []ContentPart `json:"content"`
		ToolCallID string        `json:"tool_call_id,omitempty"`
		ToolCalls  []ToolCall    `json:"tool_calls,omitempty"`
		Name       string        `json:"name,omitempty"`
	}{
		Role:       m.Role,
		Content:    content,
		ToolCallID: m.ToolCallID,
		ToolCalls:  m.ToolCalls,
		Name:       m.Name,
	})
}

// ── 工具函数 ──

func ValidateRole(role string) bool {
	role = strings.ToLower(role)
	return role == "user" || role == "assistant" || role == "system" || role == "tool"
}

// VisionPart 多模态多轮消息的一段：可带文本和/或一张 base64 图片。
// 用于 GUI-Agent（方案1）多轮截图上下文：messages = [系统提示, 图1, 动作1, 图2, 动作2, ...]，
// 让模型能看到屏幕在动作之间的变化，从而判断进度、避免重复动作与重复烧 token。
type VisionPart struct {
	Role     string `json:"role"`                // user / assistant / system
	Text     string `json:"text,omitempty"`      // 文本（可空）
	ImageB64 string `json:"image_b64,omitempty"` // base64 截图（可空）
}

// MultiVisionCaller 支持携带多张历史截图的决策模型（多轮视觉回环）。
type MultiVisionCaller interface {
	ChatWithImages(parts []VisionPart) (string, error)
}

// NewToolMessage 创建 tool 角色的消息（用于 Function Calling 工具结果）
func NewToolMessage(toolCallID, toolName, content string) ChatMessage {
	return ChatMessage{
		Role:       "tool",
		ToolCallID: toolCallID,
		Name:       toolName,
		Content:    content,
	}
}

// NewAssistantToolCalls 创建 assistant 角色带工具调用的消息
func NewAssistantToolCalls(content string, toolCalls []ToolCall) ChatMessage {
	return ChatMessage{
		Role:      "assistant",
		Content:   content,
		ToolCalls: toolCalls,
	}
}

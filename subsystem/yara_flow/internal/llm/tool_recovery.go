package llm

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"

	"YaraFlow/internal/logger"
)

// toolCallIDSeq 进程内单调递增，保证自动生成的 tool_call_id 不重复。
// 早期实现每轮从 0 重新编号（call_0 / recovered_0），多轮或并行调用会出现重复 ID，
// 下游按 tool_call_id 配对 tool 消息时可能串台。
var toolCallIDSeq uint64

func nextToolCallID(prefix string) string {
	return fmt.Sprintf("%s_%d", prefix, atomic.AddUint64(&toolCallIDSeq, 1))
}

// UnmarshalJSON 兼容 arguments 为字符串或对象两种形态。
// OpenAI 规范要求 arguments 是 JSON 字符串，但少数网关直接返回对象；
// 统一序列化为字符串，避免整个响应解析失败。
func (f *ToolCallFunction) UnmarshalJSON(data []byte) error {
	var raw struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	f.Name = raw.Name
	if len(raw.Arguments) == 0 || string(raw.Arguments) == "null" {
		f.Arguments = "{}"
		return nil
	}
	var parsed any
	if err := json.Unmarshal(raw.Arguments, &parsed); err != nil {
		f.Arguments = "{}"
		return nil
	}
	f.Arguments = normalizeArguments(parsed)
	return nil
}

// normalizeToolCalls 补齐/去重 ID、强制 Type=function、保证 arguments 是字符串。
// 所有 provider 的响应进入业务层前都要经过这里。
func normalizeToolCalls(calls []ToolCall) []ToolCall {
	if len(calls) == 0 {
		return calls
	}
	seen := make(map[string]bool, len(calls))
	for i := range calls {
		calls[i].Type = "function"
		calls[i].Function.Name = strings.TrimSpace(calls[i].Function.Name)
		if strings.TrimSpace(calls[i].Function.Arguments) == "" {
			calls[i].Function.Arguments = "{}"
		}
		id := strings.TrimSpace(calls[i].ID)
		if id == "" || seen[id] {
			id = nextToolCallID("call")
		}
		calls[i].ID = id
		seen[id] = true
	}
	return calls
}

// normalizeToolCallResponse 是所有 ChatWithTools 响应进入业务层前的唯一归一入口。
// 当 provider 把 tool_call JSON 塞进正文（finish_reason=tool_calls 但结构化 tool_calls 为空）时，
// 在这里恢复成标准 ToolCall，业务层不需要再各自解析 content。
func normalizeToolCallResponse(resp *ToolCallResponse, tools []ToolDefinition, provider, model string) (*ToolCallResponse, error) {
	if resp == nil {
		return nil, fmt.Errorf("ChatWithTools 返回空响应")
	}
	originalFinish := resp.FinishReason
	// Anthropic 用 tool_use 表示工具调用，统一成 OpenAI 兼容的 tool_calls。
	if strings.EqualFold(originalFinish, "tool_use") {
		originalFinish = "tool_calls"
		resp.FinishReason = "tool_calls"
	}
	originalContent := resp.Content
	source := "tool_calls"
	recovered := 0
	if len(resp.ToolCalls) == 0 && shouldRecoverFromContent(resp.Content, originalFinish) {
		if calls := recoverEmbeddedToolCalls(resp.Content, tools); len(calls) > 0 {
			resp.ToolCalls = calls
			resp.Content = ""
			resp.FinishReason = "tool_calls"
			source = "content"
			recovered = len(calls)
			logger.Sugar.Warnw("[LLM] 从正文恢复工具调用",
				"provider", provider, "model", model,
				"finish_reason", originalFinish,
				"tool_calls_source", source,
				"tool_calls_recovered", recovered,
				"content_preview", logger.TruncateContent(originalContent, 400))
		}
	}
	if len(resp.ToolCalls) > 0 {
		resp.ToolCalls = normalizeToolCalls(resp.ToolCalls)
		if resp.FinishReason == "" || resp.FinishReason == "stop" {
			resp.FinishReason = "tool_calls"
		}
		logger.Sugar.Infow("[LLM] 工具调用归一",
			"provider", provider, "model", model,
			"finish_reason", resp.FinishReason,
			"tool_calls_source", source,
			"tool_calls_recovered", recovered,
			"tool_calls", len(resp.ToolCalls))
		return resp, nil
	}
	if originalFinish == "tool_calls" {
		logger.Sugar.Errorw("[LLM] 工具调用协议异常",
			"provider", provider, "model", model,
			"finish_reason", originalFinish,
			"tool_calls_source", "none",
			"tool_calls_recovered", 0,
			"content_preview", logger.TruncateContent(originalContent, 400))
		return nil, fmt.Errorf("%w: finish_reason=tool_calls 但结构化 tool_calls 为空 (provider=%s model=%s)",
			ErrToolCallsProtocol, provider, model)
	}
	logger.Sugar.Infow("[LLM] 工具调用归一",
		"provider", provider, "model", model,
		"finish_reason", resp.FinishReason,
		"tool_calls_source", "none",
		"tool_calls_recovered", 0,
		"tool_calls", 0)
	return resp, nil
}

func shouldRecoverFromContent(content, finishReason string) bool {
	if strings.TrimSpace(content) == "" {
		return false
	}
	if finishReason == "tool_calls" {
		return true
	}
	// 有些网关 finish_reason 仍是 stop，但正文里带着 tool_calls JSON；一并兜住。
	if strings.Contains(content, `"tool_calls"`) || strings.Contains(content, `"tool_name"`) {
		return true
	}
	// 本地小模型常写成 {"name":"list_files","params":{...}} 或 {"name":"x","arguments":{...}}。
	return strings.Contains(content, `"name"`) &&
		(strings.Contains(content, `"params"`) || strings.Contains(content, `"arguments"`))
}

// recoverEmbeddedToolCalls 从正文里找出内嵌的 tool_call JSON。
// 支持：<think> 包裹、前后夹其他文本、多个 JSON 对象、多个调用、
// arguments 为字符串或对象、tool_calls 嵌在 delta/message 等任意层级。
func recoverEmbeddedToolCalls(content string, tools []ToolDefinition) []ToolCall {
	if strings.TrimSpace(content) == "" || len(tools) == 0 {
		return nil
	}
	allowed := make(map[string]bool, len(tools))
	for _, tool := range tools {
		if tool.Function.Name != "" {
			allowed[tool.Function.Name] = true
		}
	}
	seen := make(map[string]bool)
	out := make([]ToolCall, 0, 4)
	for start := 0; start < len(content); start++ {
		if content[start] != '{' {
			continue
		}
		raw := jsonObjectAt(content, start)
		if raw == "" {
			continue
		}
		var node any
		if err := json.Unmarshal([]byte(raw), &node); err != nil {
			continue
		}
		calls := collectToolCalls(node, allowed)
		for _, call := range calls {
			key := call.Function.Name + "\x00" + call.Function.Arguments
			if seen[key] {
				continue
			}
			seen[key] = true
			if strings.TrimSpace(call.ID) == "" {
				call.ID = nextToolCallID("recovered")
			}
			out = append(out, call)
		}
		// 一个完整 JSON 对象里已经有调用就不用继续扫后面的碎片。
		if len(out) > 0 {
			return out
		}
	}
	return out
}

// collectToolCalls 递归查找任意层级里的 tool_calls 数组。
func collectToolCalls(node any, allowed map[string]bool) []ToolCall {
	switch value := node.(type) {
	case map[string]any:
		if raw, ok := value["tool_calls"]; ok {
			if calls := parseToolCallList(raw, allowed); len(calls) > 0 {
				return calls
			}
		}
		if call, ok := parseInlineToolCall(value, allowed); ok {
			return []ToolCall{call}
		}
		var out []ToolCall
		for _, child := range value {
			out = append(out, collectToolCalls(child, allowed)...)
		}
		return out
	case []any:
		var out []ToolCall
		for _, child := range value {
			out = append(out, collectToolCalls(child, allowed)...)
		}
		return out
	default:
		return nil
	}
}

// parseInlineToolCall 兼容本地模型常见的"正文里写 JSON 当工具调用"：
//
//	{"tool_name":"list_files","params":{"path":"..."}}
//	{"name":"list_files","arguments":{...}}
//	{"name":"life_status","parameters":{}}
//
// 只接受工具清单里真实存在的名字，避免把普通计划 JSON 误判成调用。
func parseInlineToolCall(obj map[string]any, allowed map[string]bool) (ToolCall, bool) {
	name, _ := obj["tool_name"].(string)
	argsKey := ""
	if strings.TrimSpace(name) == "" {
		name, _ = obj["name"].(string)
		if strings.TrimSpace(name) != "" {
			for _, k := range []string{"params", "parameters", "arguments", "input"} {
				if _, ok := obj[k]; ok {
					argsKey = k
					break
				}
			}
			if argsKey == "" {
				return ToolCall{}, false
			}
		}
	}
	name = strings.TrimSpace(name)
	if name == "" || !allowed[name] {
		return ToolCall{}, false
	}
	var raw any
	for _, k := range []string{"params", "parameters", "arguments", "input"} {
		if v, ok := obj[k]; ok {
			raw = v
			break
		}
	}
	if raw == nil {
		raw = map[string]any{}
	}
	return ToolCall{
		Type: "function",
		Function: ToolCallFunction{
			Name:      name,
			Arguments: normalizeArguments(raw),
		},
	}, true
}

func parseToolCallList(raw any, allowed map[string]bool) []ToolCall {
	items, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]ToolCall, 0, len(items))
	for _, item := range items {
		call, ok := parseToolCall(item, allowed)
		if ok {
			out = append(out, call)
		}
	}
	return out
}

func parseToolCall(item any, allowed map[string]bool) (ToolCall, bool) {
	obj, ok := item.(map[string]any)
	if !ok {
		return ToolCall{}, false
	}
	name := ""
	if fn, ok := obj["function"].(map[string]any); ok {
		name, _ = fn["name"].(string)
	}
	if name == "" {
		name, _ = obj["name"].(string)
	}
	name = strings.TrimSpace(name)
	if name == "" || !allowed[name] {
		return ToolCall{}, false
	}
	args := "{}"
	if fn, ok := obj["function"].(map[string]any); ok {
		args = normalizeArguments(fn["arguments"])
	} else if raw, ok := obj["arguments"]; ok {
		args = normalizeArguments(raw)
	}
	id, _ := obj["id"].(string)
	typ, _ := obj["type"].(string)
	if typ == "" {
		typ = "function"
	}
	return ToolCall{
		ID:   strings.TrimSpace(id),
		Type: typ,
		Function: ToolCallFunction{
			Name:      name,
			Arguments: args,
		},
	}, true
}

func normalizeArguments(raw any) string {
	switch value := raw.(type) {
	case nil:
		return "{}"
	case string:
		if strings.TrimSpace(value) == "" {
			return "{}"
		}
		return value
	default:
		encoded, err := json.Marshal(value)
		if err != nil {
			return "{}"
		}
		return string(encoded)
	}
}

// jsonObjectAt 从 start 处的 '{' 开始，按括号配对截出一个完整 JSON 对象。
func jsonObjectAt(text string, start int) string {
	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(text); i++ {
		ch := text[i]
		if inString {
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
			continue
		}
		switch ch {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return text[start : i+1]
			}
		}
	}
	return ""
}

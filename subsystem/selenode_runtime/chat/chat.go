// Package chat 是统一推理引擎的直驱推理实现：把一次 HTTP / 直驱请求组装成
// 原生请求，边生成边把增量推给调用方，并把引擎回传的响应体解析成统一结果。
//
// 它属于运行时模块自身，独立编译的引擎不需要宿主提供任何实现即可对外服务；
// 宿主若需要接管（例如在协议层再做一层信封处理）仍可通过 host.SetDirectChat /
// host.SetDirectStream 注入覆盖实现。
package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"LunarSubsystem/SelenodeRuntime/host"
	"LunarSubsystem/SelenodeRuntime/runtime"
)

// chatFn 原生对话调用入口（测试替换为可复现的假引擎）。
var chatFn = runtime.Chat

// requestKeys 由本包消费、不下发给引擎的请求字段。
//
// model 已由 HTTP 面解析成 DirectRequest.Model（运行期可装载的键），不再下发给引擎；
// stream / stream_options 是 HTTP 面的协议开关；
// kv_cache / include_kv_cache 是 HTTP 面的缓存选项，引擎侧只认 cache_key 等原生参数。
var requestKeys = map[string]bool{
	"model":            true,
	"messages":         true,
	"stream":           true,
	"stream_options":   true,
	"kv_cache":         true,
	"include_kv_cache": true,
}

// Direct 执行一次非流式直驱推理（不产生增量回调）。
func Direct(ctx context.Context, req host.DirectRequest) (host.DirectResult, error) {
	return run(ctx, req, nil)
}

// Stream 执行一次流式直驱推理：onDelta 收到按通道拆好的增量。
//
// onDelta 返回 false 或 ctx 到期都会让引擎立刻停止生成（原生侧按回调返回值取消），
// 因此客户端断开时不会留下空转的生成。
func Stream(ctx context.Context, req host.DirectRequest, onDelta host.DirectDeltaFunc) (host.DirectResult, error) {
	return run(ctx, req, onDelta)
}

// run 组装请求、执行推理并把结果收敛成统一结构。
func run(ctx context.Context, req host.DirectRequest, onDelta host.DirectDeltaFunc) (host.DirectResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(strings.TrimSpace(string(req.Messages))) == 0 {
		return host.DirectResult{}, fmt.Errorf("messages 不能为空")
	}
	body, err := buildPayload(req)
	if err != nil {
		return host.DirectResult{}, err
	}

	var think, content strings.Builder
	canceled := false
	splitter := NewThinkSplitter(func(kind, text string) {
		switch kind {
		case "think":
			think.WriteString(text)
		default:
			content.WriteString(text)
		}
		if onDelta != nil && !canceled {
			if !onDelta(kind, text) {
				canceled = true
			}
		}
	})

	raw, err := chatFn(req.Model, body, func(kind, text string) bool {
		if ctx.Err() != nil {
			return false
		}
		splitter.Write(kind, text)
		return !canceled
	})
	splitter.Finish()
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return host.DirectResult{}, ctxErr
		}
		return host.DirectResult{}, err
	}
	return parseResult(raw, think.String(), content.String())
}

// buildPayload 把请求参数与消息数组组装成原生请求 JSON。
func buildPayload(req host.DirectRequest) (string, error) {
	payload := make(map[string]any, len(req.Params)+1)
	payload["messages"] = req.Messages
	for key, raw := range req.Params {
		if requestKeys[strings.ToLower(strings.TrimSpace(key))] {
			continue
		}
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			continue
		}
		payload[key] = value
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return string(body), nil
}

// reply 原生响应体的字段映射。
type reply struct {
	Text      string `json:"text"`
	Reasoning string `json:"reasoning"`
	Tokens    int    `json:"tokens"`
	Prompt    int    `json:"prompt_tokens"`
	Cached    int    `json:"cached_tokens"`
	Stop      string `json:"stop"`
	// AppendOnly 该模型只能按纯追加方式复用上下文（混合 / 循环架构）。
	AppendOnly bool       `json:"append_only"`
	ToolCalls  []toolCall `json:"tool_calls"`
}

// toolCall 原生工具调用的字段映射（与 OpenAI 形态一致）。
type toolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// parseResult 把响应体解析成直驱结果；正文与思考缺失时用流式累计兜底。
func parseResult(raw, thinkFallback, contentFallback string) (host.DirectResult, error) {
	var out reply
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return host.DirectResult{}, err
		}
	}
	reasoning := strings.TrimSpace(out.Reasoning)
	if reasoning == "" {
		reasoning = strings.TrimSpace(thinkFallback)
	}
	text := strings.TrimSpace(out.Text)
	if text == "" && len(out.ToolCalls) == 0 {
		text = strings.TrimSpace(contentFallback)
	}
	result := host.DirectResult{
		Content:          text,
		Reasoning:        reasoning,
		FinishReason:     out.Stop,
		PromptTokens:     out.Prompt,
		CompletionTokens: out.Tokens,
		CachedTokens:     out.Cached,
		AppendOnly:       out.AppendOnly,
	}
	if len(out.ToolCalls) > 0 {
		calls := normalizeToolCalls(out.ToolCalls)
		encoded, err := json.Marshal(calls)
		if err != nil {
			return host.DirectResult{}, err
		}
		result.ToolCalls = encoded
	}
	return result, nil
}

// normalizeToolCalls 补齐工具调用的 id 与 type，保证外部客户端能原样回传。
func normalizeToolCalls(calls []toolCall) []map[string]any {
	out := make([]map[string]any, 0, len(calls))
	for i, call := range calls {
		id := strings.TrimSpace(call.ID)
		if id == "" {
			id = fmt.Sprintf("call_%d", i)
		}
		typ := strings.TrimSpace(call.Type)
		if typ == "" {
			typ = "function"
		}
		out = append(out, map[string]any{
			"id":   id,
			"type": typ,
			"function": map[string]any{
				"name":      call.Function.Name,
				"arguments": call.Function.Arguments,
			},
		})
	}
	return out
}

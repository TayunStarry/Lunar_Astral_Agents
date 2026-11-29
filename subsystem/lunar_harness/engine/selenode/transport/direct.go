package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/selenode/runtime"
)

// DirectRequest 一次直驱请求：消息数组与其余参数原样透传。
type DirectRequest struct {
	// Messages 完整消息数组（原样透传给模型）
	Messages json.RawMessage
	// Params 其余请求参数（temperature / top_p / tools 等）
	Params map[string]json.RawMessage
}

// DirectResult 直驱结果。
//
// 不含思考正文：思考只在引擎内部与 TUI 实况中存在，直驱调用（HTTP 或内部 Go 调用）
// 一律丢弃，既不回填上下文，也不返回给调用方。
type DirectResult struct {
	Content string
	// ToolCalls 模型要求的工具调用（原样保留，外部智能体靠它继续跑工具循环）
	ToolCalls json.RawMessage
	// FinishReason 结束原因（stop / tool_calls / length）
	FinishReason string
}

// DirectChat 同步执行一次直驱推理；model 为空时使用引擎默认对话模型。
func DirectChat(ctx context.Context, req DirectRequest, model string) (DirectResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(req.Messages) == 0 {
		return DirectResult{}, fmt.Errorf("messages 不能为空")
	}
	payload := make(map[string]any, len(req.Params)+1)
	payload["messages"] = req.Messages
	for key, raw := range req.Params {
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "model", "stream", "stream_options", "messages":
			// 模型名由引擎配置决定，流式开关对外恒为关闭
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
		return DirectResult{}, err
	}

	var think, content strings.Builder
	raw, err := runtime.Chat(strings.TrimSpace(model), string(body), func(kind, text string) bool {
		if kind == "think" {
			think.WriteString(text)
		} else {
			content.WriteString(text)
		}
		return ctx.Err() == nil
	})
	if err != nil {
		return DirectResult{}, err
	}
	reply, err := parseResult(raw, think.String(), content.String())
	if err != nil {
		return DirectResult{}, err
	}
	var rawCalls json.RawMessage
	if len(reply.ToolCalls) > 0 {
		rawCalls, _ = json.Marshal(reply.ToolCalls)
	}
	return DirectResult{
		Content:      reply.Text,
		ToolCalls:    rawCalls,
		FinishReason: reply.FinishReason,
	}, nil
}

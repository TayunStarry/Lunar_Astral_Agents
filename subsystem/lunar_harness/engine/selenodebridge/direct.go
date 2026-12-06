package selenodebridge

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"LunarSubsystem/SelenodeRuntime/host"
	"LunarSubsystem/SelenodeRuntime/runtime"
)

// DirectChat 同步执行一次直驱推理；模型名固定由引擎配置决定（主推理模型）。
//
// 这是运行时模块 host.DirectChat 端口的实现：请求与结果类型由运行时侧定义，
// 装配层负责在启动时把本函数接到 httpapi 的直驱端点上。
func DirectChat(ctx context.Context, req host.DirectRequest) (host.DirectResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(req.Messages) == 0 {
		return host.DirectResult{}, fmt.Errorf("messages 不能为空")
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
		return host.DirectResult{}, err
	}

	var think, content strings.Builder
	raw, err := runtime.Chat("", string(body), func(kind, text string) bool {
		if kind == "think" {
			think.WriteString(text)
		} else {
			content.WriteString(text)
		}
		return ctx.Err() == nil
	})
	if err != nil {
		return host.DirectResult{}, err
	}
	reply, err := parseResult(raw, think.String(), content.String())
	if err != nil {
		return host.DirectResult{}, err
	}
	var rawCalls json.RawMessage
	if len(reply.ToolCalls) > 0 {
		rawCalls, _ = json.Marshal(reply.ToolCalls)
	}
	return host.DirectResult{
		Content:      reply.Text,
		ToolCalls:    rawCalls,
		FinishReason: reply.FinishReason,
	}, nil
}

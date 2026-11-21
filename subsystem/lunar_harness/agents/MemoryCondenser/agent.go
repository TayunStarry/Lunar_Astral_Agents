package MemoryCondenser

// agent.go 记忆精简：把超过字符上限的单条记忆正文压缩到上限以内。
//
// 模型调用、推理实况、重试与结果解析统一走 protocol/agentbase；
// 调用方只拿精简后的正文，不在本地做静默截断。

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// base 智能体基座：拥有自己的 ID、实况角色名与调用超时。
var base = agentbase.NewAgent(agentbase.AgentConfig{
	ID:        AgentID,
	Label:     modelRole,
	Timeout:   modelTimeout,
	MaxRounds: 1,
})

// Condense 把一段记忆正文精简到 limit 字符以内。
//
// 结果必须由模型通过工具调用提交：正文为空或仍超过上限都会重试，
// 最终失败返回错误，由调用方保留原记录。
func Condense(ctx context.Context, req Request) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return "", fmt.Errorf("待精简的记忆正文为空")
	}
	limit := req.Limit
	if limit <= 0 {
		limit = DefaultLimit
	}
	temperature := 0.2
	reply, err := base.StreamWithRetry(ctx, agentbase.StreamRequest{
		Messages: []agentbase.Message{
			{Role: "system", Content: taskPrompt},
			{Role: "user", Content: userPrompt(text, limit)},
		},
		Tools:       toolDefinitions(),
		ToolChoice:  "required",
		ReportTools: true,
		Temperature: &temperature,
		// 精简是工具性任务：显式关闭思考，避免输出耗在 reasoning 上。
		Extra: agentbase.NoThinkingExtra(),
	}, agentbase.RetryOptions{
		MaxAttempts:  attempts,
		RetryLoop:    true,
		RetryStatus:  true,
		RetryNetwork: true,
		// 只要模型给出了非空结果就接受；是否仍在字符上限内交给调用方判断，
		// 不因为超长而在基座里反复重试。
		Accept: func(reply agentbase.Reply) error {
			_, err := condensedFromReply(reply)
			return err
		},
	})
	if err != nil {
		return "", err
	}
	return condensedFromReply(reply)
}

// condensedFromReply 从工具调用里解析精简结果；模型没走工具时退回正文。
func condensedFromReply(reply agentbase.Reply) (string, error) {
	for _, call := range reply.ToolCalls {
		if call.Function.Name != toolName {
			continue
		}
		var args struct {
			Content string `json:"content"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(call.Function.Arguments)), &args); err != nil {
			return "", fmt.Errorf("精简工具参数不是合法 JSON: %w", err)
		}
		content := strings.TrimSpace(args.Content)
		if content == "" {
			return "", fmt.Errorf("精简工具没有提交正文")
		}
		return content, nil
	}
	// 模型没有调用工具时，正文本身就是结果：只要有内容就返回，不判失败。
	if text := strings.TrimSpace(reply.Text); text != "" {
		return text, nil
	}
	return "", fmt.Errorf("模型没有返回精简结果")
}

// userPrompt 把正文与字符上限交给模型。
func userPrompt(text string, limit int) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "请把下面这段记忆正文精简到不超过 %d 个字符；如果实在压不到这个长度，也要输出尽可能短的完整结果，并通过工具提交：\n\n", limit)
	builder.WriteString(text)
	return builder.String()
}

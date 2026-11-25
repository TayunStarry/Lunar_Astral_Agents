package Musician

// model.go 音乐创作的模型调用：统一走 protocol/agentbase 的流式调用与循环监管。

import (
	"context"
	"fmt"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/prompts"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// chatMessage 音乐 MV 导演请求的消息项（只含角色与文本）。
type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// planMV 让主模型一次产出音乐描述、歌词、调参与分镜脚本。
func planMV(ctx context.Context, instruction string) (mvPlan, error) {
	system, err := prompts.Read(systemPromptPath)
	if err != nil {
		return mvPlan{}, err
	}
	reply, err := agent.StreamWithRetry(ctx, agentbase.StreamRequest{
		Messages: []chatMessage{
			{Role: "system", Content: string(system)},
			{Role: "user", Content: instruction},
		},
		Extra: map[string]any{
			"chat_template_kwargs": map[string]any{"reasoning_strength": "low"},
		},
		Headers:     map[string]string{"X-Lunar-Role": roleLabel},
		InsecureTLS: true,
	}, agentbase.RetryOptions{
		MaxAttempts: retryAttempts,
		RetryLoop:   true,
		OnRetry: func(attempt int, retryErr error) {
			logger.Warn(module, "["+roleLabel+"] 输出陷入重复，已中断并重试（%d/%d）", attempt, retryAttempts-1)
		},
	})
	if err != nil {
		return mvPlan{}, err
	}
	if reply.Text == "" {
		return mvPlan{}, fmt.Errorf("主模型未返回创作蓝图")
	}
	return parsePlan(reply.Text)
}

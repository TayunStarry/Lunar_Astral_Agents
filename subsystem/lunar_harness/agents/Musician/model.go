package Musician

// model.go 音乐创作的模型调用约定：统一走 protocol/agentbase 的流式调用与循环监管。

import (
	"context"
	"fmt"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/prompts"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// chatMessage 模型请求的消息项（只含角色与文本）。
type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// planMV 应急的单次蓝图：一次调用产出音乐描述、歌词、调参与分镜。
//
// 常态走 stage.go 的分段创作（曲式 → 歌词 → 人设 → 分镜），只有分段入口
// 自己就失败（提示词读不到、首段模型不可用）时才退回这里：单次调用出来的
// 歌词体量偏小，成品会短，但总比只有兜底样例强。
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

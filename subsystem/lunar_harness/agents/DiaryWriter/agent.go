package DiaryWriter

// agent.go 日记书写：把最近 24 小时的记忆整理成一篇月华口吻的日记。
//
// 只负责生成正文；何时写、写进哪个记忆集合、24 小时窗口与每日额度
// 都由生活链的日记事件控制。

import (
	"context"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/prompts"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// base 智能体基座：拥有自己的 ID、实况角色名与调用超时。
var base = agentbase.NewAgent(agentbase.AgentConfig{
	ID:        AgentID,
	Label:     Role,
	Timeout:   modelTimeout,
	MaxRounds: 1,
})

// Request 写日记的输入。
type Request struct {
	// Material 最近 24 小时的记忆材料（已按月华自己的集合分组排版）。
	Material string
}

// Write 生成一篇日记正文。
func Write(ctx context.Context, req Request) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	material := strings.TrimSpace(req.Material)
	if material == "" {
		return "", fmt.Errorf("最近 24 小时没有可写的记忆")
	}
	system, err := prompts.Read(promptFile)
	if err != nil {
		return "", fmt.Errorf("读取日记提示词失败: %w", err)
	}
	temperature := 0.8
	reply, err := base.StreamWithRetry(ctx, agentbase.StreamRequest{
		Messages: []agentbase.Message{
			{Role: "system", Content: string(system)},
			{Role: "user", Content: "以下是最近 24 小时的记忆：\n\n" + material},
		},
		Temperature: &temperature,
	}, agentbase.RetryOptions{
		MaxAttempts:  attempts,
		RetryLoop:    true,
		RetryStatus:  true,
		RetryNetwork: true,
		Accept: func(reply agentbase.Reply) error {
			if strings.TrimSpace(reply.Text) == "" {
				return fmt.Errorf("日记正文为空")
			}
			return nil
		},
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(reply.Text), nil
}

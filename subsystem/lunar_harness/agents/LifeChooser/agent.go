package LifeChooser

// agent.go 生活选择：在仍有额度的事件类型里挑一个。
//
// 模型只能看到调用方传入的候选类型，工具参数的 enum 也只包含这些 ID；
// 返回的结果还会在本地再校验一次，避免模型自由发挥出不可用的事件。

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/prompts"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// base 智能体基座：拥有自己的 ID、实况角色名与调用超时。
var base = agentbase.NewAgent(agentbase.AgentConfig{
	ID:        AgentID,
	Label:     RoleName,
	Timeout:   modelTimeout,
	MaxRounds: 1,
})

// Choose 返回一个候选事件类型 ID。
func Choose(ctx context.Context, req Request) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(req.Candidates) == 0 {
		return "", fmt.Errorf("没有可选的生活事件类型")
	}
	system, err := prompts.Read(promptFile)
	if err != nil {
		return "", fmt.Errorf("读取生活选择提示词失败: %w", err)
	}
	temperature := 0.4
	reply, err := base.StreamWithRetry(ctx, agentbase.StreamRequest{
		Messages: []agentbase.Message{
			{Role: "system", Content: string(system)},
			{Role: "user", Content: buildUserPrompt(req)},
		},
		Tools:       toolDefinitions(req.Candidates),
		ToolChoice:  "required",
		ReportTools: true,
		Temperature: &temperature,
		Extra:       agentbase.NoThinkingExtra(),
	}, agentbase.RetryOptions{
		MaxAttempts:  attempts,
		RetryLoop:    true,
		RetryStatus:  true,
		RetryNetwork: true,
		Accept: func(reply agentbase.Reply) error {
			_, err := decisionFromReply(reply, req.Candidates)
			return err
		},
	})
	if err != nil {
		return "", err
	}
	return decisionFromReply(reply, req.Candidates)
}

// buildUserPrompt 组装当前时间、心情与候选事件列表。
func buildUserPrompt(req Request) string {
	var builder strings.Builder
	builder.WriteString("当前时间：")
	if req.Now.IsZero() {
		builder.WriteString("未知")
	} else {
		builder.WriteString(req.Now.Format("2006-01-02 15:04"))
	}
	builder.WriteString("\n当前心情：")
	if mood := strings.TrimSpace(req.Mood); mood != "" {
		builder.WriteString(mood)
	} else {
		builder.WriteString("平静")
	}
	if len(req.Records) > 0 {
		builder.WriteString("\n刚刚做过的事：\n")
		for _, record := range req.Records {
			if record = strings.TrimSpace(record); record != "" {
				builder.WriteString("- ")
				builder.WriteString(record)
				builder.WriteString("\n")
			}
		}
	}
	builder.WriteString("\n今天还能做的事件类型：\n")
	for _, candidate := range req.Candidates {
		builder.WriteString("- ")
		builder.WriteString(candidate.ID)
		builder.WriteString("（")
		builder.WriteString(candidate.Label)
		builder.WriteString("）：剩余 ")
		builder.WriteString(fmt.Sprintf("%d", candidate.Remaining))
		builder.WriteString(" 次\n")
	}
	builder.WriteString("\n只能从上面列出的类型里选一个，调用 ")
	builder.WriteString(chooseToolName)
	builder.WriteString(" 提交。不要输出正文。")
	return builder.String()
}

// toolDefinitions 生成只包含当前候选 ID 的选择工具。
func toolDefinitions(candidates []Candidate) []agentbase.ToolDefinition {
	ids := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		ids = append(ids, candidate.ID)
	}
	return []agentbase.ToolDefinition{{
		Type: "function",
		Function: agentbase.ToolFunctionDef{
			Name:        chooseToolName,
			Description: "从当前仍有额度的事件类型里选择一个作为本轮要做的事。必须调用本工具，禁止用正文回答。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"event_id": map[string]any{
						"type":        "string",
						"description": "要执行的事件类型 ID",
						"enum":        ids,
					},
				},
				"required":             []string{"event_id"},
				"additionalProperties": false,
			},
		},
	}}
}

// decisionFromReply 从工具调用里解析并校验事件 ID。
func decisionFromReply(reply agentbase.Reply, candidates []Candidate) (string, error) {
	allowed := make(map[string]bool, len(candidates))
	for _, candidate := range candidates {
		allowed[candidate.ID] = true
	}
	for _, call := range reply.ToolCalls {
		if call.Function.Name != chooseToolName {
			continue
		}
		var args struct {
			EventID string `json:"event_id"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(call.Function.Arguments)), &args); err != nil {
			return "", fmt.Errorf("选择工具参数不是合法 JSON: %w", err)
		}
		id := strings.TrimSpace(args.EventID)
		if id == "" {
			return "", fmt.Errorf("选择工具没有提交事件类型")
		}
		if !allowed[id] {
			return "", fmt.Errorf("模型选择了不可用事件 %q", id)
		}
		return id, nil
	}
	if len(reply.ToolCalls) > 0 {
		return "", fmt.Errorf("模型调用了未知工具 %q", reply.ToolCalls[0].Function.Name)
	}
	return "", fmt.Errorf("模型未调用生活选择工具")
}

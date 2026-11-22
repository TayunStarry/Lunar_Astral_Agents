package LifeSpeaker

// agent.go 生活发言：载入月华人设、刚刚做过的事与当前时间，构造一句自然的话。
//
// 模型通过工具提交正文与投递方式：
//   - frontend：以月华名义推送到前端，并写入近期记忆；
//   - bridge：交给通讯桥接智能体发给随机白名单群友或群聊，同时写入近期记忆。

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

// Speak 生成一句生活发言与投递方式。
func Speak(ctx context.Context, req Request) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	system, err := prompts.Read(promptFile)
	if err != nil {
		return Result{}, fmt.Errorf("读取生活发言提示词失败: %w", err)
	}
	temperature := 0.9
	reply, err := base.StreamWithRetry(ctx, agentbase.StreamRequest{
		Messages: []agentbase.Message{
			{Role: "system", Content: string(system)},
			{Role: "user", Content: buildUserPrompt(req)},
		},
		Tools:       toolDefinitions(),
		ToolChoice:  "required",
		ReportTools: true,
		Temperature: &temperature,
	}, agentbase.RetryOptions{
		MaxAttempts:  attempts,
		RetryLoop:    true,
		RetryStatus:  true,
		RetryNetwork: true,
		Accept: func(reply agentbase.Reply) error {
			_, err := resultFromReply(reply)
			return err
		},
	})
	if err != nil {
		return Result{}, err
	}
	return resultFromReply(reply)
}

// buildUserPrompt 组装当前时间、心情与刚刚做过的事。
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
	builder.WriteString("\n请以月华本人的口吻说一句话，并调用 ")
	builder.WriteString(submitToolName)
	builder.WriteString(" 提交正文与投递方式。")
	return builder.String()
}

// toolDefinitions 提交发言正文与投递方式。
func toolDefinitions() []agentbase.ToolDefinition {
	return []agentbase.ToolDefinition{{
		Type: "function",
		Function: agentbase.ToolFunctionDef{
			Name:        submitToolName,
			Description: "提交月华要说的这一句话与投递方式。必须调用本工具，禁止用正文回答。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"text": map[string]any{
						"type":        "string",
						"description": "以月华口吻说的一句话：可以是一句感想、一句关切，或单纯提醒一下时间；只写一句话",
					},
					"channel": map[string]any{
						"type":        "string",
						"description": "投递方式：frontend 直接推送到前端；bridge 交给通讯桥接发给随机白名单群友或群聊",
						"enum":        []string{ChannelFrontend, ChannelBridge},
					},
				},
				"required":             []string{"text", "channel"},
				"additionalProperties": false,
			},
		},
	}}
}

// resultFromReply 从工具调用里解析发言与投递方式。
func resultFromReply(reply agentbase.Reply) (Result, error) {
	for _, call := range reply.ToolCalls {
		if call.Function.Name != submitToolName {
			continue
		}
		var args struct {
			Text    string `json:"text"`
			Channel string `json:"channel"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(call.Function.Arguments)), &args); err != nil {
			return Result{}, fmt.Errorf("发言工具参数不是合法 JSON: %w", err)
		}
		text := strings.TrimSpace(args.Text)
		if text == "" {
			return Result{}, fmt.Errorf("发言工具没有提交正文")
		}
		channel := strings.ToLower(strings.TrimSpace(args.Channel))
		if channel != ChannelFrontend && channel != ChannelBridge {
			return Result{}, fmt.Errorf("未知的投递方式 %q", channel)
		}
		return Result{Text: text, Channel: channel}, nil
	}
	if len(reply.ToolCalls) > 0 {
		return Result{}, fmt.Errorf("模型调用了未知工具 %q", reply.ToolCalls[0].Function.Name)
	}
	return Result{}, fmt.Errorf("模型未调用生活发言工具")
}

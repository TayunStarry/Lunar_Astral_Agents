package MemoryOrganizer

// agent.go 记忆整理：相似条目归类与超长正文处理。
//
// 两次调用共用同一份人设提示词，靠工具区分任务：
//   - submit_memory_entries：一组相似记录 → 若干条事实条目（或显式舍弃）；
//   - submit_memory_fit：一条超长正文 → 由模型决定精简还是拆成多条。
//
// 结果只认工具参数，正文不予采纳；本地再做一次结构与长度校验。

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/console/logger"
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

// Organize 把一组相似记录整理成若干条事实条目，或显式判定整组无正文。
func Organize(ctx context.Context, contents []string) (Result, error) {
	cleaned := cleanContents(contents)
	if len(cleaned) < 2 {
		return Result{}, fmt.Errorf("待整理的记录不足两条")
	}
	var builder strings.Builder
	builder.WriteString("## 任务：整理相似记忆\n\n")
	builder.WriteString("下面是一组语义高度相似的聊天记录，它们描述的大概率是同一件事。\n")
	builder.WriteString("请把它们整理成若干条事实条目：按事实拆开，不要压成一段梗概。\n\n")
	for index, content := range cleaned {
		builder.WriteString(fmt.Sprintf("%d. %s\n", index+1, content))
	}
	builder.WriteString("\n只通过 ")
	builder.WriteString(mergeToolName)
	builder.WriteString(" 提交。若整组没有任何可整理的明确事实，把 discard 置为 true 并写明 reason。")
	reply, err := complete(ctx, builder.String(), mergeToolSchema())
	if err != nil {
		return Result{}, err
	}
	result, err := mergeResultFromReply(reply)
	if err != nil {
		return Result{}, err
	}
	return result, nil
}

// Fit 处理一条超长正文：由模型决定精简还是拆分成多条，返回可入库的条目。
func Fit(ctx context.Context, text string, limit int) ([]string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, fmt.Errorf("待处理的正文为空")
	}
	if limit <= 0 {
		return nil, fmt.Errorf("字符上限必须大于 0")
	}
	if len([]rune(text)) <= limit {
		return []string{text}, nil
	}
	var builder strings.Builder
	builder.WriteString("## 任务：处理超长记忆\n\n")
	builder.WriteString(fmt.Sprintf("下面这条记忆超过了单条 %d 字的上限。\n", limit))
	builder.WriteString("你可以自己决定怎么处理：\n")
	builder.WriteString("- 信息冗余、重复表述多 → 精简成一条更短的记忆；\n")
	builder.WriteString("- 信息密度高、包含多件事 → 按语义拆成多条记忆。\n\n")
	builder.WriteString("硬要求：每条都必须不超过上限，且不得丢掉原有事实；不要编造新内容。\n\n")
	builder.WriteString("原文：\n")
	builder.WriteString(text)
	builder.WriteString("\n\n只通过 ")
	builder.WriteString(fitToolName)
	builder.WriteString(" 提交。")
	reply, err := complete(ctx, builder.String(), fitToolSchema())
	if err != nil {
		return nil, err
	}
	return fitResultFromReply(reply, text, limit)
}

// complete 发起一次工具提交式调用。
func complete(ctx context.Context, user string, tool agentbase.ToolDefinition) (agentbase.Reply, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	system, err := prompts.Read(promptFile)
	if err != nil {
		return agentbase.Reply{}, fmt.Errorf("读取记忆整理提示词失败: %w", err)
	}
	temperature := 0.2
	reply, err := base.StreamWithRetry(ctx, agentbase.StreamRequest{
		Messages: []agentbase.Message{
			{Role: "system", Content: string(system)},
			{Role: "user", Content: user},
		},
		Tools:       []agentbase.ToolDefinition{tool},
		ToolChoice:  "required",
		ReportTools: true,
		Temperature: &temperature,
		Extra:       agentbase.NoThinkingExtra(),
	}, agentbase.RetryOptions{
		MaxAttempts:  attempts,
		RetryLoop:    true,
		RetryStatus:  true,
		RetryNetwork: true,
	})
	if err != nil {
		logger.Warn(RoleName, "调用失败: %v", err)
		return agentbase.Reply{}, err
	}
	return reply, nil
}

// mergeToolSchema 相似组整理工具。
func mergeToolSchema() agentbase.ToolDefinition {
	return agentbase.ToolDefinition{
		Type: "function",
		Function: agentbase.ToolFunctionDef{
			Name:        mergeToolName,
			Description: "提交一组相似记忆整理后的条目：按事实拆成若干条；整组没有可整理正文时置 discard。必须调用本工具，禁止用正文回答。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"entries": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "整理后的记忆条目，每条一句完整事实",
					},
					"discard": map[string]any{
						"type":        "boolean",
						"description": "整组没有可整理的明确正文时置 true",
					},
					"reason": map[string]any{
						"type":        "string",
						"description": "discard 为 true 时说明原因",
					},
				},
				"required":             []string{"entries", "discard"},
				"additionalProperties": false,
			},
		},
	}
}

// fitToolSchema 超长正文处理工具。
func fitToolSchema() agentbase.ToolDefinition {
	return agentbase.ToolDefinition{
		Type: "function",
		Function: agentbase.ToolFunctionDef{
			Name:        fitToolName,
			Description: "提交超长记忆处理后的结果：精简成一条，或按语义拆成多条。每条都必须不超过上限。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"entries": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "处理后的记忆，一条或多条",
					},
				},
				"required":             []string{"entries"},
				"additionalProperties": false,
			},
		},
	}
}

// mergeResultFromReply 解析并校验整理结果。
func mergeResultFromReply(reply agentbase.Reply) (Result, error) {
	call, err := pickCall(reply, mergeToolName)
	if err != nil {
		return Result{}, err
	}
	var args struct {
		Entries []string `json:"entries"`
		Discard bool     `json:"discard"`
		Reason  string   `json:"reason"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(call.Function.Arguments)), &args); err != nil {
		return Result{}, fmt.Errorf("整理工具参数不是合法 JSON: %w", err)
	}
	if args.Discard {
		reason := strings.TrimSpace(args.Reason)
		if reason == "" {
			reason = "没有可整理的明确正文"
		}
		return Result{Discard: true, Reason: reason}, nil
	}
	entries := cleanContents(args.Entries)
	if len(entries) == 0 {
		return Result{}, fmt.Errorf("整理结果为空")
	}
	return Result{Entries: entries}, nil
}

// fitResultFromReply 解析并校验超长处理结果。
func fitResultFromReply(reply agentbase.Reply, original string, limit int) ([]string, error) {
	call, err := pickCall(reply, fitToolName)
	if err != nil {
		return nil, err
	}
	var args struct {
		Entries []string `json:"entries"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(call.Function.Arguments)), &args); err != nil {
		return nil, fmt.Errorf("处理工具参数不是合法 JSON: %w", err)
	}
	entries := cleanContents(args.Entries)
	if len(entries) == 0 {
		return nil, fmt.Errorf("处理结果为空")
	}
	for index, entry := range entries {
		if count := len([]rune(entry)); count > limit {
			return nil, fmt.Errorf("第 %d 条处理后仍超过上限（%d > %d）", index+1, count, limit)
		}
	}
	if len(entries) == 1 && len([]rune(entries[0])) >= len([]rune(original)) {
		return nil, fmt.Errorf("处理后的正文没有变短")
	}
	return entries, nil
}

// pickCall 从回复里取出唯一的指定工具调用。
func pickCall(reply agentbase.Reply, name string) (agentbase.ToolCall, error) {
	for _, call := range reply.ToolCalls {
		if call.Function.Name != name {
			continue
		}
		if strings.TrimSpace(call.Function.Arguments) == "" {
			return agentbase.ToolCall{}, fmt.Errorf("工具 %s 没有参数", name)
		}
		return call, nil
	}
	if len(reply.ToolCalls) > 0 {
		return agentbase.ToolCall{}, fmt.Errorf("模型调用了未知工具 %q", reply.ToolCalls[0].Function.Name)
	}
	return agentbase.ToolCall{}, fmt.Errorf("模型未调用工具 %s", name)
}

// cleanContents 去空白、去空项、去重。
func cleanContents(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		text := strings.TrimSpace(item)
		if text == "" || seen[text] {
			continue
		}
		seen[text] = true
		out = append(out, text)
	}
	return out
}

package MemoryOrganizer

// agent.go 记忆整理：批量标准化、超长兜底与轮转摘要。
//
// 三次调用共用同一份人设提示词，靠工具区分任务：
//   - submit_memory_batch：一个用户分区的一批记忆 → 合并压缩、丢弃低价值条目；
//   - submit_memory_fit：一条超长正文 → 压缩成主干、少量拆句或直接丢弃；
//   - submit_memory_summary：本次移出近期窗口的全部内容 → 一段无用户标识的压缩摘要。
//
// 结果只认工具参数，正文不予采纳；本地再做一次结构与长度校验。

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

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

// Standardize 把一个用户分区的一批记忆整理成最终可入库的条目。
//
// 记忆库是印象而不是数据库：允许有损。智能体可以合并压缩、把超长条目不拆分而是
// 直接压成一句主干，甚至整条丢弃；调用方只做长度与数量上限的最后校验。
func Standardize(ctx context.Context, contents []string, limit int) (BatchResult, error) {
	cleaned := cleanContents(contents)
	if len(cleaned) == 0 {
		return BatchResult{}, fmt.Errorf("待标准化的记录为空")
	}
	if limit <= 0 {
		return BatchResult{}, fmt.Errorf("字符上限必须大于 0")
	}
	var builder strings.Builder
	builder.WriteString("## 任务：标准化一批记忆\n\n")
	builder.WriteString(fmt.Sprintf("下面是同一个人的一批记忆，共 %d 条。请一次性完成三件事：\n", len(cleaned)))
	builder.WriteString("1. 合并：内容相关的条目合并压缩成一条更短的记忆，不要保留多份同义表述；\n")
	builder.WriteString(fmt.Sprintf("2. 压缩：超过 %d 字的条目优先压成一句主干，而不是机械拆分；\n", limit))
	builder.WriteString("3. 丢弃：纯寒暄、重复应答、机械统计、工具执行过程、价值密度低的内容整条丢弃。\n\n")
	builder.WriteString("允许有损：可以省略细节、修饰与次要经过，只留人物、事件、结果、偏好、约定等主干；\n")
	builder.WriteString("可以合并、可以丢弃，宁可少记，也不要写一条又长又没用的记忆；\n")
	builder.WriteString(fmt.Sprintf("但不得编造原文没有的信息，一批最多保留 %d 条，每条都是独立可读的完整句子。\n\n", RetainPerBatchMax))
	for index, content := range cleaned {
		builder.WriteString(strconv.Itoa(index + 1))
		builder.WriteString(". ")
		builder.WriteString(content)
		builder.WriteString("\n")
	}
	builder.WriteString("\n只通过 ")
	builder.WriteString(batchToolName)
	builder.WriteString(" 提交最终条目，并用 dropped 报告被丢弃的输入条目数。")
	reply, err := complete(ctx, builder.String(), batchToolSchema())
	if err != nil {
		return BatchResult{}, err
	}
	return batchResultFromReply(reply)
}

// Fit 处理一条超长正文：由模型决定压缩、拆分还是直接丢弃，返回可入库的条目。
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
	builder.WriteString("你有三种合法处理：\n")
	builder.WriteString("- 压缩成一条更短的记忆（首选）：只留主干，删掉修饰、重复与次要细节；\n")
	builder.WriteString("- 拆成少量短句：只有信息确实彼此独立时才用；\n")
	builder.WriteString("- 直接丢弃：返回空 entries，表示这条不值得留存。\n\n")
	builder.WriteString("允许有损，但不要编造原文没有的信息。\n\n")
	builder.WriteString("原文：\n")
	builder.WriteString(text)
	builder.WriteString("\n\n只通过 ")
	builder.WriteString(fitToolName)
	builder.WriteString(" 提交。")
	reply, err := complete(ctx, builder.String(), fitToolSchema())
	if err != nil {
		return nil, err
	}
	return fitResultFromReply(reply, limit)
}

// Summarize 把本次移出近期窗口的全部记录压成一段无用户标识的上下文摘要。
//
// previous 是上一轮摘要（可为空）：滚动摘要需要承接更早的内容，避免每轮只记住最近一批。
// 摘要只作为近期窗口顶部的压缩参考，不会被写入任何记忆库，因此不携带用户标识，
// 也不出现昵称、账号或分区名。
func Summarize(ctx context.Context, previous string, items []SummaryInput, limit int) (string, error) {
	if limit <= 0 {
		limit = SummaryMaxRunes
	}
	lines := make([]string, 0, len(items))
	for _, item := range items {
		content := strings.TrimSpace(item.Content)
		if content == "" {
			continue
		}
		stamp := ""
		if item.Timestamp > 0 {
			stamp = "[" + time.Unix(item.Timestamp, 0).Format("2006-01-02 15:04") + "] "
		}
		speaker := strings.TrimSpace(item.Speaker)
		if speaker != "" {
			speaker += "："
		}
		lines = append(lines, stamp+speaker+content)
	}
	if len(lines) == 0 {
		return "", nil
	}
	var builder strings.Builder
	builder.WriteString("## 任务：生成轮转摘要\n\n")
	builder.WriteString(fmt.Sprintf("下面是这次从近期窗口移出、即将转入远期记忆库的全部内容，共 %d 条。\n", len(lines)))
	builder.WriteString("请把它整理成一段清晰、简短的摘要，供人格在后续对话里回忆上下文。\n\n")
	builder.WriteString("要求：\n")
	builder.WriteString(fmt.Sprintf("1. 只输出一段连续文字，长度不超过 %d 字，建议不少于 %d 字；\n", limit, SummaryMinRunes))
	builder.WriteString("2. 允许有损：省略寒暄、重复与细枝末节，只保留事件、决定、约定、关系变化与未完成事项；\n")
	builder.WriteString("3. 绝对不要出现任何昵称、账号、用户编号或分区名：用「对方」「自己」「另一个人格」等角色代称；\n")
	builder.WriteString("4. 按时间顺序叙述，不编造原文没有的信息，不写「以上」「总之」这类总结外壳。\n\n")
	if prev := strings.TrimSpace(previous); prev != "" {
		builder.WriteString("## 更早的压缩摘要（需要承接）\n\n")
		builder.WriteString(prev)
		builder.WriteString("\n\n请把这段更早的摘要与下面的新内容合并成一段新的摘要，仍然不得出现任何昵称或账号。\n\n")
	}
	builder.WriteString("## 本次移出的内容\n\n")
	for index, line := range lines {
		builder.WriteString(strconv.Itoa(index + 1))
		builder.WriteString(". ")
		builder.WriteString(line)
		builder.WriteString("\n")
	}
	builder.WriteString("\n只通过 ")
	builder.WriteString(summaryToolName)
	builder.WriteString(" 提交。")
	reply, err := complete(ctx, builder.String(), summaryToolSchema())
	if err != nil {
		return "", err
	}
	return summaryFromReply(reply, limit)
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

// batchToolSchema 批量标准化工具。
func batchToolSchema() agentbase.ToolDefinition {
	return agentbase.ToolDefinition{
		Type: "function",
		Function: agentbase.ToolFunctionDef{
			Name:        batchToolName,
			Description: "提交一批记忆标准化后的最终条目：已合并压缩、已丢弃低价值内容。必须调用本工具，禁止用正文回答。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"entries": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "最终保留的记忆条目，每条一句完整事实",
					},
					"dropped": map[string]any{
						"type":        "integer",
						"description": "被丢弃的输入条目数（没有丢弃时填 0）",
					},
					"note": map[string]any{
						"type":        "string",
						"description": "可选：一句话说明合并或丢弃的依据",
					},
				},
				"required":             []string{"entries", "dropped"},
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
			Description: "提交超长记忆处理后的结果：压缩成一条、按语义拆成少量短句，或返回空数组表示丢弃。每条都必须不超过上限。",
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

// summaryToolSchema 轮转摘要工具。
func summaryToolSchema() agentbase.ToolDefinition {
	return agentbase.ToolDefinition{
		Type: "function",
		Function: agentbase.ToolFunctionDef{
			Name:        summaryToolName,
			Description: "提交一段上下文压缩摘要。不得包含任何昵称、账号或用户标识。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"summary": map[string]any{
						"type":        "string",
						"description": "一段连续、简短、保留主干的摘要",
					},
				},
				"required":             []string{"summary"},
				"additionalProperties": false,
			},
		},
	}
}

// batchResultFromReply 解析并校验批量标准化结果。
func batchResultFromReply(reply agentbase.Reply) (BatchResult, error) {
	call, err := pickCall(reply, batchToolName)
	if err != nil {
		return BatchResult{}, err
	}
	var args struct {
		Entries []string `json:"entries"`
		Dropped int      `json:"dropped"`
		Note    string   `json:"note"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(call.Function.Arguments)), &args); err != nil {
		return BatchResult{}, fmt.Errorf("标准化工具参数不是合法 JSON: %w", err)
	}
	entries := cleanContents(args.Entries)
	if len(entries) == 0 && args.Dropped <= 0 {
		return BatchResult{}, fmt.Errorf("标准化结果为空且未报告丢弃")
	}
	// 记忆允许模糊：模型给多了就只留前若干条，不为了保真把整批都塞进库。
	if len(entries) > RetainPerBatchMax {
		entries = entries[:RetainPerBatchMax]
	}
	if note := strings.TrimSpace(args.Note); note != "" {
		logger.Info(RoleName, "[记忆整理] 本批处理说明: %s", note)
	}
	return BatchResult{Entries: entries, Dropped: args.Dropped}, nil
}

// fitResultFromReply 解析并校验超长处理结果；空结果表示模型决定丢弃这条记忆。
func fitResultFromReply(reply agentbase.Reply, limit int) ([]string, error) {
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
	for index, entry := range entries {
		if count := len([]rune(entry)); count > limit {
			return nil, fmt.Errorf("第 %d 条处理后仍超过上限（%d > %d）", index+1, count, limit)
		}
	}
	return entries, nil
}

// summaryFromReply 解析并校验摘要结果。
func summaryFromReply(reply agentbase.Reply, limit int) (string, error) {
	call, err := pickCall(reply, summaryToolName)
	if err != nil {
		return "", err
	}
	var args struct {
		Summary string `json:"summary"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(call.Function.Arguments)), &args); err != nil {
		return "", fmt.Errorf("摘要工具参数不是合法 JSON: %w", err)
	}
	summary := strings.TrimSpace(args.Summary)
	if summary == "" {
		return "", fmt.Errorf("摘要结果为空")
	}
	// 摘要只是上下文压缩参考：允许略超建议长度，但拒绝把整段原文抄回来。
	if len([]rune(summary)) > limit*2 {
		return "", fmt.Errorf("摘要长度失控（%d 字）", len([]rune(summary)))
	}
	return summary, nil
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

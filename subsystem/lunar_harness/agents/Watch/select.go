package Watch

// select.go 观影工具的选片：候选热门 → 轻量模型挑一条 → 本地校验。
//
// 模型只通过工具提交「BV 号 + 一句理由」，正文不予采纳；返回后还要对照候选
// 再校验一次，避免模型给出候选之外的 BV 号。

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/bilibili"
	"LunarSubsystem/LunarHarness/prompts"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// selectBase 选片智能体的基座：独立的 Agent 标识，KV 快照不与别处混用。
var selectBase = agentbase.NewAgent(agentbase.AgentConfig{
	ID:        autoWatchAgent,
	Label:     autoWatchRole,
	Timeout:   selectTimeout,
	MaxRounds: 1,
})

// selectVideo 按生活系统给出的条件从候选里挑一条，返回选中的视频与理由。
func selectVideo(ctx context.Context, candidates []bilibili.VideoBrief, instruction string) (bilibili.VideoBrief, string, error) {
	if len(candidates) == 0 {
		return bilibili.VideoBrief{}, "", fmt.Errorf("没有可选的候选视频")
	}
	if agentbase.NativePriorInvokeEnabled() {
		system, err := prompts.Read(selectJSONPromptFile)
		if err == nil {
			temp := 0.0
			user := buildSelectPromptJSON(candidates, instruction)
			for attempt := 0; attempt < selectAttempts; attempt++ {
				text, callErr := agentbase.PriorText(ctx, "watch_select", string(system), user, 256, &temp)
				if callErr != nil {
					continue
				}
				chosen, reason, parseErr := parseSelectionText(text, candidates)
				if parseErr == nil {
					return chosen, reason, nil
				}
			}
		}
	}
	system, err := prompts.Read(selectPromptFile)
	if err != nil {
		return bilibili.VideoBrief{}, "", fmt.Errorf("读取选片提示词失败: %w", err)
	}
	reply, err := selectBase.StreamWithRetry(ctx, agentbase.StreamRequest{
		Messages: []agentbase.Message{
			{Role: "system", Content: string(system)},
			{Role: "user", Content: buildSelectPrompt(candidates, instruction)},
		},
		Model:       modelPrimary,
		Tools:       []agentbase.ToolDefinition{selectTool},
		ToolChoice:  "required",
		ReportTools: true,
	}, agentbase.RetryOptions{
		MaxAttempts:  selectAttempts,
		RetryLoop:    true,
		RetryStatus:  true,
		RetryNetwork: true,
		Accept: func(reply agentbase.Reply) error {
			_, _, err := parseSelection(reply, candidates)
			return err
		},
	})
	if err != nil {
		return bilibili.VideoBrief{}, "", fmt.Errorf("选片失败: %w", err)
	}
	return parseSelection(reply, candidates)
}

// buildSelectPrompt 组装条件与候选清单。
func buildSelectPrompt(candidates []bilibili.VideoBrief, instruction string) string {
	return buildSelectUserPrompt(candidates, instruction, true)
}

// buildSelectPromptJSON 组装供工具模型 JSON 生成的输入，不要求调用提交工具。
func buildSelectPromptJSON(candidates []bilibili.VideoBrief, instruction string) string {
	return buildSelectUserPrompt(candidates, instruction, false)
}

func buildSelectUserPrompt(candidates []bilibili.VideoBrief, instruction string, toolMode bool) string {
	var builder strings.Builder
	builder.WriteString("这次想看的条件：")
	if focus := strings.TrimSpace(instruction); focus != "" {
		builder.WriteString(focus)
	} else {
		builder.WriteString("没有特别条件，按我自己的兴趣挑。")
	}
	builder.WriteString("\n\n候选视频：\n")
	for _, item := range candidates {
		fmt.Fprintf(&builder, "- %s《%s》 UP主：%s 时长：%s", item.Bvid, item.Title, item.Owner, durationLabel(item.Duration))
		if desc := strings.TrimSpace(item.Desc); desc != "" {
			builder.WriteString(" 简介：")
			builder.WriteString(desc)
		}
		builder.WriteString("\n")
	}
	if toolMode {
		builder.WriteString("\n只能挑一条，调用 ")
		builder.WriteString(selectToolName)
		builder.WriteString(" 提交。不要输出正文。")
	} else {
		builder.WriteString("\n只能挑一条。只输出一个 JSON 对象，格式为 {\"bvid\":\"候选里的 BV 号\",\"reason\":\"一句第一人称的话\"}，不要代码块、不要解释。")
	}
	return builder.String()
}

// durationLabel 时长展示成「M 分 S 秒」。
func durationLabel(duration int) string {
	if duration <= 0 {
		return "未知"
	}
	return fmt.Sprintf("%d 分 %d 秒", duration/60, duration%60)
}

// parseSelection 解析并校验选片结果：BV 号必须落在候选里，理由不能为空。
func parseSelection(reply agentbase.Reply, candidates []bilibili.VideoBrief) (bilibili.VideoBrief, string, error) {
	allow := make(map[string]bilibili.VideoBrief, len(candidates))
	for _, item := range candidates {
		allow[item.Bvid] = item
	}
	for _, call := range reply.ToolCalls {
		if call.Function.Name != selectToolName {
			continue
		}
		var args struct {
			Bvid   string `json:"bvid"`
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(call.Function.Arguments)), &args); err != nil {
			return bilibili.VideoBrief{}, "", fmt.Errorf("选片参数不是合法 JSON: %w", err)
		}
		return validateSelection(args.Bvid, args.Reason, candidates)
	}
	if len(reply.ToolCalls) > 0 {
		return bilibili.VideoBrief{}, "", fmt.Errorf("模型调用了未知工具 %q", reply.ToolCalls[0].Function.Name)
	}
	return bilibili.VideoBrief{}, "", fmt.Errorf("模型没有调用选片工具")
}

// parseSelectionText 解析工具模型返回的纯文本 JSON（容忍代码围栏与前后解释）。
func parseSelectionText(text string, candidates []bilibili.VideoBrief) (bilibili.VideoBrief, string, error) {
	cleaned := strings.TrimSpace(text)
	cleaned = strings.TrimPrefix(cleaned, "```json")
	cleaned = strings.TrimPrefix(cleaned, "```JSON")
	cleaned = strings.TrimPrefix(cleaned, "```")
	cleaned = strings.TrimSuffix(cleaned, "```")
	cleaned = strings.TrimSpace(cleaned)
	if start, end := strings.Index(cleaned, "{"), strings.LastIndex(cleaned, "}"); start >= 0 && end > start {
		cleaned = cleaned[start : end+1]
	}
	var args struct {
		Bvid   string `json:"bvid"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(cleaned), &args); err != nil {
		return bilibili.VideoBrief{}, "", fmt.Errorf("选片结果不是合法 JSON: %w", err)
	}
	return validateSelection(args.Bvid, args.Reason, candidates)
}

// validateSelection 校验 BV 号属于候选且理由非空。
func validateSelection(bvid, reason string, candidates []bilibili.VideoBrief) (bilibili.VideoBrief, string, error) {
	bvid = strings.TrimSpace(bvid)
	reason = strings.TrimSpace(reason)
	if bvid == "" {
		return bilibili.VideoBrief{}, "", fmt.Errorf("选片没有给出 BV 号")
	}
	chosen := bilibili.VideoBrief{}
	ok := false
	for _, item := range candidates {
		if item.Bvid == bvid {
			chosen, ok = item, true
			break
		}
	}
	if !ok {
		return bilibili.VideoBrief{}, "", fmt.Errorf("选片给了候选之外的视频 %q", bvid)
	}
	if reason == "" {
		return bilibili.VideoBrief{}, "", fmt.Errorf("选片没有给出理由")
	}
	return chosen, reason, nil
}

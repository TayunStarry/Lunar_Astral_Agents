package SearchSummarizer

// agent.go 搜索摘要智能体：把页面正文交给 default_reasoning 生成摘要。
//
// 模型调用/实况/重试统一走 protocol/agentbase；所有调用（单次总结、分段摘要、
// 二次整合）都显式调度 default_reasoning，不再使用先验路由工具模型或任何旧模型。
// 长内容按内容特征自动选择「分段摘要 + 二次整合」或「标点截断后总结」。

import (
	"context"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// truncateNotice 截断策略下附加给模型的说明（不参与内容预算之外的字数限制）。
const truncateNotice = "（原文过长，已在标点位置截断，以下为保留内容）\n"

// base 智能体基座：统一持有 ID、实况显示名与调用超时。
var base = agentbase.NewAgent(agentbase.AgentConfig{
	ID:        AgentID,
	Label:     modelRole,
	Timeout:   modelTimeout,
	MaxRounds: 1,
})

// Digest 统一摘要入口：instruction 是用户原始问题，query 是检索词。
func Digest(ctx context.Context, instruction, query string, sources []Source) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	instruction = strings.TrimSpace(instruction)
	query = strings.TrimSpace(query)
	cleaned := normalizeSources(sources)
	if len(cleaned) == 0 {
		return "", fmt.Errorf("无可摘要的页面正文")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	capacity, err := PlanCapacity(instruction, query)
	if err != nil {
		return "", err
	}
	document := buildDocument(cleaned)
	plan, chunks := planContent(cleaned, document, capacity)

	logger.Info("CrystalAstral", "Web-Search 摘要规划: 模型=%s 上下文=%d 正文估算=%dtok 单次预算=%dtok 分段预算=%dtok/%d段 策略=%s",
		capacity.Model, capacity.ContextTokens, plan.TotalTokens,
		capacity.SingleInputTokens, capacity.ChunkInputTokens, capacity.MaxSegments, plan.Strategy)

	var out string
	switch plan.Strategy {
	case StrategySingle:
		out, err = summarizeSingle(ctx, instruction, query, document, capacity)
	case StrategySegment:
		out, err = summarizeSegmented(ctx, instruction, query, chunks, capacity)
	case StrategyTruncate:
		out, err = summarizeTruncated(ctx, instruction, query, document, capacity)
	default:
		return "", fmt.Errorf("未知摘要策略: %s", plan.Strategy)
	}
	if err != nil {
		return "", err
	}
	out = strings.TrimSpace(out)
	if out == "" {
		return "", fmt.Errorf("摘要结果为空")
	}
	if isNoRelevanceDigest(out) {
		logger.SubWarn("CrystalAstral", "WebSearch", "摘要模型返回否定占位句，改用动态预算正文抽取兜底")
		out = extractiveDigest(cleaned, capacity)
	}
	recordLastDigest(query, string(plan.Strategy), plan, capacity, out)
	return out, nil
}

// summarizeSingle 单次总结（内容在单次输入预算内）。
func summarizeSingle(ctx context.Context, instruction, query, text string, capacity Capacity) (string, error) {
	system, template, err := loadPromptPair(promptSingle)
	if err != nil {
		return "", err
	}
	user := renderPrompt(template,
		"{instruction}", instruction,
		"{query}", query,
		"{output_limit}", fmt.Sprint(tokensToRunes(capacity.FinalOutputTokens)),
		"{longtext}", text)
	return chat(ctx, system, user)
}

// summarizeTruncated 标点截断策略：先把超长内容在标点位置截断到单次输入预算内，再总结。
func summarizeTruncated(ctx context.Context, instruction, query, document string, capacity Capacity) (string, error) {
	noticeTokens := estimateTokens(truncateNotice)
	budget := capacity.SingleInputTokens - noticeTokens
	if budget <= 0 {
		return "", fmt.Errorf("单次输入预算不足以容纳截断提示（可用 %d token）", capacity.SingleInputTokens)
	}
	truncated := truncateAtPunctuation(document, budget)
	if strings.TrimSpace(truncated) == "" {
		return "", fmt.Errorf("正文在标点位置截断后为空")
	}
	return summarizeSingle(ctx, instruction, query, truncateNotice+truncated, capacity)
}

// summarizeSegmented 分段摘要 + 二次整合。
func summarizeSegmented(ctx context.Context, instruction, query string, chunks []string, capacity Capacity) (string, error) {
	if len(chunks) == 0 {
		return "", fmt.Errorf("正文分段结果为空")
	}
	if len(chunks) > capacity.MaxSegments {
		return "", fmt.Errorf("正文分段数 %d 超过上下文可整合上限 %d", len(chunks), capacity.MaxSegments)
	}

	// 实际分段数可能小于上限：按实际段数重新分配每段摘要输出预算，保证最终整合不越界。
	itemOverhead := estimateTokens("### 第 99/99 段摘要\n\n")
	segmentOutputTokens := capacity.SegmentOutputTokens
	if perChunk := capacity.FinalInputTokens/len(chunks) - itemOverhead; perChunk < segmentOutputTokens {
		segmentOutputTokens = perChunk
	}
	if segmentOutputTokens <= 0 {
		return "", fmt.Errorf("上下文窗口不足以容纳 %d 个分段摘要", len(chunks))
	}
	outputRunes := fmt.Sprint(tokensToRunes(segmentOutputTokens))

	system, template, err := loadPromptPair(promptSegment)
	if err != nil {
		return "", err
	}

	summaries := make([]string, 0, len(chunks))
	failed := 0
	for index, chunk := range chunks {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		user := renderPrompt(template,
			"{instruction}", instruction,
			"{query}", query,
			"{segment_index}", fmt.Sprint(index+1),
			"{segment_total}", fmt.Sprint(len(chunks)),
			"{output_limit}", outputRunes,
			"{segment_text}", chunk)
		summary, callErr := chat(ctx, system, user)
		if callErr != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			failed++
			logger.SubWarn("CrystalAstral", "WebSearch", "第 %d/%d 段摘要失败，跳过该段: %v", index+1, len(chunks), callErr)
			continue
		}
		summary = strings.TrimSpace(summary)
		if summary == "" {
			failed++
			logger.SubWarn("CrystalAstral", "WebSearch", "第 %d/%d 段摘要为空，跳过该段", index+1, len(chunks))
			continue
		}
		// 防御性收敛：模型超出单段输出预算时按 token 预算在标点处收敛，避免最终整合越界。
		if estimateTokens(summary) > segmentOutputTokens {
			summary = truncateAtPunctuation(summary, segmentOutputTokens)
			if summary == "" {
				failed++
				continue
			}
		}
		summaries = append(summaries, fmt.Sprintf("### 第 %d/%d 段摘要\n%s", index+1, len(chunks), summary))
	}
	if len(summaries) == 0 {
		return "", fmt.Errorf("全部 %d 段摘要均失败", len(chunks))
	}
	if failed > 0 {
		logger.SubWarn("CrystalAstral", "WebSearch", "分段摘要部分失败：成功 %d 段 / 共 %d 段", len(summaries), len(chunks))
	}
	return integrateSummaries(ctx, instruction, query, summaries, capacity)
}

// integrateSummaries 对所有分段摘要做二次整合，生成最终摘要。
func integrateSummaries(ctx context.Context, instruction, query string, summaries []string, capacity Capacity) (string, error) {
	system, template, err := loadPromptPair(promptMerge)
	if err != nil {
		return "", err
	}
	joined := strings.Join(summaries, "\n\n")
	if estimateTokens(joined) > capacity.FinalInputTokens {
		joined = truncateAtPunctuation(joined, capacity.FinalInputTokens)
	}
	if strings.TrimSpace(joined) == "" {
		return "", fmt.Errorf("分段摘要合并后为空")
	}
	user := renderPrompt(template,
		"{instruction}", instruction,
		"{query}", query,
		"{output_limit}", fmt.Sprint(tokensToRunes(capacity.FinalOutputTokens)),
		"{summaries}", joined)
	return chat(ctx, system, user)
}

// chat 统一摘要模型调用：显式调度 default_reasoning，流式输出经 agentbase 实况与计量。
func chat(ctx context.Context, system, user string) (string, error) {
	messages := []chatMessage{
		{Role: "system", Content: system},
		{Role: "user", Content: user},
	}
	req := agentbase.StreamRequest{
		Agent:    AgentID,
		Role:     modelRole,
		Model:    summaryModel,
		Messages: messages,
		Timeout:  modelTimeout,
	}
	temperature, topP, repeatPenalty := 0.2, 0.9, 1.05
	req.Temperature = &temperature
	req.TopP = &topP
	req.RepeatPenalty = &repeatPenalty

	reply, err := base.StreamWithRetry(ctx, req, agentbase.RetryOptions{
		MaxAttempts: loopRetries + 1,
		RetryLoop:   true,
		Accept: func(reply agentbase.Reply) error {
			if strings.TrimSpace(reply.Text) == "" {
				return fmt.Errorf("模型 API 返回空响应")
			}
			return nil
		},
		OnRetry: func(attempt int, err error) {
			logger.Warn("CrystalAstral", "摘要模型输出异常，已重试（%d/%d）: %v", attempt, loopRetries, err)
		},
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(reply.Text), nil
}

package SearchSummarizer

// agent.go 搜索者-摘要：把全部来源页正文拼接为长文，一次调用按原始指令做针对性提取。
// 模型调用、推理实况与循环监管统一走 protocol/agentbase。

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// Digest 统一摘要入口：instruction 是原始指令，作为噪音剔除的准绳。
func Digest(ctx context.Context, instruction, query string, sources []Source) (out string, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(sources) == 0 {
		return "", fmt.Errorf("无可摘要的页面正文")
	}

	// 先验路由工具优先：人格自动发起搜索时速度优先，默认走嵌入向量提取式摘要
	// （不卸载主模型、不调用生成长链）；工具不可用/失败才回落下面的生成式摘要。
	if agentbase.NativePriorInvokeEnabled() {
		if out, ok := priorDigest(ctx, instruction, query, sources); ok {
			recordLastDigest(query, out)
			return out, nil
		}
	}

	system, userTemplate := loadPromptPair(promptName)
	user := renderPrompt(userTemplate,
		"{instruction}", instruction,
		"{query}", query,
		"{longtext}", encodeSources(sources))
	text, err := chat(ctx, []chatMessage{
		{Role: "system", Content: system},
		{Role: "user", Content: user},
	})
	if err != nil {
		return "", err
	}
	if isNoRelevanceDigest(text) {
		// 模型仍可能退回「未检索到」占位句；直接改用页面正文摘要，
		// 保证调用方拿到的是内容而不是一句否定说明。
		out = pageContentDigest(sources)
	} else {
		out = text
	}
	recordLastDigest(query, out)
	return out, nil
}

// priorDigest 通过先验路由工具模型的 abstract 能力做长文有损摘要
// （模型内部分窗嵌入 → TopK 筛选 → LLM + n-gram 先验生成）。
// 返回 false 表示工具不可用、响应不合法或结果为空，由调用方回落原有生成式摘要。
func priorDigest(ctx context.Context, instruction, query string, sources []Source) (string, bool) {
	docs := make([]string, 0, len(sources))
	for _, src := range sources {
		var b strings.Builder
		if title := strings.TrimSpace(src.Title); title != "" {
			b.WriteString(title)
			b.WriteString("\n")
		}
		if text := strings.TrimSpace(src.Text); text != "" {
			b.WriteString(text)
		}
		if b.Len() > 0 {
			docs = append(docs, b.String())
		}
	}
	if len(docs) == 0 {
		return "", false
	}
	payload, err := json.Marshal(map[string]any{
		"type": "abstract",
		"input": map[string]any{
			"texts": docs,
		},
		"params": map[string]any{
			"query":       query,
			"instruction": instruction,
			"top_k":       6,
		},
	})
	if err != nil {
		return "", false
	}
	raw, err := agentbase.PriorInvoke(ctx, string(payload))
	if err != nil {
		logger.SubWarn("CrystalAstral", "SearchSummarizer", "先验路由摘要失败，回落生成式摘要: %v", err)
	}
	if strings.TrimSpace(raw) == "" {
		return "", false
	}
	var out struct {
		OK    bool `json:"ok"`
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Result struct {
			Strategy string `json:"strategy"`
			Text     string `json:"text"`
			Windows  int    `json:"windows"`
			Selected int    `json:"selected"`
			Dropped  int    `json:"dropped"`
			Fallback bool   `json:"fallback"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		logger.SubWarn("CrystalAstral", "SearchSummarizer", "先验路由摘要响应解析失败，回落生成式摘要: %v", err)
		return "", false
	}
	if !out.OK {
		code, message := "UNKNOWN", ""
		if out.Error != nil {
			code, message = out.Error.Code, out.Error.Message
		}
		logger.SubWarn("CrystalAstral", "SearchSummarizer", "先验路由摘要返回错误（%s: %s），回落生成式摘要", code, message)
		return "", false
	}
	text := strings.TrimSpace(out.Result.Text)
	if text == "" {
		return "", false
	}
	if isNoRelevanceDigest(text) {
		return pageContentDigest(sources), true
	}
	return text, true
}

// chat 摘要模型单次调用：回落主模型，不覆盖模型名。
func chat(ctx context.Context, messages []chatMessage) (string, error) {
	req := agentbase.StreamRequest{
		Agent:    AgentID,
		Role:     modelRole,
		Messages: messages,
		Timeout:  120 * time.Second,
	}
	temperature, topP, repeatPenalty := 0.2, 0.9, 1.05
	req.Temperature = &temperature
	req.TopP = &topP
	req.RepeatPenalty = &repeatPenalty
	reply, err := agentbase.StreamWithRetry(ctx, req, agentbase.RetryOptions{
		MaxAttempts: loopRetries + 1,
		RetryLoop:   true,
		OnRetry: func(attempt int, err error) {
			logger.Warn("CrystalAstral", "模型输出陷入重复，已中断并重试（%d/%d）", attempt, loopRetries)
		},
	})
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(reply.Text) == "" {
		return "", fmt.Errorf("模型 API 返回空响应")
	}
	return reply.Text, nil
}

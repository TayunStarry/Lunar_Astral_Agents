package Search

// readurl.go 「读取指定页面」入口：浏览器抓取单页 + default_reasoning 摘要。

import (
	"context"
	"fmt"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/agents/SearchSummarizer"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/executors/WebCrawler"
	"LunarSubsystem/LunarHarness/internal/textutil"
)

// ReadURL 打开指定页面并生成摘要，返回页面标题与摘要正文。
func ReadURL(target, instruction string) (title string, summary string, err error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", "", fmt.Errorf("页面地址为空")
	}
	instruction = strings.TrimSpace(instruction)
	if instruction == "" {
		instruction = readURLInstruction
	}

	runMu.Lock()
	defer runMu.Unlock()

	cfg := WebCrawler.LoadConfig()
	budget := cfg.MaxRunSeconds
	if budget <= 0 || budget > readPageMaxSeconds {
		budget = readPageMaxSeconds
	}
	deadline := time.Now().Add(time.Duration(budget) * time.Second)
	runCtx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()

	capacity, capErr := SearchSummarizer.PlanCapacity(instruction, target)
	if capErr != nil {
		return "", "", fmt.Errorf("摘要容量规划失败: %w", capErr)
	}
	logger.Info("CrystalAstral", "Web-Search 读取指定页面: %s（单页配额 %d 字，模型上下文 %d token）",
		textutil.TruncateRunes(target, logPreviewRunes), capacity.ExtractTotalRunes, capacity.ContextTokens)

	page, fetchErr := WebCrawler.FetchPage(target, budget, cfg, capacity.ExtractTotalRunes, deadline)
	if fetchErr != nil {
		return "", "", fetchErr
	}
	title = textutil.FirstNonEmpty(page.Title, page.Domain, target)
	sources := []SearchSummarizer.Source{{
		Label: "指定页面",
		Title: title,
		URL:   textutil.FirstNonEmpty(page.URL, target),
		Text:  page.Text,
	}}

	summary, digestErr := SearchSummarizer.Digest(runCtx, instruction, title, sources)
	if digestErr != nil || strings.TrimSpace(summary) == "" {
		if digestErr == nil {
			digestErr = fmt.Errorf("页面摘要为空")
		}
		logger.SubWarn("CrystalAstral", "WebSearch", "指定页面摘要失败，改用动态预算正文抽取兜底: %v", digestErr)
		if extracted, extractErr := SearchSummarizer.ExtractiveDigest(sources); extractErr == nil {
			summary = extracted
		} else {
			return title, "", fmt.Errorf("页面摘要生成失败: %w", digestErr)
		}
	}
	summary = strings.TrimSpace(summary)

	if cacheErr := WebCrawler.RememberSummary(target, title, summary, cfg); cacheErr != nil {
		logger.SubWarn("CrystalAstral", "WebSearch", "写入页面近期访问缓存失败: %v", cacheErr)
	}
	logger.Info("CrystalAstral", "Web-Search 指定页面读取完成: 「%s」摘要 %d 字", title, len([]rune(summary)))
	return title, summary, nil
}

package Search

// search.go 联网检索入口。
//
// 全链路只做调度与上下文管理：
//   1. 确定性查询规划（天气直连或检索词整理，不调用规划模型）；
//   2. 按摘要模型 default_reasoning 的实际上下文窗口动态规划容量；
//   3. WebCrawler 用原生浏览器模拟访问抓取页面（严禁调用第三方搜索引擎 API）；
//   4. SearchSummarizer 统一调度 default_reasoning 生成摘要（长内容自动适配策略）；
//   5. 输出收口：摘要失败时使用动态预算的正文抽取兜底。

import (
	"context"
	"fmt"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/agents/SearchSummarizer"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/weather"
	"LunarSubsystem/LunarHarness/executors/WebCrawler"
	"LunarSubsystem/LunarHarness/internal/textutil"
)

// Run 执行一次联网检索并返回最终摘要报告。
func Run(instruction string) (string, error) {
	instruction = strings.TrimSpace(instruction)
	if instruction == "" {
		return "", fmt.Errorf("空指令")
	}

	runMu.Lock()
	defer runMu.Unlock()

	cfg := WebCrawler.LoadConfig()
	started := time.Now()
	deadline := started.Add(time.Duration(cfg.MaxRunSeconds) * time.Second)
	runCtx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	logger.Info("CrystalAstral", "Web-Search 网络搜索开始: %s", textutil.TruncateRunes(instruction, logPreviewRunes))

	// 1) 确定性查询规划
	decision := planInstruction(instruction)
	logger.Info("CrystalAstral", "Web-Search 路由决策: pipeline=%s query=%s",
		decision.Pipeline, textutil.TruncateRunes(decision.Query, logPreviewRunes))

	if decision.Pipeline == PipelineWeather {
		timeout := weather.QueryTimeout
		if remaining := time.Until(deadline); remaining < timeout {
			timeout = remaining
		}
		if timeout <= 0 {
			logger.SubWarn("CrystalAstral", "WebSearch", "天气查询跳过：检索总时长已用尽")
		} else {
			weatherCtx, cancelWeather := context.WithTimeout(runCtx, timeout)
			data, weatherErr := weather.Query(weatherCtx, decision.City)
			cancelWeather()
			if weatherErr == nil {
				logger.Info("CrystalAstral", "Web-Search 天气直连完成（跳过检索）: %s", data.City)
				return weather.Render(data), nil
			}
			logger.SubWarn("CrystalAstral", "WebSearch", "天气查询失败，回退检索管线: %v", weatherErr)
		}
		decision.Query = normalizeSearchQuery(instruction)
		if decision.Query == "" {
			decision.Query = instruction
		}
	}
	query := decision.Query

	// 2) 动态容量规划：摘要输入/输出与抓取配额全部由 default_reasoning 的上下文窗口推导
	capacity, capErr := SearchSummarizer.PlanCapacity(instruction, query)
	if capErr != nil {
		return "", fmt.Errorf("摘要容量规划失败: %w", capErr)
	}

	// 3) 浏览器抓取
	detailCount := cfg.DetailCount()
	if m := WebCrawler.PageCountFromInstruction(instruction); m > 0 {
		detailCount = m
	}
	crawl, crawlErr := WebCrawler.Crawl(query, detailCount, cfg, capacity.ExtractTotalRunes, deadline)
	if crawlErr != nil {
		return "", crawlErr
	}
	logger.Info("CrystalAstral", "Web-Search 使用引擎 [%s]: %d 条结果，正文总配额 %d 字（模型上下文 %d token）",
		crawl.Engine, len(crawl.Extract.Results), capacity.ExtractTotalRunes, capacity.ContextTokens)

	// 4) 统一摘要（内部按内容特征自动适配单次 / 分段整合 / 标点截断）
	sources := buildSources(crawl)
	digest, digestErr := SearchSummarizer.Digest(runCtx, instruction, query, sources)
	if digestErr != nil {
		logger.SubWarn("CrystalAstral", "WebSearch", "摘要生成失败，输出将走确定性兜底: %v", digestErr)
	}

	// 5) 确定性兜底：同样遵循动态上下文预算，不保留固定字数截断
	fallback := ""
	if digestErr != nil || strings.TrimSpace(digest) == "" {
		if extracted, extractErr := SearchSummarizer.ExtractiveDigest(sources); extractErr == nil {
			fallback = extracted
		} else {
			logger.SubWarn("CrystalAstral", "WebSearch", "正文抽取兜底不可用: %v", extractErr)
		}
	}

	input := reportInput{
		Instruction: instruction,
		Query:       query,
		EngineName:  crawl.EngineName,
		Engine:      crawl.Extract,
		Digest:      digest,
		Fallback:    fallback,
		Pages:       crawl.Pages,
		Interrupted: crawl.Interrupted,
		Elapsed:     time.Since(started).Round(100 * time.Millisecond).String(),
	}
	report := composeReport(input)
	recordLastSearch(query, crawl.Engine, report, len(crawl.Pages), started)
	logger.Info("CrystalAstral", "Web-Search 网络搜索完成: 耗时 %s，详情页 %d 个，报告 %d 字",
		input.Elapsed, len(crawl.Pages), len([]rune(report)))
	return report, nil
}

// buildSources 把抓取结果转换为摘要来源列表：搜索结果页 + 各详情页。
func buildSources(crawl WebCrawler.CrawlResult) []SearchSummarizer.Source {
	sources := make([]SearchSummarizer.Source, 0, len(crawl.Pages)+1)
	if strings.TrimSpace(crawl.SearchText) != "" {
		sources = append(sources, SearchSummarizer.Source{
			Label: "搜索结果页",
			Title: textutil.FirstNonEmpty(crawl.Extract.Title, crawl.EngineName+"搜索结果"),
			URL:   textutil.FirstNonEmpty(crawl.Extract.URL, crawl.SearchURL),
			Text:  crawl.SearchText,
		})
	}
	for index, page := range crawl.Pages {
		sources = append(sources, SearchSummarizer.Source{
			Label: fmt.Sprintf("详情页 %d", index+1),
			Title: textutil.FirstNonEmpty(page.Title, page.Domain),
			URL:   page.URL,
			Text:  page.Text,
		})
	}
	return sources
}

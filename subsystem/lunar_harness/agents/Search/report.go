package Search

// report.go 输出收口：优先模型摘要，失败或否定占位时输出确定性兜底报告。
// 兜底报告不再做任何固定字数截断：正文摘录由动态上下文预算的 ExtractiveDigest 提供。

import (
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/agents/SearchSummarizer"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/executors/WebCrawler"
	"LunarSubsystem/LunarHarness/internal/textutil"
)

// composeReport 组合最终输出：摘要有效则直接返回，否则输出兜底报告。
func composeReport(in reportInput) string {
	digest := strings.TrimSpace(in.Digest)
	if digest != "" && !SearchSummarizer.IsNoRelevance(digest) {
		return digest
	}
	if digest != "" {
		logger.SubWarn("CrystalAstral", "WebSearch", "摘要为否定占位句，切换确定性兜底输出")
	} else {
		logger.SubWarn("CrystalAstral", "WebSearch", "无有效摘要，输出确定性兜底报告")
	}
	return composeReportFallback(in)
}

// composeReportFallback 生成确定性兜底报告：检索概况 + 已采集内容摘录 + 来源列表。
func composeReportFallback(in reportInput) string {
	engineName := textutil.FirstNonEmpty(in.EngineName, "必应")
	var b strings.Builder
	b.WriteString("【网络搜索兜底输出】")
	if in.Interrupted {
		b.WriteString("（浏览器窗口在中途被关闭，以下基于已采集信息）")
	}
	b.WriteString("\n\n本次未能完成针对性摘要，以下为已采集的原始信息。\n检索词「")
	b.WriteString(in.Query)
	b.WriteString("」，")
	b.WriteString(engineName)
	b.WriteString("结果页共识别 ")
	fmt.Fprint(&b, len(in.Engine.Results))
	b.WriteString(" 条结果，耗时 ")
	b.WriteString(in.Elapsed)
	b.WriteString("。\n")

	if fallback := strings.TrimSpace(in.Fallback); fallback != "" {
		b.WriteString("\n◆ 已采集页面内容摘录：\n")
		b.WriteString(fallback)
		b.WriteString("\n")
	}
	if len(in.Engine.Results) > 0 {
		b.WriteString("\n◆ 结果页概览：\n")
		for index, hit := range in.Engine.Results {
			fmt.Fprintf(&b, "%d. %s（%s）\n", index+1, hit.Title, WebCrawler.DomainOf(hit.URL))
		}
	}
	if len(in.Pages) > 0 {
		b.WriteString("\n◆ 打开的页面：\n")
		for index, page := range in.Pages {
			fmt.Fprintf(&b, "%d. 「%s」（%s，正文 %d 字）\n",
				index+1, textutil.FirstNonEmpty(page.Title, page.Domain), page.Domain, page.TextChars)
		}
	} else {
		b.WriteString("\n◆ 打开的页面：本次未获取到可用的详情页内容。\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

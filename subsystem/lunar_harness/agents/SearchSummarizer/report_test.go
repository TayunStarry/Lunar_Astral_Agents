package SearchSummarizer

// report_test.go 摘要兜底与占位句识别的单元测试。

import (
	"strings"
	"testing"
)

func TestIsNoRelevanceDigest(t *testing.T) {
	if !IsNoRelevance("未检索到与问题直接相关的信息。") {
		t.Fatal("否定占位句应被识别")
	}
	if IsNoRelevance("模型在 4096 token 上下文下动态规划摘要预算。") {
		t.Fatal("正常摘要不应被误判")
	}
	if IsNoRelevance(strings.Repeat("这是一段很长的正文摘要，不应因为包含否定词而被误判。", 5)) {
		t.Fatal("长摘要不应被当作占位句")
	}
}

func TestExtractiveDigestRespectsCapacity(t *testing.T) {
	capacity := Capacity{SingleInputTokens: 60}
	sources := []Source{
		{Label: "详情页 1", Title: "页面一", URL: "https://example.com/1", Text: strings.Repeat("第一页面正文内容。", 20)},
		{Label: "详情页 2", Title: "页面二", URL: "https://example.com/2", Text: strings.Repeat("第二页面正文内容。", 20)},
	}
	out := extractiveDigest(sources, capacity)
	if strings.TrimSpace(out) == "" {
		t.Fatal("正文抽取兜底不应为空")
	}
	if estimateTokens(out) > capacity.SingleInputTokens+2 {
		t.Fatalf("正文抽取兜底应受动态预算约束，实际 %d > %d", estimateTokens(out), capacity.SingleInputTokens)
	}
	if !strings.Contains(out, "页面一") || !strings.Contains(out, "页面二") {
		t.Fatalf("兜底应保留各来源标题: %q", out)
	}
}

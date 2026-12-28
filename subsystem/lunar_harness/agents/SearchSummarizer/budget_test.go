package SearchSummarizer

// budget_test.go 动态容量规划、token 估算与长内容策略的纯函数测试（不依赖模型运行时）。

import (
	"strings"
	"testing"
)

func TestEstimateTokensConservative(t *testing.T) {
	if got := estimateTokens(""); got != 0 {
		t.Fatalf("空文本 token 应为 0，实际 %d", got)
	}
	// 4 个汉字按 1 字 1 token 保守估算。
	if got := estimateTokens("你好世界"); got != 4 {
		t.Fatalf("汉字估算应为 4，实际 %d", got)
	}
	// 8 个 ASCII 字母按 4 字符 1 token 估算。
	if got := estimateTokens("abcdefgh"); got != 2 {
		t.Fatalf("ASCII 字母估算应为 2，实际 %d", got)
	}
	if estimateTokens("中文 mixed text") <= 0 {
		t.Fatal("混合文本估算应大于 0")
	}
}

func TestSplitByTokenBudgetRespectsBudget(t *testing.T) {
	paragraph := strings.Repeat("这是需要被切分的长段落内容，用来验证标点断句。", 8)
	text := strings.Join([]string{paragraph, "第二段补充说明。", paragraph}, "\n\n")
	const budget = 24
	chunks := splitByTokenBudget(text, budget)
	if len(chunks) < 2 {
		t.Fatalf("超预算文本应切分为多段，实际 %d 段", len(chunks))
	}
	for i, chunk := range chunks {
		if strings.TrimSpace(chunk) == "" {
			t.Fatalf("第 %d 段为空", i)
		}
		if got := estimateTokens(chunk); got > budget {
			t.Fatalf("第 %d 段超出预算：%d > %d", i, got, budget)
		}
	}
	if splitByTokenBudget("", budget) != nil {
		t.Fatal("空文本不产生分段")
	}
	if splitByTokenBudget("abc", 0) != nil {
		t.Fatal("非法预算不产生分段")
	}
}

func TestTruncateAtPunctuationFitsBudget(t *testing.T) {
	text := strings.Repeat("第一句话描述背景信息。第二句话给出关键数据！第三句话补充结论？", 6)
	const budget = 14
	cut := truncateAtPunctuation(text, budget)
	if strings.TrimSpace(cut) == "" {
		t.Fatal("截断结果不应为空")
	}
	if estimateTokens(cut) > budget {
		t.Fatalf("截断结果超出预算: %d > %d", estimateTokens(cut), budget)
	}
	if len([]rune(cut)) >= len([]rune(text)) {
		t.Fatal("超长文本应被截断")
	}
	if got := truncateAtPunctuation("短文本。", budget); got != "短文本。" {
		t.Fatalf("预算内文本不应被截断，实际 %q", got)
	}
}

func TestChooseStrategyByContentFeatures(t *testing.T) {
	capacity := Capacity{SingleInputTokens: 100, ChunkInputTokens: 100, MaxSegments: 4}
	cases := []struct {
		name    string
		profile contentProfile
		want    Strategy
	}{
		{"预算内单次总结", contentProfile{TotalTokens: 80, SourceCount: 1}, StrategySingle},
		{"略超预算的单页截断", contentProfile{TotalTokens: 120, SourceCount: 1, ParagraphCount: 2}, StrategyTruncate},
		{"多来源优先分段", contentProfile{TotalTokens: 120, SourceCount: 2}, StrategySegment},
		{"大幅超限优先分段", contentProfile{TotalTokens: 160, SourceCount: 1}, StrategySegment},
		{"结构清晰长文分段", contentProfile{TotalTokens: 120, SourceCount: 1, HeadingCount: 3, ParagraphCount: 4}, StrategySegment},
		{"超出分段总容量只能截断", contentProfile{TotalTokens: 500, SourceCount: 2}, StrategyTruncate},
	}
	for _, tc := range cases {
		if got := chooseStrategy(tc.profile, capacity); got != tc.want {
			t.Errorf("%s: 策略=%s，期望 %s", tc.name, got, tc.want)
		}
	}
}

func TestPlanContentFallsBackWhenTooManyChunks(t *testing.T) {
	capacity := Capacity{SingleInputTokens: 10, ChunkInputTokens: 10, MaxSegments: 2}
	sources := []Source{{Label: "详情页 1", Title: "测试", Text: strings.Repeat("一句话。", 30)}}
	document := buildDocument(sources)
	plan, _ := planContent(sources, document, capacity)
	if plan.Strategy != StrategyTruncate {
		t.Fatalf("分段数超出上限时应回退截断策略，实际 %s", plan.Strategy)
	}
}

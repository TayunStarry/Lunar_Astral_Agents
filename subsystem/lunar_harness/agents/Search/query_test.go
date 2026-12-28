package Search

// query_test.go 确定性查询规划规则测试。

import "testing"

func TestPlanInstructionWeather(t *testing.T) {
	d := planInstruction("南京今天天气怎么样")
	if d.Pipeline != PipelineWeather {
		t.Fatalf("应命中天气管线，实际 %s", d.Pipeline)
	}
	if d.City != "南京" {
		t.Fatalf("城市解析应为南京，实际 %q", d.City)
	}
}

func TestPlanInstructionKeepsKnowledgeQuestionAsSearch(t *testing.T) {
	d := planInstruction("为什么下雨天气会变冷")
	if d.Pipeline != PipelineSearch {
		t.Fatalf("知识类问题应走检索管线，实际 %s", d.Pipeline)
	}
}

func TestPlanInstructionStripsPoliteness(t *testing.T) {
	d := planInstruction("帮我查一下 Qwen4 的上下文长度")
	if d.Pipeline != PipelineSearch {
		t.Fatalf("应走检索管线，实际 %s", d.Pipeline)
	}
	if d.Query != "Qwen4 的上下文长度" {
		t.Fatalf("检索词清洗异常: %q", d.Query)
	}
}

func TestNormalizeSearchQueryFallback(t *testing.T) {
	// 裸词开头且无空白边界时不能误伤检索词本身。
	if got := normalizeSearchQuery("搜索算法的时间复杂度"); got != "搜索算法的时间复杂度" {
		t.Fatalf("裸动词开头不应被剥离: %q", got)
	}
	if got := normalizeSearchQuery("搜索 量子计算 2026 进展"); got != "量子计算 2026 进展" {
		t.Fatalf("带空白边界的口语前缀应被剥离: %q", got)
	}
	if got := normalizeSearchQuery("“量子计算 2026 进展”"); got != "量子计算 2026 进展" {
		t.Fatalf("引号清洗异常: %q", got)
	}
}

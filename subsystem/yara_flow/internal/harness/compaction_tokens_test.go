package harness

import (
	"strings"
	"testing"

	"YaraFlow/internal/llm"
)

// PlanCompactionByTokens 应保留尾部约 retainTokens 的原文，而不是固定几条消息。
func TestPlanCompactionByTokensKeepsTailBudget(t *testing.T) {
	msgs := []llm.ChatMessage{
		{Role: "system", Content: "系统提示"},
		{Role: "user", Content: "任务目标"},
	}
	for i := 0; i < 12; i++ {
		msgs = append(msgs,
			llm.ChatMessage{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "c", Function: llm.ToolCallFunction{Name: "read_file"}}}},
			llm.ChatMessage{Role: "tool", Content: strings.Repeat("旧", 300)},
		)
	}

	start, end, ok := PlanCompactionByTokens(msgs, 600)
	if !ok {
		t.Fatal("历史明显超过保留预算时应返回可压缩区间")
	}
	if start < 2 || end <= start || end >= len(msgs) {
		t.Fatalf("压缩区间不合理: start=%d end=%d len=%d", start, end, len(msgs))
	}
	tail := 0
	for _, m := range msgs[end:] {
		tail += EstimateMessageTokens(m)
	}
	if tail < 600 {
		t.Fatalf("尾部保留 %d token，少于要求的 600", tail)
	}
}

// 历史还没到保留预算时不应压缩，避免小任务一开头就被摘要。
func TestPlanCompactionByTokensSkipsSmallHistory(t *testing.T) {
	msgs := []llm.ChatMessage{
		{Role: "system", Content: "系统提示"},
		{Role: "user", Content: "任务目标"},
		{Role: "assistant", Content: "我先看看"},
		{Role: "user", Content: "继续"},
	}
	if _, _, ok := PlanCompactionByTokens(msgs, 10000); ok {
		t.Fatal("整段历史小于保留预算时不应压缩")
	}
}

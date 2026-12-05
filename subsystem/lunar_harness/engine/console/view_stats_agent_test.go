package console

// view_stats_agent_test.go 校验「智能体命中」面板：人格单跳、全体命中与主要稀释者。

import (
	"strings"
	"testing"
)

func TestStatsAgentBodyShowsPersonaAndDiluter(t *testing.T) {
	stats := ModelCallStats{
		PromptTokens:       10000,
		CachedPromptTokens: 4470,
		AgentUsage: map[string]AgentUsage{
			"lunar":            {Calls: 4, PromptTokens: 4000, CachedPromptTokens: 3880},
			"crystal":          {Calls: 1, PromptTokens: 1000, CachedPromptTokens: 970},
			"memory_organizer": {Calls: 6, PromptTokens: 5000},
		},
	}

	body := strings.Join(statsAgentBody(100, stats), "\n")
	for _, want := range []string{
		"人格合计 97.0%",
		"全体 44.7%",
		"最大稀释 memory_organizer 占输入 50.0% / 命中 0.0%",
		"智能体",
		"调用",
		"输入",
		"解码",
		"命中率",
		"lunar",
		"crystal",
		"memory_organizer",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("智能体命中面板缺少 %q:\n%s", want, body)
		}
	}
	if strings.Index(body, "memory_organizer") > strings.Index(body, "lunar") {
		t.Fatalf("应按输入 token 降序，memory_organizer 应在 lunar 之前:\n%s", body)
	}

	found := false
	for _, row := range statsSpeedRows(stats) {
		if row.label == "人格命中" {
			found = true
			if row.value != "97.0" {
				t.Fatalf("人格命中应为 97.0，实际 %s", row.value)
			}
		}
	}
	if !found {
		t.Fatal("速度指标缺少「人格命中」行")
	}
}

func TestStatsAgentBodyEmptyWithoutUsage(t *testing.T) {
	if body := statsAgentBody(100, ModelCallStats{}); len(body) != 0 {
		t.Fatalf("没有分项用量时不应占版面: %v", body)
	}
}

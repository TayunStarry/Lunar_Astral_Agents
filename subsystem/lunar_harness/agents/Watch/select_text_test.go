package Watch

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/bilibili"
)

func TestBuildSelectPrompt(t *testing.T) {
	candidates := []bilibili.VideoBrief{{Bvid: "BV1aaa", Title: "猫猫日常", Owner: "up", Duration: 65}}
	prompt := buildSelectPrompt(candidates, "想看猫")
	if !strings.Contains(prompt, selectToolName) {
		t.Fatalf("工具模式应要求调用选片工具: %q", prompt)
	}
	if !strings.Contains(prompt, "BV1aaa") || !strings.Contains(prompt, "想看猫") {
		t.Fatalf("选片提示缺少候选或条件: %q", prompt)
	}
}
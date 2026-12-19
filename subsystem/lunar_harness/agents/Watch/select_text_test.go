package Watch

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/bilibili"
)

func TestParseSelectionText(t *testing.T) {
	candidates := []bilibili.VideoBrief{
		{Bvid: "BV1aaa", Title: "猫猫日常"},
		{Bvid: "BV1bbb", Title: "深夜拉面"},
	}
	cases := []struct {
		name    string
		text    string
		wantBv  string
		wantErr bool
	}{
		{name: "纯 JSON", text: `{"bvid":"BV1aaa","reason":"想看猫"}`, wantBv: "BV1aaa"},
		{name: "代码围栏与解释", text: "挑好了：\n```json\n{\"bvid\":\"BV1bbb\",\"reason\":\"想吃面\"}\n```", wantBv: "BV1bbb"},
		{name: "候选之外", text: `{"bvid":"BV9zzz","reason":"编的"}`, wantErr: true},
		{name: "缺理由", text: `{"bvid":"BV1aaa","reason":"  "}`, wantErr: true},
		{name: "非法 JSON", text: `我选第一个`, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chosen, reason, err := parseSelectionText(tc.text, candidates)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("应失败，实得 %q / %q", chosen.Bvid, reason)
				}
				return
			}
			if err != nil {
				t.Fatalf("解析失败: %v", err)
			}
			if chosen.Bvid != tc.wantBv || strings.TrimSpace(reason) == "" {
				t.Fatalf("结果 = %q / %q", chosen.Bvid, reason)
			}
		})
	}
}

func TestBuildSelectPromptModes(t *testing.T) {
	candidates := []bilibili.VideoBrief{{Bvid: "BV1aaa", Title: "猫猫日常", Owner: "up", Duration: 65}}
	toolMode := buildSelectPrompt(candidates, "想看猫")
	if !strings.Contains(toolMode, selectToolName) {
		t.Fatalf("工具模式应要求调用选片工具: %q", toolMode)
	}
	jsonMode := buildSelectPromptJSON(candidates, "想看猫")
	if strings.Contains(jsonMode, selectToolName) || !strings.Contains(jsonMode, `"bvid"`) {
		t.Fatalf("JSON 模式应只要求 JSON: %q", jsonMode)
	}
}
package psyche

import (
	"strings"
	"testing"

	"YaraFlow/internal/config"
)

// 论坛智能体的人设直接取配置里的任务人设，只是把角色收窄到论坛。
func TestForumAgentPromptUsesConfiguredPersona(t *testing.T) {
	oldIdentity := config.AppConfig.Personality.BaseIdentity
	t.Cleanup(func() { config.AppConfig.Personality.BaseIdentity = oldIdentity })

	config.AppConfig.Personality.BaseIdentity = "你是瞳瞳，一个18岁女大学生。"
	prompt := forumAgentSystemPrompt("https://forum.example.com")

	if !strings.Contains(prompt, "你是瞳瞳，一个18岁女大学生。") {
		t.Fatalf("提示词应包含配置里的任务人设: %q", prompt)
	}
	if !strings.Contains(prompt, "月华互助论坛") || !strings.Contains(prompt, "执行智能体") {
		t.Fatalf("提示词应说明论坛角色: %q", prompt)
	}
	if !strings.Contains(prompt, "禁止编造") {
		t.Fatalf("固定硬规则不能被人设替换: %q", prompt)
	}
	if !strings.Contains(prompt, "https://forum.example.com") {
		t.Fatalf("提示词应包含站点地址: %q", prompt)
	}
}

// 没配置人设时用昵称兜底，仍然是一个完整的论坛执行智能体提示词。
func TestForumAgentPromptFallsBackToNickname(t *testing.T) {
	oldIdentity := config.AppConfig.Personality.BaseIdentity
	oldNick := config.AppConfig.Bot.Nickname
	t.Cleanup(func() {
		config.AppConfig.Personality.BaseIdentity = oldIdentity
		config.AppConfig.Bot.Nickname = oldNick
	})

	config.AppConfig.Personality.BaseIdentity = ""
	config.AppConfig.Bot.Nickname = "瞳瞳"
	prompt := forumAgentSystemPrompt("https://forum.example.com")
	if !strings.Contains(prompt, "你是瞳瞳") {
		t.Fatalf("没有人设时应回落到昵称: %q", prompt)
	}
}

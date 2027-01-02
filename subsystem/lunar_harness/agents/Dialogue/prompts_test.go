package Dialogue

// prompts_test.go 主对话人设必须知道语瞳是月华的妹妹，并带上她的外观；
// 两个人格的提示词都不能把外观占位符原样交给模型。

import (
	"strings"
	"testing"
)

func TestSystemPromptIncludesYutongSister(t *testing.T) {
	prompt := SystemPrompt()
	for _, want := range []string{
		"语瞳（小名瞳瞳）也是你的妹妹",
		"妹妹语瞳（瞳瞳）的外貌：",
		"蓝紫色眼睛",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("人设提示词缺少 %q", want)
		}
	}
}

// TestRolePromptReplacesAppearancePlaceholders 月华与琉璃的提示词都由 RolePrompt 装配：
// 外观与共享段落占位符必须全部替换，列表里的任何一个都不得残留。
func TestRolePromptReplacesAppearancePlaceholders(t *testing.T) {
	placeholders := []string{
		"{base-persona}",
		"{shared-resources}",
		"{persona-shared}",
		"{persona:",
		"{lunar-appearance}",
		"{crystal-appearance}",
		"{yutong-appearance}",
		"{friends-appearance}",
	}
	for _, name := range []string{"lunarRole.md", "crystalRole.md"} {
		prompt := RolePrompt(name)
		if strings.TrimSpace(prompt) == "" {
			t.Fatalf("%s 渲染结果为空", name)
		}
		for _, placeholder := range placeholders {
			if strings.Contains(prompt, placeholder) {
				t.Fatalf("%s 渲染后仍残留占位符 %s", name, placeholder)
			}
		}
		if !strings.Contains(prompt, "蓝紫色眼睛") {
			t.Fatalf("%s 未注入人物外观", name)
		}
	}
}

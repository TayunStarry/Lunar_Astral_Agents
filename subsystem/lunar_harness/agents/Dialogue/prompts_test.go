package Dialogue

// prompts_test.go 主对话人设必须知道语瞳是月华的妹妹，并带上她的外观。

import (
	"strings"
	"testing"
)

func TestSystemPromptIncludesYutongSister(t *testing.T) {
	prompt := SystemPrompt("月华外观", "琉璃外观")
	for _, want := range []string{
		"语瞳（小名瞳瞳）也是你的妹妹",
		"语瞳（瞳瞳）：",
		"蓝紫色眼睛",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("人设提示词缺少 %q", want)
		}
	}
}

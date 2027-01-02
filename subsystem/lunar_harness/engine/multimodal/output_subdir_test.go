package multimodal

import (
	"strings"
	"testing"
)

func TestNormalizeOutputSubdir(t *testing.T) {
	cases := map[string]string{
		"我的分镜":         "我的分镜",
		" 星月/项目 ":      "星月/项目",
		"../escape":    "",
		"mv/星月守护":      "mv/星月守护",
		"mv/../escape": "",
		"a\\b:c":       "a/bc",
		"":             "",
		" . ":          "",
	}
	for input, want := range cases {
		got := normalizeOutputSubdir(input)
		if got != want {
			t.Fatalf("normalizeOutputSubdir(%q) = %q，期望 %q", input, got, want)
		}
		for _, segment := range strings.Split(got, "/") {
			if strings.ContainsAny(segment, `<>:"\|?*`) || segment == "." || segment == ".." {
				t.Fatalf("输出子目录包含非法段：%q（来自 %q）", segment, input)
			}
		}
	}
}

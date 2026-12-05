package multimodal

import (
	"strings"
	"testing"
)

func TestNormalizeOutputSubdir(t *testing.T) {
	cases := map[string]string{
		"我的演绎":      "我的演绎",
		" 星月/项目 ":   "星月项目",
		"../escape": "escape",
		"a\\b:c":    "abc",
		"":          "",
		" . ":       "",
	}
	for input, want := range cases {
		got := normalizeOutputSubdir(input)
		if got != want {
			t.Fatalf("normalizeOutputSubdir(%q) = %q，期望 %q", input, got, want)
		}
		if strings.ContainsAny(got, `<>:"/\|?*`) {
			t.Fatalf("输出子目录不能包含路径分隔符或 Windows 非法字符：%q", got)
		}
	}
}

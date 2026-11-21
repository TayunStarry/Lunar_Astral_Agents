package multimodal

import (
	"testing"

	"LunarSubsystem/LunarHarness/internal/asciipath"
)

func TestNormalizeOutputSubdir(t *testing.T) {
	cases := map[string]string{
		"我的演绎":      "sub-" + asciipath.HashTag("我的演绎"),
		" 星月/项目 ":   "sub-" + asciipath.HashTag("星月项目"),
		"../escape": "escape",
		"a\\b:c":    "abc",
		"":          "",
		" . ":       "",
	}
	for input, want := range cases {
		if got := normalizeOutputSubdir(input); got != want {
			t.Fatalf("normalizeOutputSubdir(%q) = %q，期望 %q", input, got, want)
		}
		if got := normalizeOutputSubdir(input); got != "" && !asciipath.IsASCII(got) {
			t.Fatalf("输出子目录必须是 ASCII：%q", got)
		}
	}
}

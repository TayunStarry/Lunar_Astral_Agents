package textutil

import (
	"strings"
	"testing"
)

func TestNormalizeUserNameFallsBackToDefault(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "子幽"},
		{"   ", "子幽"},
		{"钛宇星光阁", "钛宇星光阁"},
		{"  小明  ", "小明"},
		{"a]b", "子幽"},
		{"[用户]", "子幽"},
		{"a:b", "子幽"},
		{"a：b", "子幽"},
		{"a/b", "子幽"},
		{"a\nb", "子幽"},
		{"..", "子幽"},
		{strings.Repeat("长", MaxUserNameRunes), strings.Repeat("长", MaxUserNameRunes)},
		{strings.Repeat("长", MaxUserNameRunes+1), "子幽"},
	}
	for _, c := range cases {
		if got := NormalizeUserName(c.in); got != c.want {
			t.Errorf("NormalizeUserName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
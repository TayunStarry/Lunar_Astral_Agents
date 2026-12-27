package memory

import "testing"

// 用户名缺失或含破坏前缀语法的字符时，前缀统一回落到默认用户名。
func TestSpeakerPrefixNormalizesUserName(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "[用户: 子幽]: "},
		{"   ", "[用户: 子幽]: "},
		{"月华", "[用户: 月华]: "},
		{"  小明  ", "[用户: 小明]: "},
		{"坏]名", "[用户: 子幽]: "},
		{"坏:名", "[用户: 子幽]: "},
	}
	for _, c := range cases {
		if got := SpeakerPrefix(c.in); got != c.want {
			t.Errorf("SpeakerPrefix(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestWithSpeakerPrefixReplacesNonStandardPrefix(t *testing.T) {
	got := WithSpeakerPrefix("坏]名", "[用户: 旧名]: 你好")
	if got != "[用户: 子幽]: 你好" {
		t.Fatalf("WithSpeakerPrefix = %q", got)
	}
}
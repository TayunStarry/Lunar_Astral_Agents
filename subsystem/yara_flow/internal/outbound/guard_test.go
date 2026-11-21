package outbound

import (
	"strings"
	"testing"

	"YaraFlow/internal/platform"
)

func TestInspectSensitiveNormalText(t *testing.T) {
	for _, text := range []string{
		"今天天气不错，出去走走吗",
		"这段代码用 for 循环写就行",
		"https://example.com/path?q=1",
	} {
		if v := inspectSensitive(text); v != nil {
			t.Fatalf("普通文本不应命中: %q -> %s", text, v.Rule)
		}
	}
}

func TestInspectSensitivePatterns(t *testing.T) {
	cases := map[string]string{
		"我的 key 是 sk-abcdefghijklmnopqrstuvwxyz123456":                            "openai_key",
		"-----BEGIN RSA PRIVATE KEY-----\nMIIE...":                                "private_key",
		"token=eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghijklmnop": "jwt",
		"https://user:pass@example.com/api":                                       "url_credential",
		"AKIAABCDEFGHIJKLMNOP":                                                    "aws_key",
	}
	for text, want := range cases {
		v := inspectSensitive(text)
		if v == nil || v.Rule != want {
			t.Fatalf("%q 应命中 %s，实际 %+v", text, want, v)
		}
	}
}

func TestMaskSecretDoesNotLeakFullKey(t *testing.T) {
	secret := "sk-abcdefghijklmnopqrstuvwxyz123456"
	masked := maskSecret(secret)
	if strings.Contains(masked, secret) || len(masked) > 7 {
		t.Fatalf("脱敏结果不应包含完整密钥: %q", masked)
	}
}

func TestSendShadowModeStillSends(t *testing.T) {
	d := &textDriver{}
	if err := New(d).Send(platform.Message{GroupID: "g1", Content: "配置是 sk-abcdefghijklmnopqrstuvwxyz123456"}); err != nil {
		t.Fatalf("影子模式不应拦截: %v", err)
	}
	if len(d.sent) != 1 {
		t.Fatalf("影子模式应照常发送，实际 %d 条", len(d.sent))
	}
}

func TestSendEnforceModeBlocks(t *testing.T) {
	d := &textDriver{}
	err := New(d).SetGuardMode(GuardEnforce).Send(platform.Message{
		GroupID: "g1",
		Content: "-----BEGIN PRIVATE KEY-----\nMIIE...",
	})
	if err == nil || !strings.Contains(err.Error(), "出口守卫拦截") {
		t.Fatalf("enforce 模式应拦截，实际 %v", err)
	}
	if len(d.sent) != 0 {
		t.Fatalf("拦截后不应发送，实际 %d 条", len(d.sent))
	}
}

// Exit 是每次发送新建的，默认模式必须走包级配置，否则启动时切换不会生效。
func TestDefaultGuardModeAppliesToNewExit(t *testing.T) {
	prev := DefaultGuardMode()
	t.Cleanup(func() { SetDefaultGuardMode(prev) })

	SetDefaultGuardMode(GuardEnforce)
	d := &textDriver{}
	if err := New(d).Send(platform.Message{GroupID: "g1", Content: "sk-abcdefghijklmnopqrstuvwxyz123456"}); err == nil {
		t.Fatal("包级 enforce 应作用于新出口")
	}
	if len(d.sent) != 0 {
		t.Fatalf("拦截后不应发送，实际 %d", len(d.sent))
	}

	SetDefaultGuardMode(GuardShadow)
	d2 := &textDriver{}
	if err := New(d2).Send(platform.Message{GroupID: "g1", Content: "sk-abcdefghijklmnopqrstuvwxyz123456"}); err != nil {
		t.Fatalf("影子模式不应拦截: %v", err)
	}
	if len(d2.sent) != 1 {
		t.Fatalf("影子模式应发送，实际 %d", len(d2.sent))
	}
}

func TestSendGuardOff(t *testing.T) {
	d := &textDriver{}
	if err := New(d).SetGuardMode(GuardOff).Send(platform.Message{GroupID: "g1", Content: "sk-abcdefghijklmnopqrstuvwxyz123456"}); err != nil {
		t.Fatal(err)
	}
	if len(d.sent) != 1 {
		t.Fatalf("关闭守卫后应发送，实际 %d 条", len(d.sent))
	}
}

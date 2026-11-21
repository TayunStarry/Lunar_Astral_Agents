package outbound

import (
	"regexp"
	"strings"
)

// GuardMode 出口守卫的运行方式。
type GuardMode int

const (
	// GuardShadow 命中只记日志，仍然照常发送——先用真实消息验证规则误报率。
	GuardShadow GuardMode = iota
	// GuardEnforce 命中直接拦截，不发送。
	GuardEnforce
	// GuardOff 不检查。
	GuardOff
)

// violation 一次敏感模式命中。
type violation struct {
	// Rule 规则名，便于统计哪条规则在误报。
	Rule string
	// Evidence 脱敏后的证据（只留开头几个字符），不把凭据原文写进日志。
	Evidence string
}

// 敏感模式：只拦明显不该出现在聊天里的凭据形态，不做主观词表。
// 误报率靠影子日志观察，确认后再切 enforce。
var sensitivePatterns = []struct {
	name string
	re   *regexp.Regexp
}{
	{"private_key", regexp.MustCompile(`-----BEGIN (?:RSA |EC |OPENSSH |DSA )?PRIVATE KEY-----`)},
	{"openai_key", regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}`)},
	{"aws_key", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{"github_token", regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}`)},
	{"slack_token", regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}`)},
	{"jwt", regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`)},
	{"long_base64", regexp.MustCompile(`\b[A-Za-z0-9+/]{160,}={0,2}`)},
	{"url_credential", regexp.MustCompile(`://[^/\s:@]+:[^/\s@]+@`)},
}

// inspectSensitive 返回第一条命中的敏感规则；没有命中返回 nil。
func inspectSensitive(text string) *violation {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	for _, p := range sensitivePatterns {
		if loc := p.re.FindStringIndex(text); loc != nil {
			return &violation{Rule: p.name, Evidence: maskSecret(text[loc[0]:loc[1]])}
		}
	}
	return nil
}

// maskSecret 只保留开头 4 个字符，其余用 *** 代替，避免日志二次泄露。
func maskSecret(s string) string {
	r := []rune(s)
	if len(r) <= 4 {
		return "***"
	}
	return string(r[:4]) + "***"
}

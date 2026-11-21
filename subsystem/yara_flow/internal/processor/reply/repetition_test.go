package reply

import (
	"strings"
	"testing"

	"YaraFlow/internal/expression"
)

func TestSanitizeRepetitionKeepsNormalText(t *testing.T) {
	texts := []string{
		"我觉得这个方案可行，明天再讨论吧。",
		"哈哈哈哈",
		"好耶！！！",
		"",
	}
	for _, text := range texts {
		got, degenerate := sanitizeRepetition(text)
		if degenerate || got != text {
			t.Errorf("正常文本不应被改动，input=%q got=%q degenerate=%v", text, got, degenerate)
		}
	}
}

// 整整一条只有"啊"/"哈哈"的复读：没有信息量，整条丢弃。
func TestSanitizeRepetitionDropsDegenerate(t *testing.T) {
	for _, text := range []string{
		strings.Repeat("啊", 300),
		strings.Repeat("哈哈", 80),
		strings.Repeat("😂", 100),
		strings.Repeat("啊！", 60),
	} {
		got, degenerate := sanitizeRepetition(text)
		if !degenerate || got != "" {
			t.Errorf("退化复读应整条丢弃，input_len=%d got=%q degenerate=%v", len([]rune(text)), got, degenerate)
		}
	}
}

// 有正常内容但尾巴拖了一长串同一个字：折叠而不是丢弃。
func TestSanitizeRepetitionCollapsesRun(t *testing.T) {
	text := "今天真的好开心" + strings.Repeat("啊", 50)
	got, degenerate := sanitizeRepetition(text)
	if degenerate {
		t.Fatal("包含正常内容时不应整条丢弃")
	}
	if strings.Count(got, "啊") > expression.KeptRuneRun {
		t.Errorf("连续同字应折叠到 %d 个以内，got=%q", expression.KeptRuneRun, got)
	}
	if !strings.HasSuffix(got, "…") {
		t.Errorf("折叠后应有省略号，got=%q", got)
	}
}

// 同一短语连续复读：折叠成两遍 + 省略号，长度大幅收敛。
func TestSanitizeRepetitionCollapsesPattern(t *testing.T) {
	text := strings.Repeat("好的呀", 20)
	got, degenerate := sanitizeRepetition(text)
	if degenerate {
		t.Fatal("三种字符的复读不算完全退化，应折叠而不是丢弃")
	}
	if got != "好的呀好的呀…" {
		t.Errorf("短语复读应折叠成两遍，got=%q", got)
	}
}

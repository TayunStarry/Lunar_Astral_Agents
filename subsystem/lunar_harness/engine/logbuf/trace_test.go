package logbuf

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// 单轮文本不再按字符上限截断：完整保留全部内容（UTF-8 安全由字符串拼接天然保证）。
func TestAppendTurnTextKeepsFullContent(t *testing.T) {
	existing := strings.Repeat("思", 64*1024)
	out := appendTurnText(existing, "考")
	if !utf8.ValidString(out) {
		t.Fatal("append broke UTF-8")
	}
	if got := len([]rune(out)); got != 64*1024+1 {
		t.Fatalf("expected %d runes without truncation, got %d", 64*1024+1, got)
	}
	if !strings.HasSuffix(out, "考") {
		t.Fatal("tail should keep newest rune")
	}
}

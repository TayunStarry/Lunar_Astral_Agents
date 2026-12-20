package agentbase

import (
	"strings"
	"testing"
)

func TestToolResultSummaryKeepsFullText(t *testing.T) {
	content := strings.Repeat("琉璃立绘细节", 150) // 900 字，超过旧的 400 字截断阈值
	got := toolResultSummary(content)
	if strings.Contains(got, "共 ") || strings.Contains(got, "…") {
		t.Fatalf("工具结果摘要不应出现省略标记：%q", got[:120])
	}
	if got != content {
		t.Fatalf("工具结果应保留完整内容，长度 %d != %d", len([]rune(got)), len([]rune(content)))
	}
	if got := toolResultSummary("  \n\t "); got != "完成（无返回内容）" {
		t.Fatalf("空返回应使用固定文案：%q", got)
	}
}

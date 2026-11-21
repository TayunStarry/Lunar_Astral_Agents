package reply

import (
	"strings"
	"testing"
)

func TestExtractToolResultsKeepsFailureNotice(t *testing.T) {
	rg := &ReplyGenerator{}
	ctx := "基础上下文\n" +
		"—— 第1轮工具执行结果 ——\n" +
		"· web_search: 今天北京晴，28 度\n" +
		"—— 第2轮工具执行结果 ——\n" +
		"· weather [失败]: 城市不存在\n"
	got := rg.extractToolResultsOnly(ctx)
	if !strings.Contains(got, "今天北京晴") {
		t.Fatalf("成功结果应保留: %q", got)
	}
	if !strings.Contains(got, "没成功的工具") || !strings.Contains(got, "weather [失败]") {
		t.Fatalf("失败的工具也要告诉回复器: %q", got)
	}
	if strings.Index(got, "没成功的工具") > strings.Index(got, "查到的信息") {
		t.Fatalf("失败提示应排在查到的信息之前，避免被截断: %q", got)
	}
}

func TestExtractToolResultsOnlyFailures(t *testing.T) {
	rg := &ReplyGenerator{}
	ctx := "—— 第1轮工具执行结果 ——\n· weather [失败]: 城市不存在\n"
	got := rg.extractToolResultsOnly(ctx)
	if got == "" || strings.Contains(got, "查到的信息") {
		t.Fatalf("只有失败时不该出现“查到的信息”: %q", got)
	}
	if !strings.Contains(got, "城市不存在") {
		t.Fatalf("失败原因应保留: %q", got)
	}
}

package memory

// context_test.go 统一交互上下文文本：单段 RAG 记忆，标题 + 正文 + 链接，空字段省略。

import (
	"strings"
	"testing"
)

func TestContextRecordFormat(t *testing.T) {
	record := ContextRecord{
		Subject: "《求助：登录一直失败》",
		Detail:  "本次需求：帮忙看看登录失败；最终答复：先换一个入口试试",
		Link:    "https://bbs.example.com/t/42",
	}
	want := "《求助：登录一直失败》：本次需求：帮忙看看登录失败；最终答复：先换一个入口试试。" +
		"链接：https://bbs.example.com/t/42"
	if got := record.String(); got != want {
		t.Fatalf("上下文文本不符\n期望:\n%s\n实际:\n%s", want, got)
	}
}

// TestContextRecordFlattensMarkdown 正文里的标题、列表、引用与空行必须压平成一段，
// 保证拼进 `- [时间] 正文` 时不会撑断列表，同时不丢任何可见文本。
func TestContextRecordFlattensMarkdown(t *testing.T) {
	record := ContextRecord{
		Subject: "《求助》",
		Detail:  "- 对方对月华说：已经按步骤排查过了。\n\n> 月华回应：那就先换一个入口试试。\n\n## 后续\n\n1. 等对方回复",
	}
	got := record.String()
	if strings.ContainsAny(got, "\n\r") {
		t.Fatalf("记忆不应包含换行: %q", got)
	}
	for _, want := range []string{
		"《求助》：",
		"对方对月华说：已经按步骤排查过了。",
		"月华回应：那就先换一个入口试试。",
		"后续",
		"1. 等对方回复",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("压平后缺少 %q: %q", want, got)
		}
	}
	if strings.Contains(got, "## ") || strings.Contains(got, "> ") || strings.Contains(got, "- 对方") {
		t.Fatalf("排版符号应被去掉: %q", got)
	}
}

func TestContextRecordOmitsEmptyFields(t *testing.T) {
	record := ContextRecord{
		Subject: "《求助》",
		Detail:  "- 某某对月华说：已经按步骤排查过了。\n- 月华回应：那就先换一个入口试试。",
	}
	got := record.String()
	if strings.Contains(got, "链接：") {
		t.Fatalf("空链接不应渲染：\n%s", got)
	}
	if strings.HasSuffix(got, "\n") {
		t.Fatalf("末尾不应保留空行: %q", got)
	}
	if !strings.HasPrefix(got, "《求助》：") {
		t.Fatalf("标题行不符：\n%s", got)
	}
}

func TestContextRecordWithoutSubject(t *testing.T) {
	got := ContextRecord{Detail: "随手记一句"}.String()
	if got != "随手记一句" {
		t.Fatalf("无标题时只保留正文，实际 %q", got)
	}
}

package ui

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
)

func TestWindowShortcutAndCommandReopenFrontend(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30, NewTheme(false, false))

	pressRune(app, 'w')
	text, tone, ok := app.activeToast()
	if !ok || tone != "ok" || !strings.Contains(text, "已打开前端窗口：前端群聊") {
		t.Fatalf("按 w 应重新打开前端群聊窗口，toast=%q tone=%q ok=%v", text, tone, ok)
	}

	pressRune(app, ':')
	typeText(app, "前端 记忆库")
	pressKey(app, tcell.KeyEnter)
	text, tone, ok = app.activeToast()
	if !ok || tone != "ok" || !strings.Contains(text, "已打开前端窗口：记忆库") {
		t.Fatalf(":前端 记忆库 应打开记忆库窗口，toast=%q tone=%q ok=%v", text, tone, ok)
	}

	pressRune(app, ':')
	typeText(app, "前端 资源库")
	pressKey(app, tcell.KeyEnter)
	text, tone, ok = app.activeToast()
	if !ok || tone != "error" || !strings.Contains(text, "未知的前端窗口") {
		t.Fatalf("已移除的资源库窗口应给出错误回执，toast=%q tone=%q ok=%v", text, tone, ok)
	}

	pressRune(app, ':')
	typeText(app, "前端 不存在")
	pressKey(app, tcell.KeyEnter)
	text, tone, ok = app.activeToast()
	if !ok || tone != "error" || !strings.Contains(text, "未知的前端窗口") {
		t.Fatalf("未知前端窗口应给出错误回执，toast=%q tone=%q ok=%v", text, tone, ok)
	}
}

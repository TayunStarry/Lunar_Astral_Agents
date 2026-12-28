package ui

import (
	"strings"
	"testing"
)

func TestRunModeStripAndShortcutRemoved(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 100, 30, NewTheme(false, false))
	text := renderText(app, sim, 100, 30)
	for _, word := range []string{"运行模式", "完整模式", "纯服务器模式"} {
		if strings.Contains(text, word) {
			t.Fatalf("总览不应再显示运行模式开关条（发现 %q）:\n%s", word, text)
		}
	}
	for i := range app.hits {
		if app.hits[i].Action == "server.mode.toggle" {
			t.Fatal("总览不应再存在 server.mode.toggle 命中区域")
		}
	}
	app.page = PageOverview
	app.openActionsForContext()
	if app.overlay.Kind != OverlayActions || len(app.overlay.Actions) == 0 || app.overlay.Actions[0].ID != "window.open" {
		t.Fatalf("总览操作菜单首项应为重新打开前端群聊窗口，实际=%+v", app.overlay.Actions)
	}
}
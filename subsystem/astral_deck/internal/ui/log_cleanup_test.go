package ui

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
)

func TestLogsPageShowsAutoCleanupAndOneClickClear(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 100, 30, NewTheme(false, false))
	pressRune(app, '4')
	if app.page != PageLogs {
		t.Fatalf("4 should open logs page, got %d", app.page)
	}
	text := renderText(app, sim, 100, 30)
	for _, want := range []string{"自动清理：", "一键清空历史日志", "[c] 清空"} {
		if !strings.Contains(text, want) {
			t.Fatalf("logs page missing %q:\n%s", want, text)
		}
	}
	// c 直接弹出确认框，Enter 执行清空。
	pressRune(app, 'c')
	if app.overlay.Kind != OverlayConfirm || app.overlay.Confirm == nil || app.overlay.Confirm.Action != "logs.clear" {
		t.Fatalf("c should open logs.clear confirm, got kind=%d confirm=%+v", app.overlay.Kind, app.overlay.Confirm)
	}
	pressKey(app, tcell.KeyEnter)
	if app.overlay.Kind != OverlayNone {
		t.Fatalf("confirm should close after Enter, kind=%d", app.overlay.Kind)
	}
	if len(app.logRes.Items) != 0 {
		t.Fatalf("logs should be cleared after one-click cleanup, got %d items", len(app.logRes.Items))
	}
}

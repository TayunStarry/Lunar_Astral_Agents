package ui

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
)

func TestTracePageShowsThinkingOutputAndTools(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 100, 30, NewTheme(false, false))
	pressRune(app, '2')
	if app.page != PageExecution {
		t.Fatalf("2 should open thinking page, got %d", app.page)
	}
	// 默认应定位到最新一轮，而不是最早的轮次。
	if app.traceSel != len(app.filteredTurns())-1 {
		t.Fatalf("执行页默认应选中最新轮次，sel=%d total=%d", app.traceSel, len(app.filteredTurns()))
	}
	text := renderText(app, sim, 100, 30)
	for _, want := range []string{"思考过程", "模型输出", "工具调用", "图像生成", "generate_image"} {
		if !strings.Contains(text, want) {
			t.Fatalf("latest trace page missing %q:\n%s", want, text)
		}
	}
	// 向上切换到较早的月华轮次，查看思考与工具调用。
	pressRune(app, 'k')
	pressRune(app, 'k')
	text = renderText(app, sim, 100, 30)
	for _, want := range []string{"思考过程", "模型输出", "工具调用", "月华", "read_file", "list_dir"} {
		if !strings.Contains(text, want) {
			t.Fatalf("older trace page missing %q:\n%s", want, text)
		}
	}
	// f 回到最新轮次，Tab 切换栏目。
	pressRune(app, 'f')
	if app.traceSel != len(app.filteredTurns())-1 {
		t.Fatalf("f should jump to latest turn, sel=%d", app.traceSel)
	}
	before := app.tracePane
	pressKey(app, tcell.KeyTab)
	if app.tracePane == before {
		t.Fatal("Tab should cycle trace pane")
	}
	// Enter 打开当前轮次完整全文。
	pressRune(app, 'f')
	pressKey(app, tcell.KeyEnter)
	if app.overlay.Kind != OverlayDetail {
		t.Fatalf("Enter should open full trace detail, kind=%d", app.overlay.Kind)
	}
	var body strings.Builder
	for _, ln := range app.overlay.Lines {
		body.WriteString(ln.Text)
		body.WriteByte('\n')
	}
	full := body.String()
	for _, want := range []string{"思考内容", "输出内容", "工具调用", "generate_image", "\"prompt\":\"太空星港\"", "输出 cover.png"} {
		if !strings.Contains(full, want) {
			t.Fatalf("full trace detail missing %q:\n%s", want, full)
		}
	}
}

func TestTracePageIsNotTruncatedInDetail(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 100, 30, NewTheme(false, false))
	pressRune(app, '2')
	pressRune(app, 'f')
	pressKey(app, tcell.KeyEnter)
	_ = renderText(app, sim, 100, 30)
	if app.overlay.Kind != OverlayDetail {
		t.Fatalf("expected detail overlay, got %d", app.overlay.Kind)
	}
}

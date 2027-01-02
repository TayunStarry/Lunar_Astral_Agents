package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"LunarSubsystem/AstralDeck/internal/backend"
)

type testClock struct {
	now time.Time
}

func (c *testClock) Now() time.Time { return c.now }
func (c *testClock) Advance(d time.Duration) {
	c.now = c.now.Add(d)
}

func newTestApp(t *testing.T, w, h int, th Theme) (*App, tcell.SimulationScreen, *backend.Demo, *testClock) {
	t.Helper()
	clk := &testClock{now: time.Date(2026, 12, 19, 17, 42, 10, 0, time.Local)}
	be := backend.NewDemo(backend.DemoOptions{ExportDir: t.TempDir(), Now: clk.Now})
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatalf("init sim: %v", err)
	}
	sim.SetSize(w, h)
	t.Cleanup(func() {
		sim.Fini()
		_ = be.Close()
	})
	app := NewApp(be, th, t.TempDir())
	app.nowFn = clk.Now
	app.refreshAll()
	app.nowFn = clk.Now
	return app, sim, be, clk
}

func renderText(app *App, sim tcell.SimulationScreen, w, h int) string {
	sim.SetSize(w, h)
	app.render(sim)
	var b strings.Builder
	for y := 0; y < h; y++ {
		if y > 0 {
			b.WriteByte('\n')
		}
		for x := 0; x < w; {
			r, _, _, width := sim.GetContent(x, y)
			if width < 1 {
				width = 1
			}
			if r == 0 {
				r = ' '
			}
			b.WriteRune(r)
			x += width
		}
	}
	return b.String()
}

func joinLines(text string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' {
			return ' '
		}
		return r
	}, text)
}

func TestAllPagesRenderAtResponsiveSizes(t *testing.T) {
	sizes := [][2]int{{80, 24}, {100, 30}, {160, 44}}
	themes := []Theme{NewTheme(false, false), NewTheme(true, true)}
	pageMarkers := []string{"需要关注", "思考过程", "模型槽位", "速览", "生效参数", "HTTPS 共享代理", "桌面操作授权", "创作任务"}
	for si, size := range sizes {
		for ti, th := range themes {
			app, sim, _, _ := newTestApp(t, size[0], size[1], th)
			for page := 0; page < PageCount; page++ {
				app.page = page
				text := renderText(app, sim, size[0], size[1])
				lines := strings.Split(text, "\n")
				if len(lines) != size[1] {
					t.Fatalf("size %v theme %d page %d: got %d lines", size, ti, page, len(lines))
				}
				if !strings.Contains(text, pageMarkers[page]) {
					t.Errorf("size %v theme %d page %d (%s): missing marker %q\n%s", size, ti, page, pageNames[page], pageMarkers[page], text)
				}
				if !strings.Contains(text, "ASTRAL") {
					t.Errorf("size %v page %d: missing brand", size, page)
				}
				if !strings.Contains(text, "帮助") {
					t.Errorf("size %v page %d: missing help footer", size, page)
				}
				if th.ASCII && (strings.Contains(text, "╭") || strings.Contains(text, "●")) {
					t.Errorf("ascii theme leaked unicode glyphs on page %d", page)
				}
				if si == 0 && ti == 0 && testing.Verbose() {
					t.Logf("=== 80x24 page %d (%s) ===\n%s", page, pageNames[page], text)
				}
				if si == 1 && ti == 0 && (page == 2 || page == 3) && testing.Verbose() {
					t.Logf("=== 100x30 page %d (%s) ===\n%s", page, pageNames[page], text)
				}
			}
		}
	}
}

func TestEveryOverlayRenders(t *testing.T) {
	sizes := [][2]int{{80, 24}, {100, 30}, {160, 44}}
	for _, size := range sizes {
		app, sim, _, _ := newTestApp(t, size[0], size[1], NewTheme(false, false))
		openers := []struct {
			name string
			open func()
			want string
		}{
			{"help", func() { app.showHelp() }, "全局导航"},
			{"trace-detail", func() { app.page = PageExecution; app.openTraceDetail() }, "思考内容"},
			{"run-detail", func() { app.page = PageExecution; app.selectExecutionRun("1282"); app.openRunDetail() }, "步骤清单"},
			{"step-detail", func() { app.page = PageExecution; app.selectExecutionRun("1282"); app.openStepDetail() }, "步骤 "},
			{"model-detail", func() { app.page = PageInference; app.openModelDetail() }, "运行状态"},
			{"full-log", func() { app.page = PageLogs; app.openFullLog() }, "结构化"},
			{"actions", func() { app.page = PageExecution; app.selectExecutionRun("1282"); app.openActionsForContext() }, "查看运行与步骤详情"},
			{"export-form", func() { app.page = PageLogs; app.openExportForContext() }, "导出日志"},
			{"exports", func() { app.openExportsOverlay() }, "导出任务"},
		}
		for _, op := range openers {
			app.closeOverlay()
			op.open()
			text := renderText(app, sim, size[0], size[1])
			if !strings.Contains(text, op.want) {
				t.Errorf("size %v overlay %s: missing %q\n%s", size, op.name, op.want, text)
			}
			if !strings.Contains(text, "Esc") && !strings.Contains(text, "关闭") {
				t.Errorf("size %v overlay %s: missing close hint\n%s", size, op.name, text)
			}
		}
		// Full log raw JSON tab.
		app.closeOverlay()
		app.page = PageLogs
		app.openFullLog()
		app.overlay.Tab = 1
		text := renderText(app, sim, size[0], size[1])
		if !strings.Contains(text, `"schema"`) {
			t.Errorf("size %v full log raw tab missing JSON schema\n%s", size, text)
		}
		// Full log wrap off.
		app.overlay.Tab = 0
		app.fullWrap = false
		_ = renderText(app, sim, size[0], size[1])
		app.fullWrap = true
		// Confirm overlay.
		app.closeOverlay()
		app.page = PageExecution
		app.selectExecutionRun("1282")
		app.openActionsForContext()
		for i, it := range app.overlay.Actions {
			if it.ID == "run.cancel" {
				app.overlay.ActionSel = i
				app.executeSelectedOverlayAction()
				break
			}
		}
		text = renderText(app, sim, size[0], size[1])
		if app.overlay.Kind != OverlayConfirm || !strings.Contains(text, "确认") {
			t.Errorf("size %v confirm overlay failed: kind=%v\n%s", size, app.overlay.Kind, text)
		}
		// Config page: direct save closes no overlay and flips the row in place; undo restores it.
		app.closeOverlay()
		app.page = PageConfig
		if !selectConfigEntry(app, "system.developer") {
			t.Fatalf("size %v: system.developer missing", size)
		}
		app.editSelectedConfig()
		if app.overlay.Kind != OverlayNone {
			t.Errorf("size %v direct config save should not open overlay, kind=%v", size, app.overlay.Kind)
		}
		if e, ok := app.configEntryByPath("system.developer"); !ok || !configBoolValue(e.Value) {
			t.Errorf("size %v direct config save did not update value: %+v", size, e)
		}
		text = renderText(app, sim, size[0], size[1])
		if !strings.Contains(text, "本次可撤销 1 项") || strings.Contains(text, "待应用") {
			t.Errorf("size %v config direct-save state missing\n%s", size, text)
		}
		app.undoConfigChange()
		if e, ok := app.configEntryByPath("system.developer"); !ok || configBoolValue(e.Value) || len(app.configUndo) != 0 {
			t.Errorf("size %v config undo failed: %+v undo=%d", size, e, len(app.configUndo))
		}
	}
}

func TestDisconnectedAndDegradedStatesRender(t *testing.T) {
	clk := &testClock{now: time.Date(2026, 12, 19, 17, 42, 10, 0, time.Local)}
	be := backend.NewDemo(backend.DemoOptions{ExportDir: t.TempDir(), Now: clk.Now})
	defer be.Close()
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()
	sim.SetSize(80, 24)
	app := NewApp(&flakyBackend{Backend: be, failSnap: true}, NewTheme(false, false), t.TempDir())
	app.nowFn = clk.Now
	app.refreshAll()
	text := renderText(app, sim, 80, 24)
	if app.connMode != ConnUnavailable || !strings.Contains(text, "无法连接") {
		t.Errorf("expected unavailable state, mode=%d\n%s", app.connMode, text)
	}
	// Recover.
	app.be.(*flakyBackend).failSnap = false
	app.refreshAll()
	if app.connMode != ConnLive || !app.haveSnap {
		t.Fatalf("expected live after recovery, mode=%d haveSnap=%v", app.connMode, app.haveSnap)
	}
	// Lose connection after having data: keep snapshot and show reconnecting.
	app.be.(*flakyBackend).failSnap = true
	app.refreshAll()
	text = renderText(app, sim, 80, 24)
	if app.connMode != ConnReconnecting || !app.haveSnap || !strings.Contains(text, "重连中") {
		t.Errorf("expected reconnecting with data, mode=%d\n%s", app.connMode, text)
	}
	// Pause stays readable and shows buffered badge.
	app.be.(*flakyBackend).failSnap = false
	app.refreshAll()
	app.togglePause()
	text = renderText(app, sim, 80, 24)
	if app.connMode != ConnPaused || !strings.Contains(text, "已暂停") {
		t.Errorf("expected paused badge, mode=%d\n%s", app.connMode, text)
	}
	// Stale indicator when refresh data is old.
	app.connMode = ConnLive
	clk.Advance(6 * time.Second)
	text = renderText(app, sim, 80, 24)
	if !strings.Contains(text, "数据滞后") {
		t.Errorf("expected stale indicator\n%s", text)
	}
}

func TestTinyTerminalFallback(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 32, 7, NewTheme(false, false))
	text := renderText(app, sim, 32, 7)
	if !strings.Contains(text, "终端尺寸过小") || !strings.Contains(text, "32×7") {
		t.Fatalf("expected tiny fallback with actual size, got:\n%s", text)
	}
	// 36×8 是最低可用尺寸，应正常渲染页面而不是兜底提示。
	text = renderText(app, sim, 36, 8)
	if strings.Contains(text, "终端尺寸过小") {
		t.Fatalf("36x8 should render normally, got:\n%s", text)
	}
}

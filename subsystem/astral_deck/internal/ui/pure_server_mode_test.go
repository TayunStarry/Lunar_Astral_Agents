package ui

import (
	"strings"
	"testing"
)

func TestPureServerModeStripAndToggle(t *testing.T) {
	app, sim, be, _ := newTestApp(t, 100, 30, NewTheme(false, false))
	text := renderText(app, sim, 100, 30)
	if !strings.Contains(text, "运行模式") || !strings.Contains(text, "完整模式") {
		t.Fatalf("总览应显示运行模式与完整模式开关条:\n%s", text)
	}
	var toggleHit *Hit
	for i := range app.hits {
		if app.hits[i].Action == "server.mode.toggle" {
			toggleHit = &app.hits[i]
			break
		}
	}
	if toggleHit == nil {
		t.Fatal("总览运行模式条缺少可点击命中区域")
	}

	// 点击运行模式条：进入纯服务器模式，文案与快照同步。
	clickHit(app, *toggleHit, 1)
	snap, err := be.Snapshot(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.PureServerMode {
		t.Fatal("点击运行模式条后快照应标记纯服务器模式")
	}
	text = renderText(app, sim, 100, 30)
	if !strings.Contains(text, "纯服务器模式") || !strings.Contains(text, "已暂停人格 Tick") {
		t.Fatalf("纯服务器模式说明未显示:\n%s", text)
	}

	// 快捷键 m 切回完整模式。
	pressRune(app, 'm')
	snap, err = be.Snapshot(nil)
	if err != nil {
		t.Fatal(err)
	}
	if snap.PureServerMode {
		t.Fatal("按 m 后应切回完整模式")
	}

	// 总览操作菜单包含纯服务器模式开关项。
	app.page = PageOverview
	app.openActionsForContext()
	if app.overlay.Kind != OverlayActions || len(app.overlay.Actions) == 0 || app.overlay.Actions[0].ID != "server.mode.toggle" {
		t.Fatalf("总览操作菜单首项应为纯服务器模式开关，实际=%+v", app.overlay.Actions)
	}
}

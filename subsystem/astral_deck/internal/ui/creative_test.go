package ui

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
)

func TestCreativePageSelectionDetailAndFilter(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 100, 30, NewTheme(false, false))
	pressRune(app, '8')
	if app.page != PageCreative {
		t.Fatalf("按 8 应进入创作页，实际 page=%d", app.page)
	}
	tasks := app.filteredTasks()
	if len(tasks) < 3 {
		t.Fatalf("演示快照应包含多个创作任务：%+v", tasks)
	}
	if tasks[0].Status != "running" {
		t.Fatalf("进行中任务应排在最前：%+v", tasks)
	}
	first := tasks[0]
	pressRune(app, 'j')
	if app.taskSel != 1 {
		t.Fatalf("j 应下移选择到 1，实际 %d", app.taskSel)
	}
	pressRune(app, 'k')
	if app.taskSel != 0 {
		t.Fatalf("k 应回到 0，实际 %d", app.taskSel)
	}
	pressKey(app, tcell.KeyEnter)
	if app.overlay.Kind == OverlayNone {
		t.Fatalf("Enter 应打开任务详情浮层")
	}
	if !strings.Contains(app.overlay.Title, "创作任务") || !strings.Contains(app.overlay.Title, taskKindLabel(first.Kind)) {
		t.Fatalf("详情标题应包含任务类型：%q", app.overlay.Title)
	}
	app.closeOverlay()

	app.applyFilter("失败")
	got := app.filteredTasks()
	if len(got) != 1 || got[0].Status != "failed" {
		t.Fatalf("筛选「失败」应只剩失败任务：%+v", got)
	}
	text := renderText(app, sim, 100, 30)
	if !strings.Contains(text, "故事创作") {
		t.Fatalf("筛选失败后应显示失败任务：\n%s", text)
	}
}

func TestOverviewShowsCreativeStrip(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 100, 30, NewTheme(false, false))
	app.switchPage(PageOverview)
	text := renderText(app, sim, 100, 30)
	if !strings.Contains(text, "创作进度") {
		t.Fatalf("总览应显示进行中的创作进度条：\n%s", text)
	}
	if !strings.Contains(text, "星港夜曲") {
		t.Fatalf("总览进度条应显示进行中的音乐任务：\n%s", text)
	}
}

func TestCreativePageEmptyState(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 80, 24, NewTheme(false, false))
	app.snap.Tasks = nil
	app.switchPage(PageCreative)
	text := renderText(app, sim, 80, 24)
	if !strings.Contains(text, "当前没有进行中或最近的创作任务") {
		t.Fatalf("空态应给出引导文案：\n%s", text)
	}
}

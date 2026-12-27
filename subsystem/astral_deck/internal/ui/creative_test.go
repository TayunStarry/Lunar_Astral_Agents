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
	if !strings.Contains(text, "task_042") {
		t.Fatalf("筛选失败后应显示失败任务：\n%s", text)
	}
}

func TestCreativePageNoDuplicateTitleAndSingleProgressBar(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 120, 32, NewTheme(false, false))
	pressRune(app, '8')
	text := renderText(app, sim, 120, 32)
	if strings.Contains(text, "绘绘画") || strings.Contains(text, "绘画 · 绘画") {
		t.Fatalf("类型与标题不应重复显示：\n%s", text)
	}
	// 当前选中任务标题只在列表出现一次；详情区不再重复。
	if got := strings.Count(text, "雨夜旧书店的橱窗插画"); got != 1 {
		t.Fatalf("选中任务标题应只出现一次，实际 %d 次：\n%s", got, text)
	}
	// 整页只保留顶部「进行中平均进度」一条进度条。
	barLines := 0
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "█") && strings.Contains(line, "░") {
			barLines++
		}
	}
	if barLines != 1 {
		t.Fatalf("创作页应只有一条进度条，实际 %d 条：\n%s", barLines, text)
	}
}

func TestOverviewShowsCreativeStrip(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 100, 30, NewTheme(false, false))
	app.switchPage(PageOverview)
	text := renderText(app, sim, 100, 30)
	if !strings.Contains(text, "创作进度") {
		t.Fatalf("总览应显示进行中的创作进度：\n%s", text)
	}
	if !strings.Contains(text, "星港夜曲") {
		t.Fatalf("总览当前活动应显示进行中的音乐任务：\n%s", text)
	}
}

func TestOverviewCreativeProgressLivesInsideActivityPanel(t *testing.T) {
	for _, size := range [][2]int{{100, 30}, {80, 24}, {120, 32}, {60, 24}} {
		w, h := size[0], size[1]
		app, sim, _, _ := newTestApp(t, w, h, NewTheme(false, false))
		app.switchPage(PageOverview)
		text := renderText(app, sim, w, h)
		lines := strings.Split(text, "\n")
		activityRow, creativeRow := -1, -1
		blankStripRows := 0
		for i, line := range lines {
			if strings.Contains(line, "当前活动") && activityRow < 0 {
				activityRow = i
			}
			if strings.Contains(line, "创作进度") && creativeRow < 0 {
				creativeRow = i
			}
			// 创作进度不应再作为独立全宽横条出现在「当前活动」标题之前。
			if activityRow < 0 && strings.Contains(line, "创作进度") {
				blankStripRows++
			}
		}
		if activityRow < 0 || creativeRow < 0 {
			t.Fatalf("%dx%d 总览缺少当前活动或创作进度：\n%s", w, h, text)
		}
		if creativeRow <= activityRow {
			t.Fatalf("%dx%d 创作进度应位于当前活动面板内部：activity=%d creative=%d\n%s", w, h, activityRow, creativeRow, text)
		}
		if blankStripRows != 0 {
			t.Fatalf("%dx%d 创作进度不应在总览上方独立成条：\n%s", w, h, text)
		}
		if !strings.Contains(lines[creativeRow], "│") {
			t.Fatalf("%dx%d 创作进度行应位于卡片边框内：\n%s", w, h, text)
		}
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

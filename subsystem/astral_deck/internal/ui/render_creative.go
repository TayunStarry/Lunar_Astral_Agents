package ui

// render_creative.go 创作页与总览进度条卡的渲染。
// 页面目标：不进入任何结构就能看清每项创作的作品、阶段、百分比、耗时与失败原因。

import (
	"fmt"
	"strconv"
	"time"

	"github.com/mattn/go-runewidth"

	"LunarSubsystem/AstralDeck/internal/contract"
)

func (a *App) drawCreative(c Canvas) {
	c.Fill(a.th.Base())
	all := a.snap.Tasks
	running, done, failed := 0, 0, 0
	sumPercent, runCount := 0, 0
	for _, task := range all {
		switch task.Status {
		case "running":
			running++
			runCount++
			sumPercent += clampInt(task.Percent, 0, 100)
		case "done":
			done++
		case "failed":
			failed++
		}
	}
	avg := 0
	if runCount > 0 {
		avg = sumPercent / runCount
	}
	kpis := []kpiItem{
		{"进行中", fmt.Sprintf("%d 项", running), toneFromCount(running, "live", "muted")},
		{"最近完成", fmt.Sprintf("%d 项", done), toneFromCount(done, "ok", "muted")},
		{"失败", fmt.Sprintf("%d 项", failed), toneFromCount(failed, "error", "muted")},
		{"进行中平均进度", fmt.Sprintf("%d%%", avg), ratioInvTone(float64(avg)/100, .6)},
	}
	cols := 4
	if c.w < 72 {
		cols = 2
	}
	used := a.drawKPIs(c, 0, kpis, cols)
	rem := c.h - used
	if rem < 3 {
		return
	}
	tasks := a.filteredTasks()
	if len(tasks) == 0 {
		box := c.Sub(0, used, c.w, rem).Box(0, 0, c.w, rem, "创作任务", "")
		if box.w <= 0 || box.h <= 0 {
			return
		}
		box.TextClip(0, 1, box.w, a.th.FocusStyle(), "当前没有进行中或最近的创作任务")
		if box.h > 3 {
			msg := "在对话里让月华绘画、唱歌或演绎故事，或从资源库提交创作后，进度会实时出现在这里。"
			for i, line := range wrapText(msg, box.w) {
				if 3+i >= box.h {
					break
				}
				box.TextClip(0, 3+i, box.w, a.th.MutedStyle(), line)
			}
		}
		return
	}
	if c.w >= 108 && rem >= 8 {
		leftW := int(float64(c.w) * 0.5)
		a.drawCreativeList(c.Sub(0, used, leftW, rem), tasks)
		a.drawCreativeDetail(c.Sub(leftW+1, used, c.w-leftW-1, rem))
		return
	}
	listH := rem
	if rem >= 9 {
		listH = clampInt(len(tasks)+2, 5, rem-4)
	}
	a.drawCreativeList(c.Sub(0, used, c.w, listH), tasks)
	if rem-listH >= 4 {
		a.drawCreativeDetail(c.Sub(0, used+listH, c.w, rem-listH))
	}
}

func (a *App) drawCreativeList(area Canvas, tasks []contract.TaskProgress) {
	title := fmt.Sprintf("创作任务 · %d", len(tasks))
	box := area.Box(0, 0, area.w, area.h, title, "focus")
	if box.w <= 0 || box.h <= 0 {
		return
	}
	height := box.h
	sel := clampInt(a.taskSel, 0, len(tasks)-1)
	start := windowStart(sel, len(tasks), height)
	for i := start; i < len(tasks) && i-start < height; i++ {
		task := tasks[i]
		y := i - start
		selected := i == sel
		base := a.th.Base()
		if selected {
			fillRect(box, 0, y, box.w, 1, a.th.SelectedStyle())
			base = a.th.SelectedStyle()
		}
		tone := taskStatusTone(task.Status)
		x := 0
		if box.w >= 30 {
			box.Text(x, y, a.th.Tone(tone), taskStatusGlyph(task.Status, a.th))
			badge := taskKindBadge(task.Kind)
			badgeStyle := a.th.Tone("accent")
			if selected && !a.th.NoColor {
				badgeStyle = a.th.SelectedStyle()
			}
			box.Text(x+2, y, badgeStyle, badge)
			x = 4
		}
		barW := clampInt(box.w/4, 8, 16)
		pctText := fmt.Sprintf("%3d%%", clampInt(task.Percent, 0, 100))
		pctW := 4
		pctX := box.w - pctW
		barX := pctX - 1 - barW
		if barX < x+4 {
			barW = maxInt(4, box.w-x-8)
			barX = box.w - pctW - 1 - barW
		}
		labelW := barX - x - 1
		if labelW > 0 {
			box.TextClip(x, y, labelW, base, task.Label)
		}
		if barX >= x && barW >= 4 {
			a.colorBar(box, barX, y, barW, float64(clampInt(task.Percent, 0, 100))/100, taskProgressTone(task))
		}
		pctStyle := a.th.Tone(taskStatusTone(task.Status))
		if selected && !a.th.NoColor {
			pctStyle = a.th.SelectedStyle()
		}
		box.TextClip(pctX, y, pctW, pctStyle, pctText)
		box.AddHit(0, y, box.w, 1, "page.row.tasks", strconv.Itoa(i))
	}
}

func (a *App) drawCreativeDetail(area Canvas) {
	task, ok := a.selectedTask()
	if !ok {
		return
	}
	box := area.Box(0, 0, area.w, area.h, "进度详情 · "+taskKindLabel(task.Kind), "")
	if box.w <= 0 || box.h <= 0 {
		return
	}
	y := 0
	tone := taskStatusTone(task.Status)
	if y < box.h {
		box.Text(0, y, a.th.Tone(tone), taskStatusGlyph(task.Status, a.th))
		box.TextClip(2, y, box.w-2, a.th.Tone(tone), taskStatusLabel(task.Status))
		right := fmt.Sprintf("%d%%", clampInt(task.Percent, 0, 100))
		box.TextClip(maxInt(0, box.w-runewidth.StringWidth(right)), y, box.w, a.th.Tone(tone), right)
		y++
	}
	if y < box.h {
		y++
	}
	labelLines := wrapText(task.Label, maxInt(8, box.w-2))
	for _, line := range labelLines {
		if y >= box.h {
			break
		}
		box.TextClip(0, y, box.w, a.th.FocusStyle(), line)
		y++
	}
	if y < box.h {
		y++
	}
	if y < box.h {
		barW := maxInt(8, box.w-12)
		a.colorBar(box, 0, y, barW, float64(clampInt(task.Percent, 0, 100))/100, taskProgressTone(task))
		pct := fmt.Sprintf(" %3d%%", clampInt(task.Percent, 0, 100))
		box.TextClip(barW+1, y, box.w-barW-1, a.th.Tone(tone), pct)
		y++
	}
	if y < box.h {
		box.TextClip(0, y, box.w, a.th.MutedStyle(), "阶段")
		y++
	}
	if y < box.h {
		box.TextClip(0, y, box.w, a.th.Tone("accent"), fallback(task.Stage, "—"))
		y++
	}
	if y < box.h {
		y++
	}
	if y < box.h {
		elapsed := "—"
		if !task.StartedAt.IsZero() {
			end := a.now()
			if task.Status != "running" && !task.UpdatedAt.IsZero() {
				end = task.UpdatedAt
			}
			d := end.Sub(task.StartedAt)
			if d < 0 {
				d = 0
			}
			elapsed = manualDuration(d.Milliseconds())
		}
		line := "耗时 " + elapsed
		if task.Status == "running" && !task.UpdatedAt.IsZero() {
			line += " · 更新于 " + fmtAgo(a.now(), task.UpdatedAt)
		}
		box.TextClip(0, y, box.w, a.th.MutedStyle(), line)
		y++
	}
	if task.Status == "failed" && task.Error != "" {
		if y < box.h {
			y++
		}
		if y < box.h {
			box.TextClip(0, y, box.w, a.th.Tone("error"), "失败原因")
			y++
		}
		for _, line := range wrapText(task.Error, maxInt(8, box.w-1)) {
			if y >= box.h {
				break
			}
			box.TextClip(0, y, box.w, a.th.Base(), line)
			y++
		}
	}
	if task.Status == "done" && y < box.h {
		if y < box.h {
			y++
		}
		box.TextClip(0, y, box.w, a.th.Tone("ok"), "创作已完成，产物会出现在对话或资源库中")
		y++
	}
	if y+1 < box.h {
		box.TextClip(0, box.h-1, box.w, a.th.MutedStyle(), "Enter 完整详情 · / 筛选 · l 日志")
	}
}

// drawCreativeStrip 在总览页绘制进行中的创作任务进度条，返回占用高度。
func (a *App) drawCreativeStrip(c Canvas, tasks []contract.TaskProgress, maxRows int) int {
	if len(tasks) == 0 || maxRows <= 0 || c.w < 56 || c.h < maxRows+1 {
		return 0
	}
	height := maxRows + 1
	fillRect(c, 0, 0, c.w, height, a.th.RaisedStyle())
	accent := a.th.Tone("accent")
	title := fmt.Sprintf(" 创作进度 · %d 项进行中", len(tasks))
	c.TextClip(0, 0, c.w/2, accent, title)
	action := "[8 查看全部]"
	aw := runewidth.StringWidth(action)
	if c.w-aw-1 > runewidth.StringWidth(title) {
		c.TextClip(c.w-aw-1, 0, aw, a.th.MutedStyle(), action)
		c.AddHit(c.w-aw-1, 0, aw, 1, "open.creative", "")
	}
	for i := 0; i < maxRows && i < len(tasks); i++ {
		task := tasks[i]
		y := i + 1
		mark := a.th.Glyph("▸", ">")
		c.Text(1, y, a.th.Tone("live"), mark)
		barW := 10
		pct := fmt.Sprintf("%3d%%", clampInt(task.Percent, 0, 100))
		stage := fallback(task.Stage, "进行中")
		tail := pct + " · " + stage
		if c.w < 88 {
			tail = pct
		}
		tailW := runewidth.StringWidth(tail)
		barX := c.w - tailW - 2 - barW
		labelX := 3
		labelW := barX - labelX - 1
		if labelW < 7 {
			barW = 6
			barX = c.w - tailW - 2 - barW
			labelW = barX - labelX - 1
		}
		if labelW > 0 {
			c.TextClip(labelX, y, labelW, a.th.Base(), taskKindLabel(task.Kind)+" · "+task.Label)
		}
		if barX >= labelX && barW >= 4 {
			a.colorBar(c, barX, y, barW, float64(clampInt(task.Percent, 0, 100))/100, taskProgressTone(task))
		}
		if barX+barW+1 < c.w {
			c.TextClip(barX+barW+1, y, maxInt(1, c.w-barX-barW-1), a.th.MutedStyle(), tail)
		}
	}
	return height
}

// taskElapsedText 供总览或测试复用：把任务开始时间折算为可读耗时。
func taskElapsedText(task contract.TaskProgress, now time.Time) string {
	if task.StartedAt.IsZero() {
		return "—"
	}
	end := now
	if task.Status != "running" && !task.UpdatedAt.IsZero() {
		end = task.UpdatedAt
	}
	d := end.Sub(task.StartedAt)
	if d < 0 {
		d = 0
	}
	return manualDuration(d.Milliseconds())
}

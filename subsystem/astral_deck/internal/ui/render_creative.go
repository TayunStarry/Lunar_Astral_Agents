package ui

// render_creative.go 创作页与总览进度条卡的渲染。
// 页面目标：进入即看清有哪些创作、整体进度如何、当前任务的阶段/耗时/失败原因。
// 布局约定：页面内只保留顶部「进行中平均进度」一条进度条；列表不重复进度条与标题，
// 标题只在列表出现一次（完整内容通过 Enter 详情查看），避免信息重复与截断堆叠。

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
	avgTone := "muted"
	avgText := "—"
	if runCount > 0 {
		avgText = fmt.Sprintf("%d%%", avg)
		avgTone = ratioInvTone(float64(avg)/100, .6)
	}
	used := a.drawCreativeSummary(c, running, done, failed, avgText, avgTone, float64(avg)/100, runCount > 0)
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
			msg := "在对话里让月华绘画、唱歌，或从资源库提交创作后，进度会实时出现在这里。"
			for i, line := range wrapText(msg, box.w) {
				if 3+i >= box.h {
					break
				}
				box.TextClip(0, 3+i, box.w, a.th.MutedStyle(), line)
			}
		}
		return
	}
	if c.w >= 104 && rem >= 8 {
		leftW := clampInt(c.w*44/100, 38, 64)
		a.drawCreativeList(c.Sub(0, used, leftW, rem), tasks)
		a.drawCreativeDetail(c.Sub(leftW+1, used, c.w-leftW-1, rem))
		return
	}
	listH := rem
	if rem >= 9 {
		listH = clampInt(len(tasks)+2, 4, rem-4)
	}
	a.drawCreativeList(c.Sub(0, used, c.w, listH), tasks)
	if rem-listH >= 4 {
		a.drawCreativeDetail(c.Sub(0, used+listH, c.w, rem-listH))
	}
}

// drawCreativeSummary 绘制创作页顶部四张指标卡；第四张「进行中平均进度」是
// 整页唯一的进度条，其余三张只展示计数，避免多处进度条重复表达同一件事。
func (a *App) drawCreativeSummary(c Canvas, running, done, failed int, avgText, avgTone string, avgRatio float64, hasRunning bool) int {
	items := []kpiItem{
		{"进行中", fmt.Sprintf("%d 项", running), toneFromCount(running, "live", "muted")},
		{"最近完成", fmt.Sprintf("%d 项", done), toneFromCount(done, "ok", "muted")},
		{"失败", fmt.Sprintf("%d 项", failed), toneFromCount(failed, "error", "muted")},
		{"进行中平均进度", avgText, avgTone},
	}
	cols := 4
	if c.w < 96 {
		cols = 2
	}
	rows := (len(items) + cols - 1) / cols
	cellW := c.w / cols
	if cellW < 8 {
		cols = maxInt(1, c.w/8)
		rows = (len(items) + cols - 1) / cols
		cellW = c.w / cols
	}
	for i, it := range items {
		row, col := i/cols, i%cols
		yy := row * 2
		if yy >= c.h {
			break
		}
		x := col * cellW
		cardW := cellW - 1
		if col == cols-1 || x+cardW > c.w {
			cardW = c.w - x
		}
		if cardW < 2 {
			continue
		}
		fillRect(c, x, yy, cardW, 2, a.th.RaisedStyle())
		toneStyle := a.th.Tone(it.Tone)
		if it.Tone == "base" || it.Tone == "" {
			toneStyle = a.th.FocusStyle()
		}
		bar := a.th.Glyph("▎", "|")
		c.Text(x, yy, toneStyle, bar)
		if yy+1 < c.h {
			c.Text(x, yy+1, toneStyle, bar)
		}
		if i == 3 && hasRunning {
			valW := runewidth.StringWidth(it.Value)
			labelW := cardW - 3
			if cardW-3-valW-3 > 4 {
				labelW = cardW - 3 - valW - 3
				c.TextClip(x+cardW-1-valW, yy, valW, toneStyle, it.Value)
			}
			c.TextClip(x+2, yy, labelW, a.th.MutedStyle(), it.Label)
			if yy+1 < c.h {
				barW := cardW - 4
				if barW >= 4 {
					ratio := clampFloat(avgRatio, 0, 1)
					a.colorBar(c, x+2, yy+1, barW, ratio, it.Tone)
				}
			}
			continue
		}
		c.TextClip(x+2, yy, cardW-3, a.th.MutedStyle(), it.Label)
		if yy+1 < c.h {
			c.TextClip(x+2, yy+1, cardW-3, toneStyle, it.Value)
		}
	}
	return minInt(rows*2, maxInt(0, c.h))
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
		muted := a.th.MutedStyle()
		accent := a.th.Tone("accent")
		if selected {
			fillRect(box, 0, y, box.w, 1, a.th.SelectedStyle())
			base = a.th.SelectedStyle()
			if !a.th.NoColor {
				muted = a.th.SelectedStyle()
				accent = a.th.SelectedStyle()
			}
		}
		tone := taskStatusTone(task.Status)
		pctText := fmt.Sprintf("%3d%%", clampInt(task.Percent, 0, 100))
		pctW := 4
		pctX := box.w - pctW
		pctStyle := a.th.Tone(tone)
		if selected && !a.th.NoColor {
			pctStyle = a.th.SelectedStyle()
		}
		titleX := 2
		stageX, stageW := 0, 0
		if box.w >= 30 {
			box.Text(0, y, a.th.Tone(tone), taskStatusGlyph(task.Status, a.th))
			if box.w >= 46 {
				box.TextClip(2, y, 4, accent, taskKindLabel(task.Kind))
				titleX = 7
			}
			if box.w >= 58 {
				stageW = clampInt(box.w/5, 6, 12)
				stageX = pctX - 1 - stageW
			}
		}
		right := pctX
		if stageW > 0 {
			right = stageX
		}
		titleW := right - titleX - 1
		if titleW < 6 && stageW > 0 {
			// 太窄时优先保证作品标题，阶段留在详情区展示。
			stageW, stageX = 0, 0
			titleW = pctX - titleX - 1
		}
		if titleW > 0 {
			style := base
			if selected && a.th.NoColor {
				style = a.th.SelectedStyle()
			}
			box.TextClip(titleX, y, titleW, style, taskTitle(task))
		}
		if stageW > 0 {
			box.TextClip(stageX, y, stageW, muted, fallback(task.Stage, "—"))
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
	box := area.Box(0, 0, area.w, area.h, "当前创作 · "+taskKindLabel(task.Kind), "")
	if box.w <= 0 || box.h <= 0 {
		return
	}
	tone := taskStatusTone(task.Status)
	y := 0
	// 状态与主百分比：唯一突出展示的数值，不再画第二条进度条，也不重复作品标题。
	if y < box.h {
		box.Text(0, y, a.th.Tone(tone), taskStatusGlyph(task.Status, a.th))
		box.TextClip(2, y, maxInt(4, box.w-10), a.th.Tone(tone), taskStatusLabel(task.Status))
		pct := fmt.Sprintf("%d%%", clampInt(task.Percent, 0, 100))
		pctW := runewidth.StringWidth(pct)
		box.TextClip(maxInt(0, box.w-pctW), y, pctW, a.th.Tone(tone), pct)
		y++
	}
	if y < box.h {
		y++
	}
	if y < box.h {
		box.TextClip(0, y, box.w, a.th.MutedStyle(), "当前阶段")
		y++
	}
	stageLines := wrapText(fallback(task.Stage, "—"), maxInt(8, box.w-1))
	for i, line := range stageLines {
		if y >= box.h {
			break
		}
		if i == 0 {
			box.TextClip(0, y, box.w, a.th.Tone("accent"), line)
		} else {
			box.TextClip(0, y, box.w, a.th.Base(), line)
		}
		y++
	}
	if y < box.h {
		y++
	}
	if task.Status == "failed" && task.Error != "" {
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
		if y < box.h {
			y++
		}
	}
	writeField := func(label, value, valueTone string) {
		if y >= box.h {
			return
		}
		box.TextClip(0, y, 8, a.th.MutedStyle(), label)
		if box.w > 11 {
			box.TextClip(10, y, box.w-10, a.th.Tone(valueTone), value)
		}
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
		writeField("已耗时", elapsed, "base")
	}
	if task.Status == "running" && !task.UpdatedAt.IsZero() {
		writeField("最近更新", fmtAgo(a.now(), task.UpdatedAt), "base")
	} else if !task.UpdatedAt.IsZero() {
		writeField("完成于", fmtTime(task.UpdatedAt), "muted")
	}
	if y < box.h && task.Status == "done" {
		writeField("状态说明", "创作已完成，产物在对话或资源库中", "ok")
	}
	writeField("任务标识", task.Key, "muted")
	if y+1 < box.h {
		box.TextClip(0, box.h-1, box.w, a.th.MutedStyle(), "Enter 完整详情 · / 筛选 · l 日志")
	}
}

// drawCreativeProgressInBox 在当前活动面板内部绘制创作进度子区，返回占用行数。
// 创作进度作为「当前活动」的组成部分，使用面板内小标题与紧凑进度行，不再单独占用全宽卡片。
func (a *App) drawCreativeProgressInBox(box Canvas, y int, tasks []contract.TaskProgress, maxRows int) int {
	if len(tasks) == 0 || y < 0 || y >= box.h || box.w < 24 {
		return 0
	}
	accent := a.th.Tone("accent")
	title := fmt.Sprintf("创作进度 · %d 项进行中", len(tasks))
	box.TextClip(0, y, box.w, accent, title)
	action := "[8 查看全部]"
	aw := runewidth.StringWidth(action)
	if box.w-aw-1 > runewidth.StringWidth(title) {
		box.TextClip(box.w-aw, y, aw, a.th.MutedStyle(), action)
		box.AddHit(box.w-aw, y, aw, 1, "open.creative", "")
	}
	used := 1
	if maxRows <= 0 {
		return used
	}
	for i := 0; i < maxRows && i < len(tasks); i++ {
		row := y + used
		if row >= box.h {
			break
		}
		task := tasks[i]
		box.Text(0, row, a.th.Tone("live"), a.th.Glyph("▸", ">"))
		label := taskKindLabel(task.Kind) + " · " + taskTitle(task)
		labelNeed := runewidth.StringWidth(label)
		pct := fmt.Sprintf("%3d%%", clampInt(task.Percent, 0, 100))
		stage := fallback(task.Stage, "进行中")
		baseBarW := 8
		if box.w >= 60 {
			baseBarW = 10
		}
		// 宽度优先保证作品标题完整：富信息（百分比 + 阶段 + 进度条）放不下时，
		// 依次退化为「百分比 + 进度条」和「仅百分比」，避免窄面板只剩省略号。
		type progressTail struct {
			text string
			barW int
		}
		candidates := []progressTail{
			{pct + " · " + stage, baseBarW},
			{pct, baseBarW},
			{pct, minInt(6, baseBarW)},
		}
		chosen := candidates[len(candidates)-1]
		for _, cand := range candidates {
			tw := runewidth.StringWidth(cand.text)
			lw := box.w - tw - 2 - cand.barW - 2 - 1
			if lw >= labelNeed || (labelNeed > 20 && lw >= 12) {
				chosen = cand
				break
			}
		}
		tail := chosen.text
		barW := chosen.barW
		tailW := runewidth.StringWidth(tail)
		labelX := 2
		barX := box.w - tailW - 2 - barW
		labelW := barX - labelX - 1
		if labelW < 4 {
			barW = 0
			barX = box.w - tailW - 1
			labelW = barX - labelX - 1
		}
		if labelW > 0 {
			box.TextClip(labelX, row, labelW, a.th.Base(), label)
		}
		if barW >= 4 {
			a.colorBar(box, barX, row, barW, float64(clampInt(task.Percent, 0, 100))/100, taskProgressTone(task))
		}
		if barX+barW+1 < box.w {
			box.TextClip(barX+barW+1, row, box.w-(barX+barW+1), a.th.MutedStyle(), tail)
		}
		box.AddHit(0, row, box.w, 1, "open.creative", "")
		used++
	}
	return used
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

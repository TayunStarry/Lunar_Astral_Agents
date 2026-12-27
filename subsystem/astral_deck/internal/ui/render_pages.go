package ui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"LunarSubsystem/AstralDeck/internal/contract"
)

func fillRect(c Canvas, x, y, w, h int, style tcell.Style) {
	for yy := 0; yy < h; yy++ {
		for xx := 0; xx < w; xx++ {
			c.SetRune(x+xx, y+yy, ' ', style)
		}
	}
}

func windowStart(sel, total, capacity int) int {
	if capacity <= 0 || total <= capacity {
		return 0
	}
	if sel < 0 {
		sel = 0
	}
	if sel >= total {
		sel = total - 1
	}
	start := sel - capacity/2
	if start+capacity > total {
		start = total - capacity
	}
	if start < 0 {
		start = 0
	}
	return start
}

func toneIf(focused bool) string {
	if focused {
		return "focus"
	}
	return ""
}

type kpiItem struct {
	Label string
	Value string
	Tone  string
}

func (a *App) drawKPIs(c Canvas, y int, items []kpiItem, cols int) int {
	if cols <= 0 || len(items) == 0 {
		return 0
	}
	rows := (len(items) + cols - 1) / cols
	cellW := c.w / cols
	if cellW < 8 {
		cols = maxInt(1, c.w/8)
		rows = (len(items) + cols - 1) / cols
		cellW = c.w / cols
	}
	for i, it := range items {
		row := i / cols
		col := i % cols
		yy := y + row*2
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
		fillRect(c, x, yy, cardW, 1, a.th.RaisedStyle())
		if yy+1 < c.h {
			fillRect(c, x, yy+1, cardW, 1, a.th.RaisedStyle())
		}
		toneStyle := a.th.Tone(it.Tone)
		if it.Tone == "base" || it.Tone == "" {
			toneStyle = a.th.FocusStyle()
		}
		// 左侧色条强调指标分组与状态。
		bar := a.th.Glyph("▎", "|")
		c.Text(x, yy, toneStyle, bar)
		if yy+1 < c.h {
			c.Text(x, yy+1, toneStyle, bar)
		}
		c.TextClip(x+2, yy, cardW-3, a.th.MutedStyle(), it.Label)
		if yy+1 < c.h {
			c.TextClip(x+2, yy+1, cardW-3, toneStyle, it.Value)
		}
	}
	return minInt(rows*2, maxInt(0, c.h-y))
}

// drawPureServerModeStrip 在总览页 KPI 下方显示运行模式与可视化开关，返回占用高度。
// 整条区域可点击切换；完整模式 / 纯服务器模式用高亮段与开关圆点区分。
func (a *App) drawPureServerModeStrip(c Canvas) int {
	if c.h < 2 || c.w < 28 {
		return 0
	}
	fillRect(c, 0, 0, c.w, 2, a.th.RaisedStyle())
	pure := a.snap.PureServerMode
	c.TextClip(1, 0, 10, a.th.MutedStyle(), "运行模式")
	dotOn := a.th.Glyph("●", "*")
	dotOff := a.th.Glyph("○", "o")
	fullLabel := "完整模式"
	pureLabel := "纯服务器模式"
	fullSeg, pureSeg := dotOff+" "+fullLabel, dotOff+" "+pureLabel
	activeStyle := a.th.Tone("live")
	activeSeg := dotOn + " " + fullLabel
	if pure {
		activeStyle = a.th.Tone("warn")
		activeSeg = dotOn + " " + pureLabel
		pureSeg = activeSeg
	} else {
		fullSeg = activeSeg
	}
	if c.w >= 62 {
		x := 11
		fullStyle, pureStyle := a.th.MutedStyle(), a.th.MutedStyle()
		if pure {
			pureStyle = activeStyle
		} else {
			fullStyle = activeStyle
		}
		c.Text(x, 0, fullStyle, fullSeg)
		x += runewidth.StringWidth(fullSeg) + 3
		if x < c.w-2 {
			c.TextClip(x, 0, c.w-x-1, pureStyle, pureSeg)
		}
	} else {
		c.TextClip(11, 0, c.w-12, activeStyle, activeSeg)
	}
	if c.w >= 82 {
		c.TextClip(c.w-17, 0, 16, a.th.MutedStyle(), "m / 点击切换")
	}
	desc := "完整模式：人格思维 Tick、前端与桌宠正常运行 · 按 m 或点击切换到纯服务器模式"
	if pure {
		desc = "纯服务器模式：已暂停人格 Tick / 前端与桌宠 / 人格消息交互，仅保留模型、任务与资源库"
	}
	c.TextClip(1, 1, c.w-2, a.th.MutedStyle(), desc)
	c.AddHit(0, 0, c.w, 2, "server.mode.toggle", "")
	return 2
}

func (a *App) drawOverview(c Canvas) {
	c.Fill(a.th.Base())
	m := a.snap.Metrics
	online := a.snap.Health.Online
	serviceVal := "在线"
	serviceTone := "live"
	if !online {
		serviceVal = "离线"
		serviceTone = "error"
	}
	serviceVal += " " + a.uptimeLabel()
	activeRuns, queuedRuns := 0, 0
	for _, r := range a.snap.Runs {
		switch r.Status {
		case "running", "waiting":
			activeRuns++
		case "queued":
			queuedRuns++
		}
	}
	kpis := []kpiItem{
		{"服务", serviceVal, serviceTone},
		{"运行", fmt.Sprintf("%d / 队列 %d", activeRuns, queuedRuns), toneFromCount(activeRuns, "live", "muted")},
		{"近15m错误", fmt.Sprintf("%d", m.WindowErrors), toneFromCount(m.WindowErrors, "error", "ok")},
		{"P95", fmt.Sprintf("%.1fs", m.P95Ms/1000), p95Tone(m.P95Ms)},
		{"VRAM", fmt.Sprintf("%.1f/%.0fG", float64(m.GPUUsedMiB)/1024, float64(m.GPUTotalMiB)/1024), ratioTone(a.gpuRatio(), .85)},
		{"KV命中", percentStr(m.KVHitRate), ratioInvTone(m.KVHitRate, .6)},
	}
	cols := 6
	if c.w < 118 {
		cols = 3
	}
	if c.w < 72 {
		cols = 2
	}
	if c.w < 36 {
		cols = 1
	}
	used := a.drawKPIs(c, 0, kpis, cols)
	rem := c.h - used
	if rem >= 11 && c.w >= 40 {
		if h := a.drawPureServerModeStrip(c.Sub(0, used, c.w, 2)); h > 0 {
			used += h
			rem -= h
		}
	}
	inferH := 4
	if rem < 9 {
		inferH = 0
	}
	contentH := rem - inferH
	if contentH < 3 {
		contentH = rem
		inferH = 0
	}
	if c.w >= 96 {
		leftW := int(float64(c.w) * 0.52)
		left := c.Sub(0, used, leftW, contentH)
		right := c.Sub(leftW+1, used, c.w-leftW-1, contentH)
		a.drawAttention(left)
		a.drawActivity(right)
	} else {
		attH := clampInt(len(a.attentionItems())+2, 3, 5)
		if attH > contentH-3 {
			attH = maxInt(3, contentH-3)
		}
		a.drawAttention(c.Sub(0, used, c.w, attH))
		if contentH-attH > 0 {
			a.drawActivity(c.Sub(0, used+attH, c.w, contentH-attH))
		}
	}
	if inferH > 0 {
		a.drawInferenceSummary(c.Sub(0, c.h-inferH, c.w, inferH))
	}
}

func toneFromCount(n int, whenPositive, whenZero string) string {
	if n > 0 {
		return whenPositive
	}
	return whenZero
}

func p95Tone(ms float64) string {
	if ms >= 8000 {
		return "error"
	}
	if ms >= 3500 {
		return "warn"
	}
	return "ok"
}

func ratioTone(r, limit float64) string {
	if r >= limit {
		return "warn"
	}
	return "ok"
}

func ratioInvTone(r, floor float64) string {
	if r >= floor {
		return "ok"
	}
	return "warn"
}

func (a *App) drawAttention(area Canvas) {
	items := a.attentionItems()
	box := area.Box(0, 0, area.w, area.h, fmt.Sprintf("需要关注 (%d)", len(items)), "focus")
	if box.h <= 0 || box.w <= 0 {
		return
	}
	if len(items) == 0 {
		box.TextClip(0, 0, box.w, a.th.MutedStyle(), "当前没有需要处理的事项")
		box.TextClip(0, 1, box.w, a.th.MutedStyle(), "运行、模型、KV 均处于正常区间")
		return
	}
	sel := clampInt(a.overviewSel, 0, len(items)-1)
	start := windowStart(sel, len(items), box.h)
	for row := 0; row < box.h; row++ {
		idx := start + row
		if idx >= len(items) {
			break
		}
		it := items[idx]
		selected := idx == sel
		fillRect(box, 0, row, box.w, 1, a.th.Base())
		if selected {
			fillRect(box, 0, row, box.w, 1, a.th.SelectedStyle())
		}
		glyph := a.th.Glyph("!", "!")
		if it.Tone == "error" {
			glyph = a.th.Glyph("×", "x")
		}
		gs := a.th.Tone(it.Tone)
		ts := a.th.Base()
		if selected {
			gs, ts = a.th.SelectedStyle(), a.th.SelectedStyle()
		}
		box.Text(0, row, gs, glyph)
		box.TextClip(2, row, box.w-2, ts, it.Text)
		box.AddHit(0, row, box.w, 1, "page.row.attention", strconv.Itoa(idx))
	}
}

func (a *App) drawActivity(area Canvas) {
	var runs []contract.Run
	for _, r := range a.snap.Runs {
		if r.Status == "running" || r.Status == "waiting" || r.Status == "queued" {
			runs = append(runs, r)
		}
	}
	tasks := a.activeCreativeTasks()
	box := area.Box(0, 0, area.w, area.h, "当前活动", "")
	if box.h <= 0 || box.w <= 0 {
		return
	}
	if len(runs) == 0 && len(tasks) == 0 {
		box.TextClip(0, 0, box.w, a.th.MutedStyle(), "暂无进行中的创作或活动运行")
		if box.h > 1 {
			box.TextClip(0, 1, box.w, a.th.MutedStyle(), "按 8 查看创作任务 · 按 2 查看最近运行")
		}
		return
	}

	// 当前活动区域按「创作进度 → 运行任务」两层组织：
	// 创作进度是当前活动的一部分，不再作为独立横条插在 KPI 与主内容区之间。
	y := 0
	if len(tasks) > 0 {
		maxTaskRows := minInt(2, maxInt(0, box.h-1))
		if len(runs) > 0 && box.h >= 5 {
			// 优先给运行任务保留子标题与至少一条两行式活动记录。
			maxTaskRows = clampInt(box.h-1-3, 1, 2)
		}
		y += a.drawCreativeProgressInBox(box, y, tasks, maxTaskRows)
		if len(runs) == 0 && y < box.h {
			box.TextClip(0, y, box.w, a.th.MutedStyle(), "暂无活动运行 · 按 2 查看最近运行")
			return
		}
		if len(runs) > 0 && y+3 <= box.h {
			box.TextClip(0, y, box.w, a.th.MutedStyle(), fmt.Sprintf("运行任务 · %d 项", len(runs)))
			y++
		}
	}

	for idx, r := range runs {
		row := y + idx*2
		if row+1 >= box.h {
			break
		}
		glyph := a.th.StatusGlyph(r.Status)
		box.Text(0, row, a.th.Tone(statusTone(r.Status)), glyph)
		line := fmt.Sprintf("#%s %s · %s  %d/%d  %s", r.ID, r.Agent, r.Title, r.CurrentStep, len(r.Steps), manualDuration(r.DurationMs))
		if r.Status == "queued" {
			line = fmt.Sprintf("#%s %s · %s  排队: %s", r.ID, r.Agent, r.Title, r.QueueReason)
		}
		box.TextClip(2, row, box.w-2, a.th.Base(), line)
		detail := ""
		if r.Status == "queued" {
			detail = "  " + fallback(r.QueueReason, "等待槽位") + " · 槽位释放后自动开始"
		} else {
			for i := range r.Steps {
				s := r.Steps[i]
				if s.Status == "running" || s.Status == "waiting" {
					detail = fmt.Sprintf("  第 %d 步 %s", s.Index, s.Name)
					if s.Summary != "" {
						detail += " · " + s.Summary
					}
					if s.Detail != "" && s.Detail != s.Summary {
						detail += " · " + s.Detail
					}
					if s.Status == "waiting" && s.WaitingOn != "" {
						detail += " · 等待 " + s.WaitingOn
					}
					break
				}
			}
		}
		if detail != "" {
			box.TextClip(2, row+1, box.w-2, a.th.MutedStyle(), detail)
		}
		box.AddHit(0, row, box.w, 2, "goto.run", r.ID)
	}
}

// overviewPrimaryModel 从模型列表中选择总览「资源与容量」应展示的主模型。
// 优先已装载的 GPU 推理模型，其次主推理模型（default_reasoning / llm / vlm），
// 不把 CPU 辅助模型（例如 cpu_align 的歌词对齐）当作资源摘要主角。
func overviewPrimaryModel(models []contract.ModelSlot) *contract.ModelSlot {
	var best *contract.ModelSlot
	bestScore := 0
	for i := range models {
		m := &models[i]
		slot := strings.ToLower(m.Slot)
		kind := strings.ToLower(m.Kind)
		if m.CPUOnly || strings.HasPrefix(slot, "cpu") {
			continue
		}
		score := 0
		if strings.HasPrefix(slot, "gpu") || m.VRAMMiB > 0 {
			score += 40
		}
		switch kind {
		case "llm", "vlm", "chat":
			score += 30
		}
		if strings.Contains(strings.ToLower(m.Model), "default_reasoning") {
			score += 50
		}
		switch m.State {
		case "loaded":
			score += 100
		case "loading", "unloading":
			score += 10
		}
		if m.ContextMax > 0 {
			score += 5
		}
		if score > bestScore {
			best = m
			bestScore = score
		}
	}
	return best
}

func (a *App) drawInferenceSummary(area Canvas) {
	primary := overviewPrimaryModel(a.snap.Models)
	title := "资源与容量"
	if primary == nil {
		title += " · 未发现推理模型"
	} else {
		state := "未装载"
		switch primary.State {
		case "loaded":
			state = "在位"
		case "loading", "unloading":
			state = "加载中"
		}
		title += " · 推理模型" + state
	}
	box := area.Box(0, 0, area.w, area.h, title, "")
	if box.h <= 0 || box.w <= 0 {
		return
	}
	kv := a.snap.KV
	parts := make([]string, 0, 2)
	if primary != nil && primary.ContextMax > 0 {
		maxText := shortTokens(primary.ContextMax)
		if primary.ContextUsed > 0 {
			parts = append(parts, fmt.Sprintf("上下文 %s / %s (%s)", shortTokens(primary.ContextUsed), maxText,
				percentStr(float64(primary.ContextUsed)/float64(primary.ContextMax))))
		} else {
			parts = append(parts, fmt.Sprintf("上下文 — / %s", maxText))
		}
	}
	parts = append(parts, fmt.Sprintf("KV 快照 %d 份 · RAM %s / %s · SSD %s / %s",
		kv.Entries+kv.DiskEntries, mibStr(kv.RAMUsedMiB), mibStr(kv.RAMTotalMiB), mibStr(kv.SSDUsedMiB), mibStr(kv.SSDTotalMiB)))
	box.TextClip(0, 0, box.w, a.th.Base(), strings.Join(parts, " · "))
	if box.h < 2 {
		return
	}
	prefix := "15m 吞吐 "
	pw := box.Text(0, 1, a.th.MutedStyle(), prefix)
	firstToken := "—"
	if a.snap.Metrics.TTFTMs > 0 {
		firstToken = fmt.Sprintf("%.2fs", a.snap.Metrics.TTFTMs/1000)
	}
	suffix := fmt.Sprintf("%.0f tok/s · 首字 %s · GPU %.1f/%.0fG", a.snap.Metrics.TokensPerSec, firstToken, float64(a.snap.Metrics.GPUUsedMiB)/1024, float64(a.snap.Metrics.GPUTotalMiB)/1024)
	sparkW := minInt(18, box.w-pw-34)
	if sparkW > 4 {
		a.drawSparkline(box, pw, 1, sparkW, a.snap.Metrics.Throughput, 0)
		box.TextClip(pw+sparkW+1, 1, box.w-pw-sparkW-1, a.th.Base(), " "+suffix)
	} else {
		box.TextClip(pw, 1, box.w-pw, a.th.Base(), suffix)
	}
}

// ---- Live page ----

func fallback(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

func shortTokens(n int) string {
	if n >= 1_000_000 {
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	}
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprintf("%d", n)
}

// ---- Inference page ----

func (a *App) drawInference(c Canvas) {
	c.Fill(a.th.Base())
	m := a.snap.Metrics
	firstToken := "—"
	firstTokenTone := "muted"
	if m.TTFTMs > 0 {
		firstToken = fmt.Sprintf("%.0fms", m.TTFTMs)
		firstTokenTone = p95Tone(m.TTFTMs * 2.5)
	}
	items := []kpiItem{
		{"GPU", fmt.Sprintf("%.1f/%.0fG", float64(m.GPUUsedMiB)/1024, float64(m.GPUTotalMiB)/1024), ratioTone(a.gpuRatio(), .85)},
		{"tok/s", fmt.Sprintf("%.1f", m.TokensPerSec), "live"},
		{"首字", firstToken, firstTokenTone},
		{"CPU", fmt.Sprintf("%.0f%%", m.CPUPercent), "base"},
		{"KV命中", percentStr(m.KVHitRate), ratioInvTone(m.KVHitRate, .6)},
		{"RAM", fmt.Sprintf("%.1f/%.1fG", float64(m.RAMUsedMiB)/1024, float64(m.RAMTotalMiB)/1024), "base"},
	}
	cols := 6
	if c.w < 110 {
		cols = 3
	}
	used := a.drawKPIs(c, 0, items, cols)
	y := used
	h := c.h - y
	if h < 4 {
		return
	}
	if c.w >= 104 {
		leftW := int(float64(c.w) * 0.56)
		a.drawModelTable(c.Sub(0, y, leftW, h))
		right := c.Sub(leftW+1, y, c.w-leftW-1, h)
		kvH := 6
		if h < 16 {
			kvH = maxInt(5, h/2)
		}
		a.drawKVBox(right.Sub(0, 0, right.w, kvH))
		if h-kvH-1 >= 3 {
			a.drawChangesBox(right.Sub(0, kvH+1, right.w, h-kvH-1))
		}
	} else {
		models := a.filteredModels()
		modelH := clampInt(len(models)+3, 5, h-7)
		if modelH < 4 {
			modelH = h
		}
		a.drawModelTable(c.Sub(0, y, c.w, modelH))
		rest := h - modelH
		if rest > 0 {
			kvH := minInt(6, maxInt(5, rest-3))
			if kvH > rest {
				kvH = rest
			}
			a.drawKVBox(c.Sub(0, y+modelH, c.w, kvH))
			if rest-kvH >= 3 {
				a.drawChangesBox(c.Sub(0, y+modelH+kvH, c.w, rest-kvH))
			}
		}
	}
}

func (a *App) drawModelTable(area Canvas) {
	models := a.filteredModels()
	box := area.Box(0, 0, area.w, area.h, fmt.Sprintf("模型槽位 (%d)", len(models)), "focus")
	if box.w <= 0 || box.h <= 0 {
		return
	}
	if box.h < 2 {
		return
	}
	slotW := runewidth.StringWidth("槽位")
	for _, m := range models {
		if w := runewidth.StringWidth(m.Slot); w > slotW {
			slotW = w
		}
	}
	if slotW > 22 {
		slotW = 22
	}
	maxNameW := 12
	for _, m := range models {
		w := runewidth.StringWidth(m.Model)
		if w > maxNameW {
			maxNameW = w
		}
	}
	if maxNameW > 18 {
		maxNameW = 18
	}
	// 列宽预算：状态点后依次是 槽位（可让位）、模型名、VRAM、上下文、吞吐。
	// 默认终端宽度下必须让上下文与吞吐都可见；槽位放不下时优先让位给模型名与指标。
	metricsNeed := 1 + 8 + 1 + 11 + 1 + 8 // 间隙 + VRAM + 间隙 + 上下文 + 间隙 + 吞吐
	showSlot := box.w >= (2+slotW+2)+metricsNeed+maxNameW
	modelX := 2
	if showSlot {
		modelX = 2 + slotW + 2
	}
	remain := box.w - modelX - 9 // 扣掉模型名末间隙与 VRAM
	showCtx := remain >= maxNameW+1+11
	if showCtx {
		remain -= 1 + 11
	}
	showTput := remain >= maxNameW+1+8
	xTput, xCtx, xVram := 0, 0, 0
	right := box.w
	if showTput {
		xTput = right - 8
		right = xTput - 1
	}
	if showCtx {
		xCtx = right - 11
		right = xCtx - 1
	}
	xVram = right - 8
	right = xVram - 1
	modelW := right - modelX - 1
	headerStyle := a.th.MutedStyle()
	box.Text(0, 0, headerStyle, a.th.Glyph(" ", " "))
	if showSlot {
		box.TextClip(2, 0, slotW, headerStyle, "槽位")
	}
	if modelW > 2 {
		box.TextClip(modelX, 0, modelW, headerStyle, "模型")
	}
	box.TextClip(xVram, 0, 8, headerStyle, "VRAM")
	if showCtx {
		box.TextClip(xCtx, 0, 11, headerStyle, "上下文")
	}
	if showTput {
		box.TextClip(xTput, 0, 8, headerStyle, "吞吐")
	}
	if len(models) == 0 {
		box.TextClip(0, 1, box.w, a.th.MutedStyle(), "没有匹配的模型槽位")
		return
	}
	sel := clampInt(a.modelSel, 0, len(models)-1)
	capH := box.h - 1
	start := windowStart(sel, len(models), capH)
	for i := start; i < len(models) && i-start < capH; i++ {
		y := 1 + (i - start)
		m := models[i]
		selected := i == sel
		base := a.th.Base()
		gs := a.th.Tone(statusTone(m.State))
		muted := a.th.MutedStyle()
		if selected {
			fillRect(box, 0, y, box.w, 1, a.th.SelectedStyle())
			base, gs, muted = a.th.SelectedStyle(), a.th.SelectedStyle(), a.th.SelectedStyle()
		}
		box.Text(0, y, gs, a.th.StatusGlyph(m.State))
		if showSlot {
			box.TextClip(2, y, slotW, muted, m.Slot)
		}
		if modelW > 2 {
			style := base
			if !selected {
				style = a.th.FocusStyle()
			}
			box.TextClip(modelX, y, modelW, style, m.Model)
		}
		box.RightAlign(xVram, y, 8, base, fmt.Sprintf("%dM", m.VRAMMiB))
		if showCtx {
			ctx := "—"
			if m.ContextMax > 0 {
				if m.ContextUsed > 0 {
					ctx = shortTokens(m.ContextUsed) + "/" + shortTokens(m.ContextMax)
				} else {
					ctx = "—/" + shortTokens(m.ContextMax)
				}
			}
			box.TextClip(xCtx, y, 11, base, ctx)
		}
		if showTput {
			tput := "—"
			if m.TokensPerSec > 0 {
				tput = fmt.Sprintf("%.1f/s", m.TokensPerSec)
			}
			box.RightAlign(xTput, y, 8, base, tput)
		}
		box.AddHit(0, y, box.w, 1, "page.row.models", strconv.Itoa(i))
	}
}

func (a *App) drawKVBox(area Canvas) {
	kv := a.snap.KV
	box := area.Box(0, 0, area.w, area.h, "KV 容量", "")
	if box.w <= 0 || box.h <= 0 {
		return
	}
	drawBarLine := func(y int, label string, used, total, snapshots int) {
		if y >= box.h {
			return
		}
		ratio := 0.0
		if total > 0 {
			ratio = float64(used) / float64(total)
		}
		lw := box.Text(0, y, a.th.MutedStyle(), label)
		suffix := fmt.Sprintf(" %s / %s · %d 份", mibStr(used), mibStr(total), snapshots)
		sw := runewidth.StringWidth(suffix)
		barW := clampInt(box.w-lw-sw-2, 4, 20)
		if barW >= 4 {
			a.colorBar(box, lw, y, barW, ratio, ratioTone(ratio, .85))
			box.TextClip(lw+barW, y, box.w-lw-barW, a.th.Base(), suffix)
		} else {
			box.TextClip(lw, y, box.w-lw, a.th.Base(), suffix)
		}
	}
	drawBarLine(0, "RAM ", kv.RAMUsedMiB, kv.RAMTotalMiB, kv.Entries)
	drawBarLine(1, "SSD ", kv.SSDUsedMiB, kv.SSDTotalMiB, kv.DiskEntries)
	if box.h > 2 {
		counterLine := fmt.Sprintf("命中 %d · 保存 %d · 恢复 %d · 跳过 %d · 驱逐 %d",
			kv.LiveHits, kv.Saved, kv.Restored, kv.Skipped, kv.Evicted)
		box.TextClip(0, 2, box.w, a.th.FocusStyle(), counterLine)
	}
	if box.h > 3 {
		box.TextClip(0, 3, box.w, a.th.MutedStyle(), fmt.Sprintf("读取 %d/m · 写入 %d/m", kv.ReadPerMin, kv.WritePerMin))
	}
}

func (a *App) drawChangesBox(area Canvas) {
	changes := a.snap.Changes
	box := area.Box(0, 0, area.w, area.h, fmt.Sprintf("最近变更 (%d)", len(changes)), "")
	if box.w <= 0 || box.h <= 0 {
		return
	}
	if len(changes) == 0 {
		box.TextClip(0, 0, box.w, a.th.MutedStyle(), "暂无变更记录")
		return
	}
	for row := 0; row < box.h; row++ {
		idx := len(changes) - 1 - row
		if idx < 0 {
			break
		}
		ch := changes[idx]
		tone := "muted"
		switch ch.Tone {
		case "ok":
			tone = "ok"
		case "warn":
			tone = "warn"
		case "error":
			tone = "error"
		case "info":
			tone = "info"
		}
		glyph := a.th.Glyph("·", ".")
		switch tone {
		case "error":
			glyph = a.th.Glyph("×", "x")
		case "warn":
			glyph = a.th.Glyph("!", "!")
		case "ok":
			glyph = a.th.Glyph("✓", "+")
		}
		ts := timeValue(a.now(), ch.Time, a.showTimeAbs)
		box.TextClip(0, row, box.w, a.th.MutedStyle(), ts)
		box.TextClip(9, row, box.w-9, a.th.Tone(tone), glyph+" "+ch.Text)
	}
}

// ---- Agents page ----

func agentKindLabel(kind string) string {
	switch kind {
	case "persona":
		return "人格"
	case "tool":
		return "工具"
	case "background":
		return "后台"
	default:
		return kind
	}
}

// ---- Logs page ----

func (a *App) drawLogs(c Canvas) {
	c.Fill(a.th.Base())
	all, important, errs := a.logViewCounts()
	tabs := []string{fmt.Sprintf("全部 %d", all), fmt.Sprintf("关注 %d", important), fmt.Sprintf("错误 %d", errs)}
	x := 0
	for i, lb := range tabs {
		label := " " + lb + " "
		st := a.th.Base()
		if i == a.logView {
			st = a.th.SelectedStyle()
		}
		lw := runewidth.StringWidth(label)
		c.Text(x, 0, st, label)
		c.AddHit(x, 0, lw, 1, "log.view", strconv.Itoa(i))
		x += lw + 1
	}
	followText := a.th.Glyph("●", "*") + " 跟随最新"
	followTone := "live"
	if !a.followLogs {
		followText = a.th.Glyph("‖", "||") + " 已暂停跟随"
		followTone = "warn"
	}
	if a.connMode == ConnPaused {
		followText = a.th.Glyph("‖", "||") + " 全局已暂停"
		followTone = "warn"
	}
	c.RightAlign(0, 0, c.w, a.th.Tone(followTone), followText)

	if c.h > 1 {
		a.drawLogHistogram(c.Sub(0, 1, c.w, 1))
	}
	if c.h >= 9 {
		left, right := a.logCleanupHint()
		lw := c.Text(0, 2, a.th.MutedStyle(), left)
		rw := runewidth.StringWidth(right)
		if c.w-lw-2 >= rw {
			rx := c.w - rw
			c.Text(rx, 2, a.th.Tone("warn"), right)
			c.AddHit(rx, 2, rw, 1, "footer", "logs.clear")
		} else if lw+1 < c.w {
			c.TextClip(lw+1, 2, c.w-lw-1, a.th.Tone("warn"), right)
			c.AddHit(lw+1, 2, c.w-lw-1, 1, "footer", "logs.clear")
		}
	}
	listTop := 3
	if c.h < 9 {
		listTop = 2
	}
	listH := c.h - listTop - 1
	if listH < 2 {
		listH = c.h - listTop
	}
	title := fmt.Sprintf("速览 · %s · 已加载 %d / 总 %d%s", a.logScopeText(), len(a.logRes.Items), a.logRes.Total, a.logStorageLabel())
	box := c.Box(0, listTop, c.w, listH, title, "focus")
	if box.w > 0 && box.h > 0 {
		a.drawLogList(box)
	}
	// selected fields strip at the bottom
	if c.h >= 1 {
		stripY := c.h - 1
		prefix := "选中 "
		pw := c.Text(0, stripY, a.th.MutedStyle(), prefix)
		text := "—"
		if ev, ok := a.selectedLog(); ok {
			run := "—"
			if ev.RunID != "" {
				run = "#" + ev.RunID
			}
			text = fmt.Sprintf("code=%s run=%s step=%s agent=%s model=%s duration=%dms outcome=%s", fallback(ev.Code, "—"), run, fallback(ev.StepID, "—"), fallback(ev.AgentID, "—"), fallback(ev.ModelID, "—"), ev.DurationMs, fallback(ev.Outcome, "—"))
		}
		c.TextClip(pw, stripY, c.w-pw, a.th.Base(), text)
	}
}

// logCleanupHint 返回日志页常驻的自动清理策略与一键清空入口文案。
func (a *App) logCleanupHint() (string, string) {
	st := a.snap.LogStorage
	if st == nil || st.Persistence != "disk" {
		return "自动清理：仅内存日志（未启用落盘）", "[c] 一键清空历史日志"
	}
	var parts []string
	if st.RetentionDays > 0 {
		parts = append(parts, fmt.Sprintf("保留 %d 天", st.RetentionDays))
	} else {
		parts = append(parts, "按天清理关闭")
	}
	if st.MaxBytes > 0 {
		maxMiB := int((st.MaxBytes + 1<<20 - 1) >> 20)
		parts = append(parts, "上限 "+mibStr(maxMiB))
	} else {
		parts = append(parts, "大小上限关闭")
	}
	parts = append(parts, fmt.Sprintf("当前 %d 段/%.1fKB", st.Segments, float64(st.Bytes)/1024))
	if st.DroppedSegments > 0 || st.DroppedEvents > 0 {
		parts = append(parts, fmt.Sprintf("已自动清理 %d 段/%d 条", st.DroppedSegments, st.DroppedEvents))
	}
	left := "自动清理：" + strings.Join(parts, " · ")
	if st.LastError != "" {
		left += " · 落盘异常"
	}
	return left, "[c] 一键清空历史日志"
}

func (a *App) logStorageLabel() string {
	st := a.snap.LogStorage
	if st == nil {
		return ""
	}
	if st.Persistence != "disk" {
		return " · 仅内存"
	}
	label := fmt.Sprintf(" · 落盘 %d 段/%.1fKB", st.Segments, float64(st.Bytes)/1024)
	if st.DroppedSegments > 0 || st.DroppedEvents > 0 {
		label += fmt.Sprintf(" · 已清理 %d 段", st.DroppedSegments)
	}
	if st.CorruptLines > 0 {
		label += fmt.Sprintf(" · 损坏 %d 行", st.CorruptLines)
	}
	if st.LastError != "" {
		label += " · 落盘异常"
	}
	return label
}

func (a *App) drawLogHistogram(c Canvas) {
	label := "近 15 分钟"
	lw := c.Text(0, 0, a.th.MutedStyle(), label)
	chartX := lw + 1
	chartW := c.w - chartX - 1
	buckets := a.logRes.Buckets
	if chartW <= 0 || len(buckets) == 0 {
		return
	}
	maxTotal := 0
	any := false
	for _, b := range buckets {
		if b.Total > maxTotal {
			maxTotal = b.Total
		}
		if b.Total > 0 {
			any = true
		}
	}
	if !any {
		c.TextClip(chartX, 0, c.w-chartX, a.th.MutedStyle(), "暂无日志")
		return
	}
	levels := []rune("▁▂▃▄▅▆▇█")
	if a.th.ASCII {
		levels = []rune("_.-~=+*#")
	}
	bucketW := chartW / len(buckets)
	if bucketW < 1 {
		bucketW = 1
	}
	// Keep the newest buckets visible if the terminal is too narrow for all 24.
	start := 0
	if len(buckets)*bucketW > chartW {
		start = len(buckets) - chartW/bucketW
		if start < 0 {
			start = 0
		}
	}
	for i := start; i < len(buckets); i++ {
		b := buckets[i]
		x := chartX + (i-start)*bucketW
		if x >= c.w-1 {
			break
		}
		if b.Total <= 0 {
			continue
		}
		idx := 0
		if maxTotal > 0 {
			idx = int(float64(b.Total) / float64(maxTotal) * float64(len(levels)-1))
		}
		idx = clampInt(idx, 0, len(levels)-1)
		tone := "live"
		if b.Error > 0 {
			tone = "error"
		} else if b.Warn > 0 {
			tone = "warn"
		} else if b.Important > 0 {
			tone = "info"
		}
		c.SetRune(x, 0, levels[idx], a.th.Tone(tone))
	}
}

func (a *App) drawLogList(box Canvas) {
	if box.h < 2 {
		if len(a.logRes.Items) == 0 {
			box.TextClip(0, 0, box.w, a.th.MutedStyle(), "没有匹配的日志")
		}
		return
	}
	timeW := 8
	glyphW := 2
	levelW := 0
	if box.w >= 88 {
		levelW = 5
	}
	compW := clampInt(int(float64(box.w)*0.22), 10, 20)
	timeX := glyphW
	levelX := timeX + timeW
	compX := timeX + timeW + 1
	if levelW > 0 {
		levelX = timeX + timeW + 1
		compX = levelX + levelW + 1
	}
	msgX := compX + compW + 1
	msgW := box.w - msgX
	if msgW < 10 {
		compW = clampInt(box.w/5, 8, 14)
		msgX = compX + compW + 1
		msgW = box.w - msgX
	}
	hs := a.th.MutedStyle()
	box.TextClip(timeX, 0, timeW, hs, "时间")
	if levelW > 0 {
		box.TextClip(levelX, 0, levelW, hs, "级别")
	}
	box.TextClip(compX, 0, compW, hs, "组件")
	if msgW > 0 {
		box.TextClip(msgX, 0, msgW, hs, "消息")
	}
	groups := a.logGroups()
	if len(groups) == 0 {
		box.TextClip(0, 1, box.w, a.th.MutedStyle(), "没有匹配的日志 · Backspace 清除范围")
		return
	}
	selG := a.selectedLogGroupIndex(groups)
	capH := box.h - 1
	start := windowStart(selG, len(groups), maxInt(1, capH))
	for row := 0; row < capH; row++ {
		gi := start + row
		if gi >= len(groups) {
			break
		}
		g := groups[gi]
		y := 1 + row
		ev := g.Ev
		selected := gi == selG
		base := a.th.Base()
		muted := a.th.MutedStyle()
		if selected {
			fillRect(box, 0, y, box.w, 1, a.th.SelectedStyle())
			base, muted = a.th.SelectedStyle(), a.th.SelectedStyle()
		}
		glyphStyle := a.th.Tone(a.th.LevelTone(ev.Level))
		if selected {
			glyphStyle = a.th.SelectedStyle()
		}
		box.Text(0, y, glyphStyle, a.th.LevelGlyph(ev.Level))
		box.TextClip(timeX, y, timeW, muted, timeValue(a.now(), ev.Timestamp, a.showTimeAbs))
		if levelW > 0 {
			box.TextClip(levelX, y, levelW, glyphStyle, ev.Level)
		}
		box.TextClip(compX, y, compW, muted, fallback(ev.Component, "—"))
		msg := ev.Message
		if g.Count > 1 {
			msg = fmt.Sprintf("[重复%s%d] %s", a.th.Glyph("×", "x"), g.Count, msg)
		}
		if ev.PayloadLines > 0 {
			msg += fmt.Sprintf("  ↵%d行", ev.PayloadLines)
		}
		if msgW > 0 {
			box.TextClip(msgX, y, msgW, base, msg)
		}
		box.AddHit(0, y, box.w, 1, "page.row.logs", strconv.Itoa(g.End))
	}
}

// ---- Config page ----

func (a *App) drawConfig(c Canvas) {
	c.Fill(a.th.Base())
	pending := a.pendingDraftCount()
	restartPending := a.pendingRestartCount()
	summary := "无待应用修改"
	tone := "muted"
	if pending > 0 {
		summary = fmt.Sprintf("待应用 %d 项 · 差异预览通过校验后需确认 · [a] 查看或应用", pending)
		tone = "warn"
	} else if restartPending > 0 {
		summary = fmt.Sprintf("有 %d 项变更需手动重启后生效（不会自动重启）", restartPending)
		tone = "warn"
	}
	c.TextClip(1, 0, c.w-2, a.th.Tone(tone), summary)

	groups := a.configGroups()
	leftW := clampInt(int(float64(c.w)*0.24), 20, 26)
	left := c.Sub(0, 1, leftW, c.h-1)
	right := c.Sub(leftW+1, 1, c.w-leftW-1, c.h-1)
	focusRight := a.focuses[PageConfig] == 1

	gbox := left.Box(0, 0, left.w, left.h, fmt.Sprintf("分类 (%d)", len(groups)), toneIf(!focusRight))
	if gbox.w > 0 && gbox.h > 0 {
		if len(groups) == 0 {
			gbox.TextClip(0, 0, gbox.w, a.th.MutedStyle(), "没有配置项")
		} else {
			sel := clampInt(a.configGroupSel, 0, len(groups)-1)
			start := windowStart(sel, len(groups), gbox.h)
			for row := 0; row < gbox.h; row++ {
				gi := start + row
				if gi >= len(groups) {
					break
				}
				g := groups[gi]
				selected := gi == sel
				count := 0
				for _, e := range a.snap.Config {
					if e.Group == g {
						count++
					}
				}
				st := a.th.Base()
				ms := a.th.MutedStyle()
				if selected {
					fillRect(gbox, 0, row, gbox.w, 1, a.th.SelectedStyle())
					st, ms = a.th.SelectedStyle(), a.th.SelectedStyle()
				}
				gbox.TextClip(0, row, gbox.w-4, st, g)
				gbox.RightAlign(0, row, gbox.w, ms, fmt.Sprintf("%d", count))
				gbox.AddHit(0, row, gbox.w, 1, "page.row.config.group", strconv.Itoa(gi))
			}
		}
	}

	entries := a.filteredConfigEntries()
	title := fmt.Sprintf("生效参数 (%d)", len(entries))
	if pending > 0 {
		title += fmt.Sprintf(" · 待应用 %d", pending)
	}
	ebox := right.Box(0, 0, right.w, right.h, title, toneIf(focusRight))
	if ebox.w <= 0 || ebox.h <= 0 {
		return
	}
	detailRows := 0
	tableEnd := ebox.h
	if ebox.h >= 13 {
		detailRows = 6
		tableEnd = ebox.h - detailRows
	} else if ebox.h >= 7 {
		detailRows = 3
		tableEnd = ebox.h - detailRows
	}
	if len(entries) == 0 {
		ebox.TextClip(0, 0, ebox.w, a.th.MutedStyle(), "没有匹配的参数 · / 修改筛选  Esc 清除")
	} else if tableEnd >= 2 {
		showSource := ebox.w >= 72
		effX := ebox.w - 8
		valW := clampInt(ebox.w/6, 10, 22)
		valX := effX - valW
		srcW := 0
		srcX := 0
		pathEnd := valX
		if showSource {
			srcW = 12
			if ebox.w >= 80 {
				srcW = 18
			}
			srcX = valX - 1 - srcW
			pathEnd = srcX
		}
		hs := a.th.MutedStyle()
		ebox.TextClip(0, 0, maxInt(1, pathEnd-1), hs, "参数")
		ebox.TextClip(valX, 0, valW, hs, "生效值")
		if showSource {
			ebox.TextClip(srcX, 0, srcW, hs, "来源")
		}
		ebox.TextClip(effX, 0, 8, hs, "生效")
		sel := clampInt(a.configSel, 0, len(entries)-1)
		capH := tableEnd - 1
		start := windowStart(sel, len(entries), capH)
		for i := start; i < len(entries) && i-start < capH; i++ {
			y := 1 + (i - start)
			e := entries[i]
			selected := i == sel && focusRight
			hasDraft := a.existsDraftForEntry(e)
			base := a.th.Base()
			ms := a.th.MutedStyle()
			if selected {
				fillRect(ebox, 0, y, ebox.w, 1, a.th.SelectedStyle())
				base, ms = a.th.SelectedStyle(), a.th.SelectedStyle()
			}
			path := e.Path
			if hasDraft {
				path = a.th.Glyph("●", "*") + " " + path
			}
			ebox.TextClip(0, y, maxInt(1, pathEnd-1), base, path)
			v := a.valueForEntry(e)
			valText := displayValue(e, v)
			valStyle := base
			if hasDraft && !selected {
				valStyle = a.th.Tone("warn")
			}
			ebox.TextClip(valX, y, valW, valStyle, valText)
			if showSource {
				src := shortSource(e.Source, srcW)
				if hasDraft {
					src = "草稿"
				}
				ebox.TextClip(srcX, y, srcW, ms, src)
			}
			effTone := "muted"
			switch e.Effect {
			case "restart":
				effTone = "warn"
			case "next":
				effTone = "info"
			}
			effStyle := a.th.Tone(effTone)
			if selected {
				effStyle = a.th.SelectedStyle()
			}
			ebox.TextClip(effX, y, 8, effStyle, effectLabel(e.Effect))
			ebox.AddHit(0, y, ebox.w, 1, "page.row.config.entry", strconv.Itoa(i))
		}
		if detailRows > 0 {
			sepY := tableEnd
			ebox.HLine(sepY, a.th.BorderStyle(), a.th.Glyph("─", "-"))
			if e, ok := a.selectedConfigEntry(); ok {
				var line2 string
				line2Style := a.th.MutedStyle()
				if v, has := a.configDrafts[e.Path]; has {
					line2 = fmt.Sprintf("草稿：%s → %s（待应用，Enter 继续编辑）", displayValue(e, e.Value), displayValue(e, v))
					line2Style = a.th.Tone("warn")
				} else {
					line2 = fmt.Sprintf("当前值 %s · 默认 %s · Enter 编辑", displayValue(e, e.Value), displayValue(e, e.Default))
				}
				if detailRows >= 6 {
					descLines := wrapText("说明 "+fallback(e.Description, "—"), ebox.w)
					for i := 0; i < 3 && i < len(descLines); i++ {
						ebox.TextClip(0, sepY+1+i, ebox.w, a.th.MutedStyle(), descLines[i])
					}
					meta := fmt.Sprintf("来源 %s · 生效 %s", fallback(e.Source, "—"), effectLabel(e.Effect))
					if e.Validation != "" {
						meta += " · 校验 " + e.Validation
					}
					ebox.TextClip(0, sepY+4, ebox.w, a.th.MutedStyle(), meta)
					ebox.TextClip(0, sepY+5, ebox.w, line2Style, line2)
				} else {
					line1 := fmt.Sprintf("说明 %s · 来源 %s · %s", fallback(e.Description, "—"), fallback(e.Source, "—"), effectLabel(e.Effect))
					if e.Validation != "" {
						line1 += " · 校验 " + e.Validation
					}
					ebox.TextClip(0, sepY+1, ebox.w, a.th.MutedStyle(), line1)
					ebox.TextClip(0, sepY+2, ebox.w, line2Style, line2)
				}
			}
		}
	}
}

func shortSource(source string, width int) string {
	s := strings.ReplaceAll(fallback(source, "—"), " · ", " ")
	if width <= 0 || runewidth.StringWidth(s) <= width {
		return s
	}
	if idx := strings.Index(s, " "); idx > 0 {
		return s[:idx]
	}
	return s
}

func displayValue(e contract.ConfigEntry, v any) string {
	if v == nil {
		return "—"
	}
	if e.Secret {
		s := contract.StringValue(v)
		if s == "" {
			return "未设置"
		}
		return "••••••"
	}
	s := contract.StringValue(v)
	if s == "" {
		return `""`
	}
	return strings.ReplaceAll(s, "\n", " ↵ ")
}

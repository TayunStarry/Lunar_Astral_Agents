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
	used := a.drawKPIs(c, 0, kpis, cols)
	rem := c.h - used
	if active := a.activeCreativeTasks(); len(active) > 0 && rem >= 10 && c.w >= 56 {
		rows := minInt(2, len(active))
		if h := a.drawCreativeStrip(c.Sub(0, used, c.w, rows+1), active, rows); h > 0 {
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
	box := area.Box(0, 0, area.w, area.h, "当前活动", "")
	if box.h <= 0 || box.w <= 0 {
		return
	}
	if len(runs) == 0 {
		box.TextClip(0, 0, box.w, a.th.MutedStyle(), "暂无活动运行，按 2 查看最近运行")
		return
	}
	for idx, r := range runs {
		row := idx * 2
		if row+1 >= box.h {
			break
		}
		fillRect(box, 0, row, box.w, 1, a.th.Base())
		fillRect(box, 0, row+1, box.w, 1, a.th.Base())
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

func (a *App) drawInferenceSummary(area Canvas) {
	box := area.Box(0, 0, area.w, area.h, "资源与容量", "")
	if box.h <= 0 || box.w <= 0 {
		return
	}
	var primary *contract.ModelSlot
	for i := range a.snap.Models {
		m := &a.snap.Models[i]
		if m.Slot == "primary" || primary == nil {
			primary = m
		}
		if m.Slot == "primary" {
			break
		}
	}
	modelText := "未装载模型"
	if primary != nil {
		modelText = fmt.Sprintf("%s %s · 上下文 %s / %s · KV 快照 %d · RAM %s / %s", primary.Slot, primary.Model, shortTokens(primary.ContextUsed), shortTokens(primary.ContextMax), a.snap.KV.Entries, mibStr(a.snap.KV.RAMUsedMiB), mibStr(a.snap.KV.RAMTotalMiB))
	}
	box.TextClip(0, 0, box.w, a.th.Base(), modelText)
	if box.h < 2 {
		return
	}
	prefix := "15m 吞吐 "
	pw := box.Text(0, 1, a.th.MutedStyle(), prefix)
	sparkW := minInt(18, box.w-pw-34)
	if sparkW > 4 {
		a.drawSparkline(box, pw, 1, sparkW, a.snap.Metrics.Throughput, 0)
		suffix := fmt.Sprintf(" %.0f tok/s · 首字 %.2fs · GPU %.1f/%.0fG", a.snap.Metrics.TokensPerSec, a.snap.Metrics.TTFTMs/1000, float64(a.snap.Metrics.GPUUsedMiB)/1024, float64(a.snap.Metrics.GPUTotalMiB)/1024)
		box.TextClip(pw+sparkW+1, 1, box.w-pw-sparkW-1, a.th.Base(), suffix)
	} else {
		suffix := fmt.Sprintf("%.0f tok/s · 首字 %.2fs · GPU %.1f/%.0fG", a.snap.Metrics.TokensPerSec, a.snap.Metrics.TTFTMs/1000, float64(a.snap.Metrics.GPUUsedMiB)/1024, float64(a.snap.Metrics.GPUTotalMiB)/1024)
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
	items := []kpiItem{
		{"GPU", fmt.Sprintf("%.1f/%.0fG", float64(m.GPUUsedMiB)/1024, float64(m.GPUTotalMiB)/1024), ratioTone(a.gpuRatio(), .85)},
		{"tok/s", fmt.Sprintf("%.1f", m.TokensPerSec), "live"},
		{"首字", fmt.Sprintf("%.0fms", m.TTFTMs), p95Tone(m.TTFTMs * 2.5)},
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
		kvH := 9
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
			kvH := minInt(6, rest)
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
	showSlot := box.w >= slotW+28
	showCtx := box.w >= 70 && (!showSlot || box.w >= slotW+50)
	showTput := box.w >= 92 && (!showSlot || box.w >= slotW+64)
	xTput, xCtx, xVram, xStatus := 0, 0, 0, 0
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
	xStatus = right - 8
	right = xStatus - 1
	modelX := 2
	if showSlot {
		modelX = 2 + slotW + 2
	}
	modelW := xStatus - modelX - 1
	headerStyle := a.th.MutedStyle()
	box.Text(0, 0, headerStyle, a.th.Glyph(" ", " "))
	if showSlot {
		box.TextClip(2, 0, slotW, headerStyle, "槽位")
	}
	if modelW > 2 {
		box.TextClip(modelX, 0, modelW, headerStyle, "模型")
	}
	box.TextClip(xStatus, 0, 8, headerStyle, "状态")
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
		name := m.Model
		if m.CPUOnly {
			name += " [CPU]"
		}
		if modelW > 2 {
			style := base
			if !selected {
				style = a.th.FocusStyle()
			}
			box.TextClip(modelX, y, modelW, style, name)
		}
		box.TextClip(xStatus, y, 8, a.th.Tone(statusTone(m.State)), statusLabel(m.State))
		box.RightAlign(xVram, y, 8, base, fmt.Sprintf("%dM", m.VRAMMiB))
		if showCtx {
			ctx := "—"
			if m.ContextMax > 0 {
				ctx = shortTokens(m.ContextUsed) + "/" + shortTokens(m.ContextMax)
			}
			box.TextClip(xCtx, y, 11, base, ctx)
		}
		if showTput {
			box.RightAlign(xTput, y, 8, base, fmt.Sprintf("%.0f/s", m.TokensPerSec))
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
	drawBarLine := func(y int, label string, used, total int) {
		if y >= box.h {
			return
		}
		ratio := 0.0
		if total > 0 {
			ratio = float64(used) / float64(total)
		}
		lw := box.Text(0, y, a.th.MutedStyle(), label)
		suffix := fmt.Sprintf(" %s / %s · %s", mibStr(used), mibStr(total), percentStr(ratio))
		sw := runewidth.StringWidth(suffix)
		barW := clampInt(box.w-lw-sw-2, 4, 20)
		if barW >= 4 {
			a.colorBar(box, lw, y, barW, ratio, ratioTone(ratio, .85))
			box.TextClip(lw+barW, y, box.w-lw-barW, a.th.Base(), suffix)
		} else {
			box.TextClip(lw, y, box.w-lw, a.th.Base(), suffix)
		}
	}
	drawBarLine(0, "RAM ", kv.RAMUsedMiB, kv.RAMTotalMiB)
	drawBarLine(1, "SSD ", kv.SSDUsedMiB, kv.SSDTotalMiB)
	hitParts := []string{
		fmt.Sprintf("命中 %s", percentStr(kv.HitRate)),
		fmt.Sprintf("条目 %d", kv.Entries),
	}
	if kv.DiskEntries > 0 {
		hitParts = append(hitParts, fmt.Sprintf("磁盘 %d", kv.DiskEntries))
	}
	hitParts = append(hitParts, fmt.Sprintf("读 %d/m", kv.ReadPerMin), fmt.Sprintf("写 %d/m", kv.WritePerMin))
	if box.h > 2 {
		box.TextClip(0, 2, box.w, a.th.FocusStyle(), strings.Join(hitParts, " · "))
	}
	if box.h > 3 {
		counterLine := fmt.Sprintf("驻留命中 %d · 保存 %d · 恢复 %d · 跳过 %d · 驱逐 %d",
			kv.LiveHits, kv.Saved, kv.Restored, kv.Skipped, kv.Evicted)
		box.TextClip(0, 3, box.w, a.th.MutedStyle(), counterLine)
	}
	if box.h > 4 {
		var owners []string
		for _, o := range kv.Owners {
			owners = append(owners, fmt.Sprintf("%s %d", o.Name, o.Count))
		}
		if len(owners) == 0 && len(kv.Models) > 0 {
			for _, m := range kv.Models {
				if m.Present || m.RAMEntries > 0 || m.DiskEntries > 0 {
					owners = append(owners, fmt.Sprintf("%s %d", m.Model, m.RAMEntries+m.DiskEntries))
				}
			}
		}
		ownerLine := "主体 " + fallback(strings.Join(owners, " · "), "—")
		box.TextClip(0, 4, box.w, a.th.MutedStyle(), ownerLine)
	}
	// 剩余空间按模型展示内存 / 磁盘水位。
	row := 5
	for _, m := range kv.Models {
		if row >= box.h {
			break
		}
		if !m.Present && m.RAMEntries == 0 && m.DiskEntries == 0 {
			continue
		}
		dot := a.th.StatusGlyph("loaded")
		if !m.Present {
			dot = a.th.StatusGlyph("idle")
		}
		box.Text(0, row, a.th.Tone(statusTone(map[bool]string{true: "loaded", false: "idle"}[m.Present])), dot)
		name := m.Model
		metric := fmt.Sprintf("RAM %d份/%s · SSD %d份/%s", m.RAMEntries, mibStr(m.RAMMiB), m.DiskEntries, mibStr(m.DiskMiB))
		mw := runewidth.StringWidth(metric)
		box.TextClip(2, row, maxInt(4, box.w-2-mw-1), a.th.Base(), name)
		if box.w > mw+4 {
			box.RightAlign(2, row, box.w-2, a.th.MutedStyle(), metric)
		}
		row++
	}
	if row < box.h && kv.PolicyNote != "" {
		box.TextClip(0, box.h-1, box.w, a.th.MutedStyle(), kv.PolicyNote)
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
		if tone == "error" {
			glyph = a.th.Glyph("×", "x")
		} else if tone == "warn" {
			glyph = a.th.Glyph("!", "!")
		} else if tone == "ok" {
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
			if e.Effect == "restart" {
				effTone = "warn"
			} else if e.Effect == "next" {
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

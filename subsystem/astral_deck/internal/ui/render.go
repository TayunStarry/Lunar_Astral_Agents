package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"
)

// render is a pure projection of App state onto a tcell screen.
func (a *App) render(s tcell.Screen) {
	w, h := s.Size()
	if w <= 0 || h <= 0 {
		return
	}
	a.hits = a.hits[:0]
	a.scrollTracks = make(map[string]scrollTrack)
	root := Canvas{s: s, x: 0, y: 0, w: w, h: h, th: &a.th, hits: &a.hits, bg: bgPtr(tcell.ColorDefault)}
	root.Fill(a.th.Base())
	if w < 36 || h < 8 {
		root.TextClip(1, 0, w-2, a.th.FocusStyle(), fmt.Sprintf("Astral Deck · 当前 %d×%d", w, h))
		root.TextClip(1, 1, w-2, a.th.MutedStyle(), "终端尺寸过小，最低 36×8；网络页建议至少 66×20")
		return
	}
	header := root.Sub(0, 0, w, 1)
	ctxBar := root.Sub(0, 1, w, 1)
	body := root.Sub(0, 2, w, h-3)
	footer := root.Sub(0, h-1, w, 1)

	a.drawHeader(header)
	a.drawContextBar(ctxBar)

	if !a.haveSnap && a.page != PageLogs {
		a.drawDisconnected(body)
	} else {
		switch a.page {
		case PageOverview:
			a.drawOverview(body)
		case PageExecution:
			a.drawExecution(body)
		case PageInference:
			a.drawInference(body)
		case PageLogs:
			a.drawLogs(body)
		case PageConfig:
			a.drawConfig(body)
		case PageNetwork:
			a.drawNetwork(body)
		case PageSecurity:
			a.drawSecurity(body)
		case PageCreative:
			a.drawCreative(body)
		}
	}
	if a.overlay.Kind != OverlayNone {
		a.drawOverlay(body)
	}
	a.drawFooter(footer)

	if text, tone, ok := a.activeToast(); ok {
		row := body.Sub(0, body.h-1, body.w, 1)
		st := a.th.SelectedStyle()
		if !a.th.NoColor {
			st = a.th.Tone(tone).Background(a.th.Surface)
		}
		row.Fill(st)
		prefix := " " + a.th.Glyph("!", "!") + " "
		row.TextClip(0, 0, row.w, st, prefix+text)
	}
	a.paintSelection(s)
}

func (a *App) drawHeader(c Canvas) {
	c.Fill(a.th.HeaderStyle())
	brand := " ASTRAL "
	if c.w >= 120 {
		brand = " ASTRAL DECK "
	}
	bx := c.Text(0, 0, a.th.TabActiveStyle(), brand)
	x := bx + 1
	_, _, errs := a.logViewCounts()
	for i := 0; i < PageCount; i++ {
		label := fmt.Sprintf("%d%s", i+1, pageShortNames[i])
		if i == PageLogs && errs > 0 {
			label = fmt.Sprintf("%d日志!%d", i+1, errs)
		}
		st := a.th.MutedStyle()
		if i == a.page {
			st = a.th.TabActiveStyle()
		}
		lw := runewidth.StringWidth(label)
		if x+lw > c.w-12 {
			break
		}
		c.Text(x, 0, st, label)
		c.AddHit(x, 0, lw, 1, "tab", strconv.Itoa(i))
		x += lw + 1
	}

	conn := a.connectionLabel()
	clock := a.currentTimeLabel()
	right := conn + "  " + clock
	rw := runewidth.StringWidth(right)
	if x+1+rw <= c.w-1 {
		c.Text(c.w-1-rw, 0, a.th.Tone(a.connectionTone()), conn)
		cx := c.w - 1 - runewidth.StringWidth(clock)
		c.TextClip(cx, 0, runewidth.StringWidth(clock), a.th.MutedStyle(), clock)
		return
	}
	// Drop the clock first on narrow terminals.
	if x+1+runewidth.StringWidth(conn) <= c.w-1 {
		c.Text(c.w-1-runewidth.StringWidth(conn), 0, a.th.Tone(a.connectionTone()), conn)
	}
}

func (a *App) breadcrumb() string {
	switch a.page {
	case PageOverview:
		return "总览 / 本机"
	case PageExecution:
		if t, ok := a.selectedTurn(); ok {
			if r, rok := a.selectedRun(); rok {
				return fmt.Sprintf("执行 / %s / Run #%s", t.Role, r.ID)
			}
			return fmt.Sprintf("执行 / %s / 轮次 %s", t.Role, fallback(t.ID, "—"))
		}
		return "执行 / 智能体轮次"
	case PageInference:
		if m, ok := a.selectedModel(); ok {
			return "资源 / " + m.Model
		}
		return "资源 / 模型槽位"
	case PageLogs:
		if !a.hasLogScope() {
			return "日志 / " + a.currentLogViewLabel()
		}
		return fmt.Sprintf("日志 / %s / %s", a.currentLogViewLabel(), a.logScopeText())
	case PageConfig:
		groups := a.configGroups()
		if len(groups) > 0 {
			return "配置 / " + groups[clampInt(a.configGroupSel, 0, len(groups)-1)]
		}
		return "配置"
	case PageNetwork:
		if a.snap.Network.Proxy.Running {
			return "网络 / HTTPS 共享 / 运行中"
		}
		return "网络 / HTTPS 共享"
	case PageSecurity:
		if a.security.Unlocked {
			return "安全 / 桌面操作 / 已解锁"
		}
		return "安全 / 桌面操作 / 已锁定"
	case PageCreative:
		if task, ok := a.selectedTask(); ok {
			return fmt.Sprintf("创作 / %s / %s", taskKindLabel(task.Kind), taskStatusLabel(task.Status))
		}
		return "创作 / 绘画 · 音乐 · 故事"
	default:
		return pageNames[clampInt(a.page, 0, PageCount-1)]
	}
}

func (a *App) drawContextBar(c Canvas) {
	c.Fill(a.th.HeaderStyle())
	crumb := a.breadcrumb()
	style := a.th.AccentStyle()
	if len(crumb) > 0 {
		c.Text(0, 0, a.th.MutedStyle(), "› ")
		style = a.th.FocusStyle()
	}
	cw := c.TextClip(2, 0, c.w-4, style, crumb)
	rightText := ""
	if a.haveSnap {
		if !a.lastUpdated.IsZero() {
			d := a.now().Sub(a.lastUpdated).Seconds()
			if d < 0 {
				d = 0
			}
			rightText = fmt.Sprintf("更新于 %.1fs 前", d)
		}
	} else {
		rightText = "等待数据"
	}
	if a.connErr != "" {
		rightText = "! " + a.connErr
	}
	rightStart := c.w - 1
	if rightText != "" {
		rw := runewidth.StringWidth(rightText)
		if cw+4+rw <= c.w-1 {
			rightStart = c.w - 1 - rw
			a.th.Tone("warn")
			c.TextClip(rightStart, 0, rw, a.th.MutedStyle(), rightText)
		}
	}
	x := 3 + cw
	if x >= rightStart-4 {
		return
	}
	type chip struct {
		text   string
		action string
		arg    string
	}
	var chips []chip
	if f := strings.TrimSpace(a.filters[a.page]); f != "" {
		chips = append(chips, chip{"筛选:" + f + " ×", "chip", "filter"})
	}
	if a.page == PageLogs {
		if a.hasLogScope() {
			chips = append(chips, chip{a.logScopeText() + " ×", "chip", "scope"})
		}
		if strings.TrimSpace(a.logsText) != "" {
			chips = append(chips, chip{"搜索:" + strings.TrimSpace(a.logsText) + " ×", "chip", "logsearch"})
		}
	}
	if a.pendingDraftCount() > 0 {
		chips = append(chips, chip{fmt.Sprintf("待应用 %d 项", a.pendingDraftCount()), "chip", "drafts"})
	}
	for _, ch := range chips {
		tw := runewidth.StringWidth(ch.text)
		if x+tw > rightStart-1 {
			break
		}
		st := a.th.Tone("info")
		c.Text(x, 0, st, ch.text)
		c.AddHit(x, 0, tw, 1, ch.action, ch.arg)
		x += tw + 2
	}
}

func (a *App) drawDisconnected(c Canvas) {
	c.Fill(a.th.Base())
	title := "正在连接运行契约 deck/v1…"
	tone := "muted"
	if a.connMode == ConnUnavailable && a.connErr != "" {
		title = "无法连接到运行服务"
		tone = "error"
	} else if a.connMode == ConnReconnecting {
		title = "连接中断，正在重连…"
		tone = "warn"
	}
	y := c.h/2 - 3
	if y < 0 {
		y = 0
	}
	w := minInt(c.w-6, 76)
	x := (c.w - w) / 2
	box := c.Box(x, y, w, 8, "Astral Deck", "focus")
	box.TextClip(0, 1, box.w, a.th.Tone(tone), title)
	if a.connErr != "" {
		lines := wrapText(a.connErr, box.w)
		for i := 0; i < len(lines) && i < 2; i++ {
			box.TextClip(0, 3+i, box.w, a.th.MutedStyle(), lines[i])
		}
	}
	box.TextClip(0, box.h-1, box.w, a.th.MutedStyle(), "r 重试  ·  ? 帮助  ·  q 退出")
}

// footerHint is one clickable action hint.
type footerHint struct {
	Key    string
	Label  string
	Action string
}

func (a *App) footerHints() []footerHint {
	if a.overlay.Kind != OverlayNone {
		switch a.overlay.Kind {
		case OverlayHelp, OverlayDetail, OverlayConfigDiff:
			if a.overlay.Kind == OverlayConfigDiff {
				return []footerHint{{"Enter", "确认并应用", "overlay.apply"}, {"Esc", "取消", "overlay.close"}, {"Up/Down", "滚动", "noop"}}
			}
			return []footerHint{{"Up/Down", "滚动", "noop"}, {"Esc", "关闭", "overlay.close"}}
		case OverlayFullLog:
			return []footerHint{{"Space", "关闭", "overlay.close"}, {"[ ]", "切换格式", "overlay.fulltab"}, {"v", "换行", "overlay.wrap"}, {"n/N", "上/下错误", "noop"}}
		case OverlayActions:
			return []footerHint{{"Enter", "执行", "overlay.action.enter"}, {"Esc", "关闭", "overlay.close"}, {"Up/Down", "选择", "noop"}}
		case OverlayConfirm:
			return []footerHint{{"Enter", "确认", "overlay.confirm"}, {"Esc", "取消", "overlay.close"}}
		case OverlayExportForm:
			return []footerHint{{"Enter", "开始/切换", "overlay.export.enter"}, {"Esc", "取消", "overlay.close"}, {"Up/Down", "选择", "noop"}, {"←/→", "修改", "noop"}}
		case OverlayExports:
			return []footerHint{{"c", "取消任务", "overlay.jobs.cancel"}, {"e", "新建导出", "overlay.jobs.new"}, {"Esc", "关闭", "overlay.close"}, {"Up/Down", "选择", "noop"}}
		}
	}
	switch a.page {
	case PageOverview:
		return []footerHint{{"Enter", "查看事项", "enter"}, {"w", "前端", "window.open"}, {"l", "日志", "open.logs"}, {"e", "导出", "open.export"}, {"/", "筛选", "prompt.filter"}, {":", "命令", "prompt.command"}, {"?", "帮助", "open.help"}}
	case PageExecution:
		return []footerHint{{"Enter", "全文", "enter"}, {"Tab", "切栏", "focus.cycle"}, {"j/k", "切换轮次", "noop"}, {"l", "日志", "open.logs"}, {"a", "操作", "open.actions"}, {"e", "导出", "open.export"}, {"/", "筛选", "prompt.filter"}, {"?", "帮助", "open.help"}}
	case PageInference:
		return []footerHint{{"Enter", "详情", "enter"}, {"a", "操作", "open.actions"}, {"l", "日志", "open.logs"}, {"e", "导出", "open.export"}, {"/", "筛选", "prompt.filter"}, {"?", "帮助", "open.help"}}
	case PageLogs:
		return []footerHint{{"Space", "全文", "logs.full"}, {"Enter", "展开", "enter"}, {"i", "重点", "logs.important"}, {"f", "跟随", "logs.follow"}, {"c", "清空", "logs.clear"}, {"e", "导出", "open.export"}, {"/", "搜索", "prompt.filter"}, {"?", "帮助", "open.help"}}
	case PageConfig:
		return []footerHint{{"Enter", "编辑", "enter"}, {"a", "操作", "open.actions"}, {"l", "审计", "open.logs"}, {"u", "撤销", "config.undo"}, {"/", "筛选", "prompt.filter"}, {"?", "帮助", "open.help"}}
	case PageNetwork:
		return []footerHint{{"Enter", "编辑/启停", "enter"}, {"Tab", "字段", "focus.cycle"}, {"s", "停止", "network.stop"}, {"e", "导出", "open.export"}, {"l", "日志", "open.logs"}, {"?", "帮助", "open.help"}}
	case PageSecurity:
		return []footerHint{{"Enter", "解锁", "enter"}, {"u", "输入密钥", "security.unlock"}, {"s", "锁定", "security.lock"}, {"x", "中断任务", "security.stop"}, {"l", "日志", "open.logs"}, {"?", "帮助", "open.help"}}
	case PageCreative:
		return []footerHint{{"Enter", "详情", "enter"}, {"j/k", "切换任务", "noop"}, {"l", "日志", "open.logs"}, {"e", "导出", "open.export"}, {"/", "筛选", "prompt.filter"}, {"?", "帮助", "open.help"}}
	}
	return []footerHint{{"?", "帮助", "open.help"}}
}

func (a *App) drawFooter(c Canvas) {
	c.Fill(a.th.FooterStyle())
	if a.prompt.Kind != PromptNone {
		label := a.prompt.Label
		if label == "" {
			label = "输入"
		}
		prefix := label + " › "
		c.TextClip(1, 0, c.w/3, a.th.FocusStyle(), prefix)
		px := 1 + runewidth.StringWidth(prefix)
		val := string(a.prompt.Value)
		cursor := a.th.Glyph("▌", "_")
		shown := val + cursor
		if tw := runewidth.StringWidth(shown); px+tw > c.w-2 {
			// keep the tail visible while typing long values
			for runewidth.StringWidth(shown) > c.w-2-px && len(shown) > 0 {
				_, size := firstRune(shown)
				if size <= 0 {
					break
				}
				shown = shown[size:]
			}
		}
		c.TextClip(px, 0, c.w-2-px, a.th.Base(), shown)
		if a.prompt.Hint != "" {
			hintW := runewidth.StringWidth(a.prompt.Hint)
			if px+runewidth.StringWidth(shown)+2+hintW <= c.w-2 {
				c.TextClip(c.w-1-hintW, 0, hintW, a.th.MutedStyle(), a.prompt.Hint)
			}
		}
		return
	}
	hints := a.footerHints()
	help := footerHint{}
	hasHelp := false
	for i, h := range hints {
		if h.Key == "?" && h.Label == "帮助" {
			help = h
			hasHelp = true
			hints = append(append([]footerHint{}, hints[:i]...), hints[i+1:]...)
			break
		}
	}
	itemText := func(h footerHint) string { return fmt.Sprintf("[%s] %s", h.Key, h.Label) }
	reserve := 0
	if hasHelp {
		reserve = runewidth.StringWidth(itemText(help)) + 2
	}
	x := 1
	for _, h := range hints {
		txt := itemText(h)
		tw := runewidth.StringWidth(txt)
		if x+tw > c.w-1-reserve {
			continue
		}
		// key part brighter than label
		keyPart := "[" + h.Key + "]"
		kw := c.Text(x, 0, a.th.FocusStyle(), keyPart)
		c.Text(x+kw+1, 0, a.th.MutedStyle(), h.Label)
		if h.Action != "noop" {
			c.AddHit(x, 0, tw, 1, "footer", h.Action)
		}
		x += tw + 2
	}
	if hasHelp {
		txt := itemText(help)
		tw := runewidth.StringWidth(txt)
		hx := c.w - 1 - tw
		if hx > x-2 {
			c.Text(hx, 0, a.th.FocusStyle(), "[?]")
			c.Text(hx+4, 0, a.th.MutedStyle(), help.Label)
			c.AddHit(hx, 0, tw, 1, "footer", help.Action)
		}
	}
}

func firstRune(s string) (rune, int) {
	for _, r := range s {
		return r, len(string(r))
	}
	return 0, 0
}

func (a *App) drawSparkline(c Canvas, x, y, width int, vals []float64, maxVal float64) {
	if width <= 0 || len(vals) == 0 {
		return
	}
	levels := []rune("▁▂▃▄▅▆▇█")
	if a.th.ASCII {
		levels = []rune("_.-~=+*#")
	}
	if maxVal <= 0 {
		maxVal = 1
		for _, v := range vals {
			if v > maxVal {
				maxVal = v
			}
		}
	}
	start := 0
	if len(vals) > width {
		start = len(vals) - width
	}
	cx := x
	for _, v := range vals[start:] {
		idx := int(v / maxVal * float64(len(levels)-1))
		idx = clampInt(idx, 0, len(levels)-1)
		st := a.th.Tone("live")
		if idx > len(levels)-2 {
			st = a.th.Tone("info")
		}
		c.SetRune(cx, y, levels[idx], st)
		cx++
		if cx >= x+width {
			break
		}
	}
}

func (a *App) colorBar(c Canvas, x, y, width int, ratio float64, tone string) int {
	if width <= 2 {
		return 0
	}
	ratio = clampFloat(ratio, 0, 1)
	filled := int(ratio * float64(width))
	if filled > width {
		filled = width
	}
	fg := a.th.Glyph("█", "#")
	bg := a.th.Glyph("░", "-")
	for i := 0; i < width; i++ {
		if i < filled {
			c.SetRune(x+i, y, []rune(fg)[0], a.th.Tone(tone))
		} else {
			c.SetRune(x+i, y, []rune(bg)[0], a.th.BorderStyle())
		}
	}
	return width
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func timeValue(now time.Time, t time.Time, absolute bool) string {
	if t.IsZero() {
		return "—"
	}
	if absolute {
		return fmt.Sprintf("%02d:%02d:%02d", t.Hour(), t.Minute(), t.Second())
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	return fmt.Sprintf("-%ds", int(d.Seconds()))
}

// keep tcell imported in this file for Score in helper signatures if refactored.
var _ = tcell.StyleDefault

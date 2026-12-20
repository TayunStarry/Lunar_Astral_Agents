package ui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/mattn/go-runewidth"

	"LunarSubsystem/AstralDeck/internal/contract"
)

func (a *App) drawExecution(c Canvas) {
	c.Fill(a.th.Base())
	turns := a.filteredTurns()
	active, waiting, calls := 0, 0, 0
	for _, t := range a.snap.Turns {
		if t.Active {
			active++
			if strings.Contains(t.Phase, "等待") {
				waiting++
			}
		}
		calls += len(t.Tools)
	}
	bufferVal := fmt.Sprintf("%d 轮", len(a.snap.Turns))
	if a.snap.Trace.HistoryCap > 0 {
		bufferVal = fmt.Sprintf("%d/%d", len(a.snap.Turns), a.snap.Trace.HistoryCap)
	}
	kpis := []kpiItem{
		{"模型轮次", bufferVal, "accent"},
		{"进行中", fmt.Sprintf("%d", active), toneFromCount(active, "live", "muted")},
		{"等待工具", fmt.Sprintf("%d", waiting), toneFromCount(waiting, "warn", "muted")},
		{"工具调用", fmt.Sprintf("%d", calls), toneFromCount(calls, "info", "muted")},
	}
	cols := 4
	if c.w < 76 {
		cols = 2
	}
	used := a.drawKPIs(c, 0, kpis, cols)
	if a.snap.Trace.Dropped > 0 && used < c.h {
		c.TextClip(0, used, c.w, a.th.Tone("warn"),
			fmt.Sprintf("! 轮次缓冲已淘汰 %d 轮旧记录；当前仅保留最近 %d 轮", a.snap.Trace.Dropped, len(a.snap.Turns)))
		used++
	}
	rem := c.h - used
	if rem < 4 {
		return
	}
	body := c.Sub(0, used, c.w, rem)

	leftW := clampInt(int(float64(body.w)*0.30), 22, 36)
	if body.w < 76 {
		leftW = 20
	}
	a.drawExecutionList(body.Sub(0, 0, leftW, body.h), turns)
	right := body.Sub(leftW+1, 0, body.w-leftW-1, body.h)
	t, ok := a.selectedTurn()
	if !ok {
		box := right.Box(0, 0, right.w, right.h, "完整内容", "")
		if box.w > 0 && box.h > 0 {
			box.TextClip(0, 0, box.w, a.th.MutedStyle(), "当前没有模型轮次")
			if box.h > 2 {
				box.TextClip(0, 2, box.w, a.th.MutedStyle(), "当宿主调用模型时，这里会实时显示每个智能体的思考、输出与工具调用")
			}
		}
		return
	}
	a.drawExecutionPanes(right, t)
}

func (a *App) drawExecutionList(area Canvas, turns []contract.TurnTrace) {
	title := fmt.Sprintf("智能体轮次 (%d)", len(turns))
	if f := strings.TrimSpace(a.filters[PageExecution]); f != "" {
		title = fmt.Sprintf("智能体轮次 (%d) · 筛选 %s", len(turns), f)
	}
	box := area.Box(0, 0, area.w, area.h, title, "focus")
	if box.w <= 0 || box.h <= 0 {
		return
	}
	if len(turns) == 0 {
		box.TextClip(0, 0, box.w, a.th.MutedStyle(), "没有匹配的轮次")
		if box.h > 2 {
			box.TextClip(0, 2, box.w, a.th.MutedStyle(), "按 Esc 清除筛选，或等待下一次模型调用")
		}
		return
	}
	sel := clampInt(a.traceSel, 0, len(turns)-1)
	start := windowStart(sel, len(turns), maxInt(1, box.h/2))
	for i := start; i < len(turns) && (i-start)*2+1 < box.h; i++ {
		y := (i - start) * 2
		t := turns[i]
		selected := i == sel
		st := a.th.Base()
		gs := a.th.Tone(statusTone(traceState(t)))
		ms := a.th.MutedStyle()
		if selected {
			fillRect(box, 0, y, box.w, 2, a.th.SelectedStyle())
			st, gs, ms = a.th.SelectedStyle(), a.th.SelectedStyle(), a.th.SelectedStyle()
		}
		dur := manualDuration(t.DurationMs)
		dw := runewidth.StringWidth(dur)
		box.Text(0, y, gs, a.th.StatusGlyph(traceState(t)))
		box.TextClip(2, y, box.w-3-dw, st, t.Role)
		box.TextClip(box.w-dw, y, dw, ms, dur)
		line2 := fmt.Sprintf("  %s · %s", fallback(t.Phase, "—"), fallback(t.Model, "—"))
		box.TextClip(0, y+1, box.w, ms, line2)
		if len(t.Tools) > 0 && box.w >= 30 {
			// 第二行右侧补充工具计数；窄屏省略。
			badge := fmt.Sprintf("工具%d", len(t.Tools))
			box.RightAlign(0, y+1, box.w, ms, badge)
		}
		box.AddHit(0, y, box.w, 2, "page.row.execution", strconv.Itoa(i))
	}
}

func traceState(t contract.TurnTrace) string {
	if t.Active {
		if strings.Contains(t.Phase, "等待") {
			return "waiting"
		}
		return "running"
	}
	if strings.Contains(t.Phase, "失败") || strings.Contains(t.Phase, "错误") {
		return "failed"
	}
	return "done"
}

func (a *App) drawExecutionPanes(area Canvas, t contract.TurnTrace) {
	if area.h < 6 || area.w < 20 {
		return
	}
	toolH := clampInt(area.h/4, 4, 8)
	rest := area.h - toolH - 2
	if rest < 6 {
		toolH = maxInt(2, toolH-2)
		rest = area.h - toolH - 2
	}
	thinkH := rest / 2
	outH := rest - thinkH
	a.drawExecutionThinking(area.Sub(0, 0, area.w, thinkH), t, a.tracePane == 0)
	a.drawExecutionOutput(area.Sub(0, thinkH+1, area.w, outH), t, a.tracePane == 1)
	a.drawExecutionTools(area.Sub(0, thinkH+outH+2, area.w, toolH), t, a.tracePane == 2)
}

func (a *App) drawExecutionThinking(area Canvas, t contract.TurnTrace, focused bool) {
	box := area.Box(0, 0, area.w, area.h, fmt.Sprintf("思考过程 · %d 字", len([]rune(t.Thinking))), toneIf(focused))
	if box.w <= 0 || box.h <= 0 {
		return
	}
	rows := previewTextLines(t.Thinking, box.w, box.h, t.Active, "（本轮暂无思考内容，模型可能未输出 reasoning_content）")
	base := a.th.Base()
	if focused {
		base = a.th.FocusStyle()
	}
	for i, row := range rows {
		box.TextClip(0, i, box.w, base, row)
	}
	if t.ThinkingTruncated {
		box.RightAlign(0, box.h-1, box.w, a.th.Tone("warn"), "! 仅保留尾部")
	}
}

func (a *App) drawExecutionOutput(area Canvas, t contract.TurnTrace, focused bool) {
	box := area.Box(0, 0, area.w, area.h, fmt.Sprintf("模型输出 · %d 字", len([]rune(t.Content))), toneIf(focused))
	if box.w <= 0 || box.h <= 0 {
		return
	}
	rows := previewTextLines(t.Content, box.w, box.h, t.Active, "（本轮暂无输出内容）")
	base := a.th.Base()
	if focused {
		base = a.th.FocusStyle()
	}
	for i, row := range rows {
		box.TextClip(0, i, box.w, base, row)
	}
	if t.ContentTruncated {
		box.RightAlign(0, box.h-1, box.w, a.th.Tone("warn"), "! 仅保留尾部")
	}
}

func (a *App) drawExecutionTools(area Canvas, t contract.TurnTrace, focused bool) {
	box := area.Box(0, 0, area.w, area.h, fmt.Sprintf("工具调用 · %d 次", len(t.Tools)), toneIf(focused))
	if box.w <= 0 || box.h <= 0 {
		return
	}
	if len(t.Tools) == 0 {
		box.TextClip(0, 0, box.w, a.th.MutedStyle(), "（本轮没有工具调用）")
		return
	}
	var lines []detailLine
	for i, call := range t.Tools {
		state, tone := "等待返回", "warn"
		switch call.State {
		case "done":
			state, tone = "完成", "ok"
		case "failed":
			state, tone = "失败", "error"
		}
		head := fmt.Sprintf("%d. %s [%s]", i+1, fallback(call.Name, "未命名工具"), state)
		if args := oneLine(call.Args); args != "" {
			head += "  " + args
		}
		lines = append(lines, detailLine{Text: head, Tone: tone})
		res := oneLine(call.Result)
		if res == "" && call.State == "running" {
			res = "等待工具返回…"
		}
		if res != "" {
			lines = append(lines, detailLine{Text: "   → " + res, Tone: "muted"})
		}
	}
	start := 0
	if t.Active && len(lines) > box.h {
		start = len(lines) - box.h
	}
	for i := 0; i < box.h && start+i < len(lines); i++ {
		ln := lines[start+i]
		st := a.th.Base()
		if ln.Tone != "" {
			st = a.th.Tone(ln.Tone)
		}
		if focused {
			st = st.Bold(true)
		}
		box.TextClip(0, i, box.w, st, ln.Text)
	}
}

func previewTextLines(text string, width, height int, tail bool, empty string) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		if height <= 0 {
			return nil
		}
		return []string{empty}
	}
	wrapped := wrapText(text, width)
	if len(wrapped) <= height {
		return wrapped
	}
	if tail {
		return wrapped[len(wrapped)-height:]
	}
	return wrapped[:height]
}

func oneLine(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", " "))
	s = strings.Join(strings.Fields(s), " ")
	return s
}

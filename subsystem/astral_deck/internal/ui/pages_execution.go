package ui

import (
	"fmt"
	"strings"
	"time"

	"LunarSubsystem/AstralDeck/internal/contract"
)

// filteredTurns 返回「思考」页当前可见的轮次（保持旧 → 新顺序）。
func (a *App) filteredTurns() []contract.TurnTrace {
	turns := a.snap.Turns
	f := strings.ToLower(strings.TrimSpace(a.filterFor(PageExecution)))
	if f == "" {
		return turns
	}
	out := make([]contract.TurnTrace, 0, len(turns))
	for _, t := range turns {
		hay := strings.ToLower(strings.Join([]string{t.Role, t.Model, t.Phase, t.Thinking, t.Content}, "\n"))
		for _, c := range t.Tools {
			hay += "\n" + strings.ToLower(c.Name+" "+c.Args+" "+c.Result)
		}
		if strings.Contains(hay, f) {
			out = append(out, t)
		}
	}
	return out
}

// selectExecutionRun 在执行页中定位到与运行 ID 关联的模型轮次，并同步步骤选择。
func (a *App) selectExecutionRun(id string) bool {
	turns := a.filteredTurns()
	for i := len(turns) - 1; i >= 0; i-- {
		if r, ok := a.runForTurn(turns[i]); ok && r.ID == id {
			a.traceSel = i
			a.resetStepForRun(r)
			return true
		}
	}
	return false
}

func (a *App) resetStepForRun(r contract.Run) {
	if len(r.Steps) > 0 {
		a.stepSel = clampInt(r.CurrentStep-1, 0, len(r.Steps)-1)
	} else {
		a.stepSel = 0
	}
}

func (a *App) selectedTurn() (contract.TurnTrace, bool) {
	turns := a.filteredTurns()
	if len(turns) == 0 {
		return contract.TurnTrace{}, false
	}
	idx := clampInt(a.traceSel, 0, len(turns)-1)
	return turns[idx], true
}

func (a *App) openTraceDetail() {
	t, ok := a.selectedTurn()
	if !ok {
		a.setToast("当前没有模型轮次可查看", "muted")
		return
	}
	a.showDetail("思考与执行 · "+t.Role, traceDetailLines(t, a.now()))
}

func (a *App) cycleTracePane(dir int) {
	a.tracePane = ((a.tracePane+dir)%3 + 3) % 3
}

func (a *App) moveTraceSelection(delta int) {
	n := len(a.filteredTurns())
	if n == 0 {
		return
	}
	next := clampInt(a.traceSel+delta, 0, n-1)
	if next != a.traceSel {
		a.traceSel = next
		a.traceScroll = [3]int{}
	}
}

func rawLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func traceDetailLines(t contract.TurnTrace, now time.Time) []detailLine {
	var lines []detailLine
	add := func(text, tone string) { lines = append(lines, detailLine{Text: text, Tone: tone}) }
	section := func(text string) {
		if len(lines) > 0 {
			add("", "")
		}
		add(text, "focus")
	}
	appendText := func(s, empty string) {
		rows := rawLines(s)
		if len(rows) == 0 {
			add(empty, "muted")
			return
		}
		for _, row := range rows {
			add(row, "base")
		}
	}

	status := "已结束"
	if t.Active {
		status = "进行中"
	}
	dur := manualDuration(t.DurationMs)
	if t.Active && !t.StartedAt.IsZero() {
		if d := now.Sub(t.StartedAt).Milliseconds(); d > 0 {
			dur = manualDuration(d)
		}
	}
	add(fmt.Sprintf("智能体 %s · 模型 %s · %s · 耗时 %s", fallback(t.Role, "—"), fallback(t.Model, "—"), status, dur), "accent")
	add(fmt.Sprintf("轮次 %s · 阶段 %s · 开始 %s", fallback(t.ID, "—"), fallback(t.Phase, "—"), fmtTime(t.StartedAt)), "muted")
	add(fmt.Sprintf("思考 %d 字 · 输出 %d 字 · 工具 %d 次", len([]rune(t.Thinking)), len([]rune(t.Content)), len(t.Tools)), "muted")

	section(fmt.Sprintf("思考内容 · %d 字", len([]rune(t.Thinking))))
	appendText(t.Thinking, "（本轮没有思考内容）")
	if t.ThinkingTruncated {
		add("! 已超过单轮保留上限，仅保留尾部文本", "warn")
	}

	section(fmt.Sprintf("输出内容 · %d 字", len([]rune(t.Content))))
	appendText(t.Content, "（本轮尚未输出内容）")
	if t.ContentTruncated {
		add("! 已超过单轮保留上限，仅保留尾部文本", "warn")
	}

	section(fmt.Sprintf("工具调用 · %d 次", len(t.Tools)))
	if len(t.Tools) == 0 {
		add("（本轮没有工具调用）", "muted")
	}
	for i, call := range t.Tools {
		stateLabel, tone := "等待返回", "warn"
		switch call.State {
		case "done":
			stateLabel, tone = "已完成", "ok"
		case "failed":
			stateLabel, tone = "失败", "error"
		}
		add(fmt.Sprintf("%d. %s · %s · %s", i+1, fallback(call.Name, "未命名工具"), stateLabel, fmtTime(call.At)), tone)
		if strings.TrimSpace(call.Args) != "" {
			add("   参数:", "muted")
			for _, row := range rawLines(call.Args) {
				add("   "+row, "base")
			}
		}
		if strings.TrimSpace(call.Result) != "" {
			add("   结果:", "muted")
			for _, row := range rawLines(call.Result) {
				add("   "+row, "base")
			}
		} else if call.State == "running" {
			add("   结果: 等待工具返回…", "muted")
		}
	}
	return lines
}

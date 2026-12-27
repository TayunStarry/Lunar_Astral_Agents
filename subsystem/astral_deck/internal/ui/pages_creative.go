package ui

// pages_creative.go 创作页的筛选、选择与详情数据逻辑。
// 创作页把绘画、音乐和资源库创作的实时进度集中展示，
// 与「执行」页的模型轮次互补：执行看模型在做什么，创作看作品推进到哪一步。

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"LunarSubsystem/AstralDeck/internal/contract"
)

func taskKindLabel(kind string) string {
	switch kind {
	case "paint":
		return "绘画"
	case "music":
		return "音乐"
	case "creation":
		return "创作"
	case "other":
		return "任务"
	default:
		return fallback(kind, "任务")
	}
}

func taskKindBadge(kind string) string {
	switch kind {
	case "paint":
		return "绘"
	case "music":
		return "乐"
	case "creation":
		return "创"
	default:
		return "作"
	}
}

func taskStatusLabel(status string) string {
	switch status {
	case "running":
		return "进行中"
	case "done":
		return "已完成"
	case "failed":
		return "失败"
	default:
		return fallback(status, "未知")
	}
}

func taskStatusGlyph(status string, th Theme) string {
	switch status {
	case "running":
		return th.Glyph("●", "*")
	case "done":
		return th.Glyph("✓", "+")
	case "failed":
		return th.Glyph("✕", "x")
	default:
		return th.Glyph("·", "-")
	}
}

func taskStatusTone(status string) string {
	switch status {
	case "running":
		return "live"
	case "done":
		return "ok"
	case "failed":
		return "error"
	default:
		return "muted"
	}
}

func taskProgressTone(task contract.TaskProgress) string {
	if task.Status == "failed" {
		return "error"
	}
	if task.Status == "done" {
		return "ok"
	}
	if task.Percent >= 90 {
		return "info"
	}
	return "live"
}

// taskTitle 返回作品标题（不含类型前缀；类型由 taskKindLabel 单独展示）。
func taskTitle(task contract.TaskProgress) string {
	if title := strings.TrimSpace(task.Label); title != "" {
		return title
	}
	return taskKindLabel(task.Kind)
}

// filteredTasks 返回创作页可见任务：进行中优先，其次失败，再是最近完成。
func (a *App) filteredTasks() []contract.TaskProgress {
	needle := strings.ToLower(strings.TrimSpace(a.filterFor(PageCreative)))
	out := make([]contract.TaskProgress, 0, len(a.snap.Tasks))
	for _, task := range a.snap.Tasks {
		if needle != "" {
			hay := strings.ToLower(strings.Join([]string{
				task.Key, task.Kind, taskKindLabel(task.Kind), taskTitle(task), task.Stage,
				task.Status, taskStatusLabel(task.Status), task.Error,
			}, " "))
			if !strings.Contains(hay, needle) {
				continue
			}
		}
		out = append(out, task)
	}
	order := func(status string) int {
		switch status {
		case "running":
			return 0
		case "failed":
			return 1
		case "done":
			return 2
		default:
			return 3
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		oi, oj := order(out[i].Status), order(out[j].Status)
		if oi != oj {
			return oi < oj
		}
		if out[i].Status == "running" && out[i].Percent != out[j].Percent {
			return out[i].Percent > out[j].Percent
		}
		return out[i].StartedAt.After(out[j].StartedAt)
	})
	return out
}

func (a *App) selectedTask() (contract.TaskProgress, bool) {
	tasks := a.filteredTasks()
	if len(tasks) == 0 {
		return contract.TaskProgress{}, false
	}
	return tasks[clampInt(a.taskSel, 0, len(tasks)-1)], true
}

// activeCreativeTasks 返回全部进行中的创作任务（用于总览进度条）。
func (a *App) activeCreativeTasks() []contract.TaskProgress {
	out := make([]contract.TaskProgress, 0, len(a.snap.Tasks))
	for _, task := range a.snap.Tasks {
		if task.Status == "running" {
			out = append(out, task)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Percent > out[j].Percent })
	return out
}

func (a *App) openTaskDetail() {
	task, ok := a.selectedTask()
	if !ok {
		a.setToast("当前没有创作任务可查看", "muted")
		return
	}
	a.showDetail("创作任务 · "+taskKindLabel(task.Kind), taskDetailLines(task, a.now()))
}

func taskDetailLines(task contract.TaskProgress, now time.Time) []detailLine {
	var lines []detailLine
	add := func(text, tone string) { lines = append(lines, detailLine{Text: text, Tone: tone}) }
	add(taskStatusLabel(task.Status)+" · "+taskKindLabel(task.Kind)+" · "+fmt.Sprintf("%d%%", clampInt(task.Percent, 0, 100)), taskStatusTone(task.Status))
	add(taskTitle(task), "focus")
	add("", "")

	add("当前阶段", "focus")
	add(fallback(task.Stage, "—"), "base")
	add("", "")

	add("耗时", "focus")
	if !task.StartedAt.IsZero() {
		elapsed := now.Sub(task.StartedAt)
		if elapsed < 0 {
			elapsed = 0
		}
		if task.Status == "running" {
			add(manualDuration(elapsed.Milliseconds()), "base")
		} else if !task.UpdatedAt.IsZero() && task.UpdatedAt.After(task.StartedAt) {
			add(manualDuration(task.UpdatedAt.Sub(task.StartedAt).Milliseconds()), "base")
		} else {
			add(manualDuration(elapsed.Milliseconds()), "base")
		}
	} else {
		add("—", "muted")
	}
	add("", "")

	if task.Status == "failed" && task.Error != "" {
		add("失败原因", "error")
		for _, line := range wrapText(task.Error, 76) {
			add(line, "base")
		}
		add("", "")
	}
	if task.Status == "done" {
		add("说明", "focus")
		add("创作已完成，产物会出现在对话或资源库中。", "muted")
		add("", "")
	}
	add("任务标识", "focus")
	add(task.Key, "muted")
	if !task.UpdatedAt.IsZero() {
		add("最近更新", "focus")
		add(fmtTime(task.UpdatedAt)+"（"+fmtAgo(now, task.UpdatedAt)+"）", "muted")
	}
	return lines
}

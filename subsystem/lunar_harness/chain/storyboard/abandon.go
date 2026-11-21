package storyboard

// abandon.go 重启遗留任务的收尾：把已产出的分镜文案导出后放弃，不再续跑。
//
// 与「中断」的区别：中断是现场不可还原时的兜底（statusFailed）；
// 这里是现场可还原但按约定不再推进，因此按取消处理（statusCanceled + Canceled 落盘），
// 既不会被调度器取到，下次启动也会走「已取消」分支而不是被再次拉起。

import (
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/persistence"
)

// exportStoryboardText 把任务已产出的分镜文案写到 documents/<标题>/ 下，返回相对 LocalDir 的路径。
//
// 导出失败不阻断放弃流程：返回空路径，调用方仍按放弃处理。
func exportStoryboardText(state *taskState) string {
	taskID := state.view.TaskID
	title := strings.TrimSpace(state.plan.Title)
	if title == "" {
		title = strings.TrimSpace(state.view.Title)
	}
	if title == "" {
		title = strings.TrimSpace(state.outputFolder)
	}
	if title == "" {
		title = "未命名演绎"
	}
	folder := safeFileName(title)
	if folder == "" {
		folder = "未命名演绎"
	}
	rel := path.Join(abandonDocRoot, folder, taskID+abandonDocSuffix)
	if err := persistence.WriteFileAtomic(rel, []byte(renderStoryboardText(state, title))); err != nil {
		logger.Warn(Module, "演绎任务 %s 分镜文案导出失败: %v", taskID, err)
		return ""
	}
	return rel
}

// renderStoryboardText 渲染导出内容：标题、任务信息与分镜文案列表。
func renderStoryboardText(state *taskState, title string) string {
	var b strings.Builder
	b.WriteString("# ")
	b.WriteString(title)
	b.WriteString("\n\n")
	b.WriteString("- 任务：")
	b.WriteString(state.view.TaskID)
	b.WriteString("\n")
	b.WriteString("- 原状态：")
	b.WriteString(state.view.Status)
	b.WriteString("（")
	b.WriteString(emptyStageText(state.view.Stage))
	b.WriteString("）\n")
	b.WriteString("- 导出时间：")
	b.WriteString(time.Now().Format("2006-01-02 15:04:05"))
	b.WriteString("\n")
	b.WriteString("- 说明：" + abandonReason + "\n\n")

	if len(state.plan.Shots) == 0 {
		b.WriteString("该任务在进程退出前尚未产出分镜。\n")
		return b.String()
	}
	b.WriteString("## 分镜（共 ")
	b.WriteString(strconv.Itoa(len(state.plan.Shots)))
	b.WriteString(" 镜）\n")
	for index, shot := range state.plan.Shots {
		shotIndex := shot.Index
		if shotIndex <= 0 {
			shotIndex = index + 1
		}
		b.WriteString("\n### ")
		b.WriteString(strconv.Itoa(shotIndex))
		b.WriteString(". ")
		b.WriteString(shot.Scene)
		b.WriteString("\n")
		writeShotField(&b, "幕", shot.Act)
		writeShotField(&b, "叙事", shot.Narration)
		writeShotField(&b, "原文", shot.Original)
		writeShotField(&b, "衔接", shot.Continuity)
		writeShotField(&b, "画面", shot.Prompt)
		writeShotField(&b, "画幅", shot.Ratio)
	}
	return b.String()
}

// writeShotField 写一条非空的分镜字段。
func writeShotField(b *strings.Builder, label, value string) {
	value = strings.TrimSpace(value)
	if value == "" {
		return
	}
	fmt.Fprintf(b, "- %s：%s\n", label, value)
}

// abandonRecoveredLocked 把重启遗留的未完成任务标记为放弃；调用方必须持有 taskMu。
// exported 为导出的分镜文案路径（相对 LocalDir），空表示未导出成功。
func abandonRecoveredLocked(state *taskState, exported string) {
	state.canceled = true
	state.paused = false
	state.stage = stageDone
	summary := abandonReason
	if exported != "" {
		summary += "：" + exported
	}
	applyEventLocked(state, ProgressEvent{
		Status:   statusCanceled,
		Stage:    "已放弃（系统重启后不再续跑）",
		Progress: 100,
		Summary:  summary,
		Event:    eventInterrupted,
	})
}

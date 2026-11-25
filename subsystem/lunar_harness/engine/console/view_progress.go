package console

// view_progress.go 后台任务进度的统一呈现：标题栏一条、运行状态屏一块。
//
// 数据来自 engine/taskprogress，这里只做「阶段名 → 人话」的映射与进度条排版，
// 不再各自维护任务状态。

import (
	"fmt"

	"LunarSubsystem/LunarHarness/engine/taskprogress"
)

// progressStageLabel 把原生/链上的阶段名翻成界面用语。
func progressStageLabel(stage string) string {
	switch stage {
	case "ar":
		return "旋律生成"
	case "dit":
		return "编曲渲染"
	case "vae":
		return "音频解码"
	case "understand":
		return "理解画面"
	case "impression":
		return "生成印象"
	case "comment":
		return "撰写评论"
	case "memory":
		return "沉淀记忆"
	case "milestone":
		return "里程碑"
	case "paint":
		return "分镜绘制"
	case "draw":
		return "图像采样"
	case "sing":
		return "歌声合成"
	case "compose":
		return "歌词与编排"
	default:
		return stage
	}
}

// firstProgress 取当前最靠前的活动任务（进行中优先）。
func firstProgress() (taskprogress.Entry, bool) {
	list := taskprogress.List()
	for _, e := range list {
		if !e.Finished {
			return e, true
		}
	}
	return taskprogress.Entry{}, false
}

// headerProgress 标题栏里的进度摘要：只占一行，显示任务名与百分比。
func headerProgress(e taskprogress.Entry) string {
	label := e.Label
	if e.Stage != "" {
		label += " · " + progressStageLabel(e.Stage)
	}
	return label + " " + valueStyle.Render(fmt.Sprintf("%d%%", e.Percent))
}

// taskProgressBody 运行状态屏的「任务进度」面板内容：每个任务两行
// （名称 + 阶段，进度条），最多显示 limit 个，其余折叠成一行说明。
func taskProgressBody(w int, limit int) []string {
	list := taskprogress.List()
	if len(list) == 0 {
		return []string{"  " + dimStyle.Render("暂无进行中的后台任务")}
	}
	if limit < 1 {
		limit = 1
	}
	var body []string
	for i, e := range list {
		if i >= limit {
			body = append(body, "  "+dimStyle.Render(fmt.Sprintf("另有 %d 个任务进行中", len(list)-limit)))
			break
		}
		label := e.Label
		if e.Stage != "" {
			label += " · " + progressStageLabel(e.Stage)
		}
		if e.Finished {
			label = okStyle.Render("✓ ") + label
		}
		body = append(body, "  "+valueStyle.Render(fitWidth(label, w-4)))
		body = append(body, "  "+progressBar(e.Percent, minInt(w-8, 60)))
	}
	return body
}

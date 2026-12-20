package app

// astral_tasks.go 把进程内创作任务进度表投影到 Astral Deck 契约。
//
// 进度来源包括：绘画（图像扩散）、音乐（整曲生成）、演绎（分镜任务）与资源库创作。
// 这里只做分类与可读化，不改写进度数值。

import (
	"strings"

	"LunarSubsystem/AstralDeck/embedded"
	"LunarSubsystem/LunarHarness/engine/taskprogress"
)

func (b *HostDeckBackend) buildTasks() []embedded.TaskProgress {
	entries := taskprogress.List()
	out := make([]embedded.TaskProgress, 0, len(entries))
	for _, e := range entries {
		kind := "other"
		label := strings.TrimSpace(e.Label)
		if label == "" {
			label = e.Key
		}
		stage := strings.TrimSpace(e.Stage)
		switch {
		case strings.HasPrefix(e.Key, "image:"):
			kind = "paint"
			if !strings.HasPrefix(label, "绘画") {
				label = "绘画 · " + label
			}
			if stage == "" {
				stage = "准备扩散"
			}
		case strings.HasPrefix(e.Key, "music:"):
			kind = "music"
			if !strings.HasPrefix(label, "音乐") {
				label = "音乐创作 · " + label
			}
			if stage == "" {
				stage = "准备演奏"
			}
		case strings.HasPrefix(e.Key, "storyboard:"):
			kind = "storyboard"
			if !strings.HasPrefix(label, "演绎") {
				label = "演绎 · " + label
			}
			if stage == "" {
				stage = "分镜编排"
			}
		case strings.HasPrefix(e.Key, "creation:"):
			kind = "creation"
			switch stage {
			case "story_writer":
				stage = "故事写作"
			case "file_operations":
				stage = "文件创作"
			}
			if stage == "" {
				stage = "构思"
			}
		}
		status := "running"
		if e.Finished {
			status = "done"
			if e.Error != "" {
				status = "failed"
			}
		}
		out = append(out, embedded.TaskProgress{
			Key:       e.Key,
			Kind:      kind,
			Label:     label,
			Stage:     stage,
			Percent:   e.Percent,
			Status:    status,
			StartedAt: e.Started,
			UpdatedAt: e.Updated,
			Error:     e.Error,
		})
	}
	return out
}

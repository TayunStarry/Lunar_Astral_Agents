package storyboard

// persist.go 任务现场落盘与重启恢复。
//
// 落盘的不只是对外视图，还包括续跑所需的内部状态：请求、故事正文、资料检索进度、
// 分镜计划、逐镜结果与下一个待绘制镜头。重启后：
//   - 已完成 / 已失败：原样恢复供查询；
//   - 已取消：保持取消，不续跑；
//   - 暂停 / 审查：恢复现场并停在原状态等待用户操作；
//   - 其余未完成任务：导出已产出的分镜文案后放弃，不再续跑（也不排队等待放行）；
//   - 记录无法解析或缺少任务 ID：跳过，不恢复。

import (
	"encoding/json"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/persistence"
)

// persistTasksLocked 把全部任务的完整现场写入磁盘；调用方必须持有 taskMu。
func persistTasksLocked() {
	records := make([]json.RawMessage, 0, len(taskOrder))
	for _, id := range taskOrder {
		state, ok := tasks[id]
		if !ok {
			continue
		}
		raw, err := json.Marshal(snapshotTaskLocked(state))
		if err != nil {
			logger.Warn(Module, "任务现场序列化失败（%s）: %v", id, err)
			continue
		}
		records = append(records, raw)
	}
	raw, err := json.MarshalIndent(persistedTasks{Version: 2, Tasks: records}, "", "  ")
	if err != nil {
		logger.Warn(Module, "任务现场落盘序列化失败: %v", err)
		return
	}
	if err := persistence.WriteFileAtomic(storyboardTasksFile, raw); err != nil {
		logger.Warn(Module, "任务现场落盘失败: %v", err)
	}
}

// RecoverInterrupted 读取上次进程遗留的任务：
// 已完成 / 审查 / 暂停的原样还原，其余可推进的未完成任务导出分镜文案后放弃，不再续跑。
func RecoverInterrupted() {
	raw, ok := persistence.ReadFileBytes(storyboardTasksFile)
	if !ok {
		return
	}
	var stored persistedTasks
	if err := json.Unmarshal(raw, &stored); err != nil {
		logger.Warn(Module, "任务现场文件损坏，跳过恢复: %v", err)
		return
	}
	if len(stored.Tasks) == 0 {
		return
	}

	now := time.Now()
	interrupted := make([]TaskView, 0)
	resumed := make([]TaskView, 0)
	abandoned := make([]TaskView, 0)

	taskMu.Lock()
	for _, rawTask := range stored.Tasks {
		record, ok := decodePersistedTask(rawTask)
		if !ok {
			continue
		}
		view := record.View
		view.TaskID = strings.TrimSpace(view.TaskID)
		if _, exists := tasks[view.TaskID]; exists {
			continue
		}
		if view.Status == statusCompleted || view.Status == statusFailed {
			tasks[view.TaskID] = &taskState{view: view, stage: stageDone}
			taskOrder = append(taskOrder, view.TaskID)
			continue
		}
		if record.Canceled {
			view.Status = statusCanceled
			view.Stage = "已取消"
			view.Progress = 100
			view.Summary = "任务已取消，不再续跑"
			view.Event = eventInterrupted
			view.UpdatedAt = now.Format(time.RFC3339)
			view.Shots = nil
			tasks[view.TaskID] = &taskState{view: view, stage: stageDone, canceled: true}
			taskOrder = append(taskOrder, view.TaskID)
			continue
		}
		state := restoreTaskState(record, now)
		if state == nil {
			markInterruptedLocked(&view, now)
			tasks[view.TaskID] = &taskState{view: view, stage: stageDone}
			taskOrder = append(taskOrder, view.TaskID)
			interrupted = append(interrupted, view)
			continue
		}
		// 重启遗留的可推进任务不再续跑：先把已产出的分镜文案导出，再标记放弃。
		// 放弃写在落盘的 Canceled 字段上，下次启动会走「已取消」分支，不会被再次拉起。
		// 暂停 / 审查中的任务不属于「无法继续」，保持现场等待用户操作。
		if stageActionable(state.stage) && !state.paused {
			exported := exportStoryboardText(state)
			abandonRecoveredLocked(state, exported)
			tasks[view.TaskID] = state
			taskOrder = append(taskOrder, view.TaskID)
			pushView, _ := buildPushLocked(state, true)
			abandoned = append(abandoned, pushView)
			continue
		}
		tasks[view.TaskID] = state
		taskOrder = append(taskOrder, view.TaskID)
		pushView, _ := buildPushLocked(state, true)
		resumed = append(resumed, pushView)
	}
	trimTasksLocked()
	persistTasksLocked()
	taskMu.Unlock()

	for _, view := range interrupted {
		logger.Warn(Module, "演绎任务 %s 因系统重启中断", view.TaskID)
		emitTask(view)
	}
	for _, view := range abandoned {
		logger.Warn(Module, "演绎任务 %s 不再续跑，已放弃: %s", view.TaskID, view.Summary)
		emitTask(view)
	}
	for _, view := range resumed {
		logger.Info(Module, "演绎任务 %s 已恢复现场，等待你的操作: %s", view.TaskID, view.Stage)
		emitTask(view)
	}
}

// markInterruptedLocked 把无法续跑的任务标记为中断；调用方必须持有 taskMu。
func markInterruptedLocked(view *TaskView, now time.Time) {
	view.Status = statusFailed
	view.Stage = "已中断"
	view.Progress = 100
	view.Summary = recoverReason
	view.Error = recoverReason
	view.Event = eventInterrupted
	view.UpdatedAt = now.Format(time.RFC3339)
	view.Shots = nil
}

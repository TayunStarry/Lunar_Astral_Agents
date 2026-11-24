package life

// steps.go 生活链每轮固定动作的顺序编排。
//
// 顺序硬编码为：结算愿望 → 更新心情 → 更新对他人态度 → 合并记忆待处理条目 → 模因剪裁。
// 各动作彼此独立：任一步失败只记录失败并继续后续步骤，
// 避免一次嵌入/数据库抖动同时丢掉本轮的愿望联动、心情、态度、记忆整理与表情包剪裁。

import (
	"context"
	"fmt"
	"time"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/wishchain"
)

// runFixedSteps 按固定顺序执行五个固定动作，返回失败列表（调用方无需中断 Tick）。
func runFixedSteps(ctx context.Context) []error {
	var failures []error
	exec := func(name string, hook func(context.Context) error) {
		if hook == nil {
			return
		}
		if err := hook(ctx); err != nil {
			logger.Warn(Module, "[生活] 固定步骤「%s」失败，继续后续步骤: %v", name, err)
			failures = append(failures, fmt.Errorf("%s: %w", name, err))
		}
	}
	exec("结算愿望", wishStepHook)
	exec("更新心情", moodStepHook)
	exec("更新对他人态度", affectionStepHook)
	exec("合并记忆待处理条目", memoryPendingStepHook)
	exec("模因剪裁", memeTrimStepHook)
	return failures
}

// fixedStepActivity 固定五步结束后写入的状态文案：全部完成与部分失败分开表述。
func fixedStepActivity(failures []error) string {
	if len(failures) == 0 {
		return "刚结算完愿望，整理完心情、对他人的态度和记忆，顺手剪裁了表情包"
	}
	return "想整理愿望、心情和记忆，但没整理完（" + truncateAtSentence(failures[0].Error(), activityReasonLimit) + "）"
}

// settleWishesStep 固定步骤一：把延期 / 临近 / 完成 / 逾期映射为心情偏移，
// 并清除「完成 + 心情结算」都已完成的历史愿望。
func settleWishesStep(_ context.Context) error {
	result := wishchain.Settle(time.Now())
	if len(result.Applied) == 0 && len(result.Removed) == 0 {
		return nil
	}
	logger.Info(Module, "[生活] 愿望结算：联动 %d 项，清除已完成 %d 条", len(result.Applied), len(result.Removed))
	return nil
}

// updateMoodStep 固定步骤二：用最近 5 轮对话更新心情。
// 窗口未前移时跳过，避免生活续跑步骤重复调用嵌入服务。
func updateMoodStep(ctx context.Context) error {
	mu.Lock()
	roundsHook := dialogueRoundsHook
	mu.Unlock()
	if roundsHook == nil {
		return nil
	}
	return wishchain.UpdateMoodFromRounds(ctx, roundsHook())
}

// updateAffectionStep 固定步骤三：按「每个角色最近若干轮」逐人更新情感认知。
// 窗口未前移的角色由引擎内部跳过，不会重复嵌入。
func updateAffectionStep(ctx context.Context) error {
	mu.Lock()
	roundsHook := dialogueRoundsHook
	mu.Unlock()
	if roundsHook == nil {
		return nil
	}
	_, err := wishchain.UpdateAttitudeWindows(ctx, roundsHook())
	return err
}

// mergePendingMemories 固定步骤四：扫描全库聊天记录，把高相似记录合并成一条或多条。
//
// 没有可合并的相似组时立即返回，不产生模型调用；记忆整理不是可挑选事件，
// 这里是它唯一的入口，每回合固定步骤只会调用一次。
func mergePendingMemories(ctx context.Context) error {
	return memoryMergeRunHook(ctx)
}

// runMemoryBatches 复用 memory_event.go 的 memoryRun 实现跑完整理：
// 模型给出合并结果后，用引擎替换接口一次性替换整组旧记录。
func runMemoryBatches(ctx context.Context) error {
	run := &memoryRun{}
	if err := run.Start(ctx, Env{}); err != nil {
		return err
	}
	if run.NoWork() {
		return nil
	}
	for {
		step, err := run.Next(ctx, Env{})
		if err != nil {
			return err
		}
		if step.Done {
			if step.Record != "" {
				mu.Lock()
				if state.LastRecords == nil {
					state.LastRecords = map[string]string{}
				}
				state.LastRecords["memory"] = step.Record
				saveStateLocked()
				mu.Unlock()
			}
			return nil
		}
	}
}

package life

// steps.go 生活体系每轮固定维护的顺序编排。
//
// 顺序硬编码为：结算愿望 → 更新心情 → 更新对他人态度 → 整理记忆。
// 各步彼此独立：任一步失败只记录并继续后续步骤，避免一次嵌入/数据库抖动
// 同时丢掉本轮的愿望联动、心情、态度与记忆整理。
//
// 这里没有业务动作：看视频、发帖、创作、演绎都由人格在回合里用工具完成。

import (
	"context"
	"fmt"
	"time"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/wishchain"
)

// runFixedSteps 按固定顺序执行四个维护动作，返回失败列表。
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
	exec("整理记忆", memoryPendingStepHook)
	return failures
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

// updateMoodStep 固定步骤二：用最近若干轮对话更新心情。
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

// mergePendingMemories 固定步骤四：扫描全库聊天记录，把高相似记录整理成一条或多条。
func mergePendingMemories(ctx context.Context) error {
	return memoryMergeRunHook(ctx)
}

// runMemoryBatches 跑完整整理：模型给出合并结果后，用引擎替换接口一次性替换整组旧记录。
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
			return nil
		}
	}
}

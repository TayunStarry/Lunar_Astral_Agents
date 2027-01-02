package life

// steps.go 生活体系每轮固定维护的顺序编排。
//
// 顺序硬编码为：统一状态日检 → 每日心情浮动 → 更新心情 → 更新对他人态度。
// 各步彼此独立：任一步失败只记录并继续后续步骤，避免一次嵌入 / 数据库抖动
// 同时丢掉本轮的心情与态度维护。

import (
	"context"
	"fmt"
	"time"

	"LunarSubsystem/LunarHarness/engine/emotion"
	"LunarSubsystem/LunarHarness/engine/logger"
)

// runFixedSteps 按固定顺序执行维护动作，返回失败列表。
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
	exec("统一状态日检", petStateStepHook)
	exec("每日心情浮动", dailyMoodStepHook)
	exec("更新心情", moodStepHook)
	exec("更新对他人态度", affectionStepHook)
	return failures
}

// applyDailyMoodStep 固定步骤：新的一天给两个人格的心情一次小幅随机浮动。
func applyDailyMoodStep(_ context.Context) error {
	emotion.ApplyDailyDrift(time.Now())
	return nil
}

// updateMoodStep 固定步骤：用最近若干轮对话更新心情。
func updateMoodStep(ctx context.Context) error {
	mu.Lock()
	roundsHook := dialogueRoundsHook
	mu.Unlock()
	if roundsHook == nil {
		return nil
	}
	return emotion.UpdateMoodFromRounds(ctx, roundsHook())
}

// updateAffectionStep 固定步骤：按「每个角色最近若干轮」逐人更新情感认知。
func updateAffectionStep(ctx context.Context) error {
	mu.Lock()
	roundsHook := dialogueRoundsHook
	mu.Unlock()
	if roundsHook == nil {
		return nil
	}
	_, err := emotion.UpdateAttitudeWindows(ctx, roundsHook())
	return err
}

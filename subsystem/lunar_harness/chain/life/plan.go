package life

// plan.go 一次生活 Tick：固定维护 + 按冷却产出一条生活规划设想。
//
// 生活系统不执行业务动作：它只决定「接下来想让谁做什么」，把设想以发送方
// 人格的口吻写进聊天、点名对方，真正的执行由被点名的人格在自己的回合里用工具完成。
// 醒来但不想动的时候就是「发呆 / 逛街 / 休息」这类纯空闲活动，不调用任何模型。

import (
	"context"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/wishchain"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// Step 由 Tick 调度器调用：执行固定维护，必要时产出规划。
func Step(ctx context.Context) error {
	for _, failure := range runFixedSteps(ctx) {
		logger.Warn(Module, "[生活] 维护步骤未完成: %v", failure)
	}
	now := time.Now()
	// 到期愿望仍以琉璃名义入队（pushDueWishItems），摘要只作为本轮规划输入。
	summary := JudgeWishes(now)
	mu.Lock()
	due := planDueLocked(now)
	mu.Unlock()

	// B 站消息拉取属于生活职责：先把消息中心灌进待投递队列，逐条投递由 Tick 负责。
	PullBiliMessages(ctx)
	FlushBiliReplies()

	if !due {
		// 规划还在冷却：这一轮算是空档，不调模型、不发消息；状态保留最近一条规划，
		// 免得刚做完规划就被下一次空闲盖成「发呆」。
		markCooldownIdle(now)
		return nil
	}
	if skipPlanning() {
		activity := idleActivity()
		markIdle(now, activity)
		logger.Info(Module, "[生活] 本轮判定为纯空闲（%s），不产出规划", activity)
		return nil
	}

	records := recentRecords(summary)
	// 上一条规划只用来提醒换个说法：模型看到同样的处境时容易把上一条原样再说一遍。
	if last := lastPlanText(); last != "" {
		records = append(records, "上次的规划："+last+"（换个说法，不要重复同一件事）")
	}
	plan, err := plannerHook(ctx, PlanRequest{
		Now:       now,
		Voices:    personaVoices(),
		Moods:     currentMoods(),
		Records:   records,
		Abilities: planAbilities,
	})
	if err != nil {
		logger.Warn(Module, "[生活] 规划智能体失败，本轮不产出规划: %v", err)
		return nil
	}
	// 规划归属决定谁去执行：能力归属是硬约束，发送方就是另一个人格。
	sender, addressed := planParties(plan.Owner)
	message := strings.TrimSpace(plan.Message)
	if message == "" {
		return nil
	}
	// 同一句话不重复推送：冷却到期后模型偶尔会原样再提交上一条，前端看起来就是重复消息。
	if message == lastPlanText() {
		markPlanned(now, plan.Owner, plan.Category, message)
		logger.Info(Module, "[生活] 本轮规划与上一条完全相同，不重复推送")
		return nil
	}
	emitPlanHook(sender, addressed, message)
	markPlanned(now, plan.Owner, plan.Category, message)
	logger.Info(Module, "[生活] 规划归属 %s，已以 %s 的口吻点名 %s", plan.Owner, sender, addressed)
	return nil
}

// markCooldownIdle 规划冷却期醒来：最近一条规划还在一个冷却周期内就原样保留，
// 已经过时才改写成随机纯空闲活动。
func markCooldownIdle(now time.Time) {
	mu.Lock()
	if state.LastActivityKind == activityKindPlan {
		if elapsed := now.Sub(time.Unix(state.LastActivityAt, 0)); elapsed < planCooldown {
			mu.Unlock()
			return
		}
	}
	mu.Unlock()
	markIdle(now, idleActivity())
}

// planParties 归属 → 谁说话、谁接手。
// 归属琉璃 → 以月华的口吻喊琉璃；归属月华 → 以琉璃的口吻喊月华。
func planParties(owner string) (sender, addressed string) {
	if owner == agentinfo.PersonaCrystal {
		return agentinfo.PersonaLunar, agentinfo.PersonaCrystal
	}
	return agentinfo.PersonaCrystal, agentinfo.PersonaLunar
}

// personaVoices 两个人格各自的完整设定；哪一侧没注入就留空，规划提示词会退回中性口吻。
func personaVoices() map[string]string {
	mu.Lock()
	hook := personaVoiceHook
	mu.Unlock()
	voices := map[string]string{
		agentinfo.PersonaLunar:   "",
		agentinfo.PersonaCrystal: "",
	}
	if hook == nil {
		return voices
	}
	voices[agentinfo.PersonaLunar] = strings.TrimSpace(hook(agentinfo.PersonaLunar))
	voices[agentinfo.PersonaCrystal] = strings.TrimSpace(hook(agentinfo.PersonaCrystal))
	return voices
}

// skipPlanning 本轮是否判定为纯空闲：按百分比抽样，随机源可替换便于测试。
func skipPlanning() bool {
	return lifeRandHook(100) < pureIdlePercent
}

// idleActivity 随机挑一个纯空闲活动（发呆 / 逛街 / 休息）。
func idleActivity() string {
	if len(idleActivities) == 0 {
		return "发呆"
	}
	return idleActivities[lifeRandHook(len(idleActivities))]
}

// currentMoods 两个人格各自的心情（心情按人格分别保存）。
func currentMoods() map[string]string {
	return map[string]string{
		agentinfo.PersonaLunar:   wishchain.SnapshotMood(agentinfo.PersonaLunar).Label,
		agentinfo.PersonaCrystal: wishchain.SnapshotMood(agentinfo.PersonaCrystal).Label,
	}
}

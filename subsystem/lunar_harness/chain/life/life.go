package life

// life.go 一次生活 Tick：推进回合的一个阶段，或续跑未完成事件。
//
// 事件执行期间不持有 life 锁：模型调用可能持续数分钟，
// 持有锁会让对话运行时消息读取生活快照被拖住。
//
// 事件判定机制（权重随机已移除）：
//  1. 工具/命令登记的强制事件优先，直接执行；
//  2. 否则固定 50% 概率发呆，本轮不执行任何事件、不消耗额度；
//  3. 不是发呆时，先收集仍有额度的事件类型：
//     - 没有可选类型 → 发呆；
//     - 只有一种 → 直接执行，不调用模型；
//     - 多种 → 由「生活选择」智能体基于心情与当前时间挑选；
//  4. 事件开始执行时扣减当日额度；全部额度耗尽后一律发呆。
//
// 发呆只作用于事件阶段：固定整理（愿望 / 心情 / 态度 / 记忆合并）与
// 机会性维护仍按原回合推进，避免 50% 发呆把长期维护饿死。

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/activity"
	"LunarSubsystem/LunarHarness/engine/console/logger"
)

// Step 由 Tick 调度器调用：每次只执行一个原子阶段。
func Step(ctx context.Context) error {
	now := time.Now()
	mu.Lock()
	ensureDateLocked()
	active := state.Active != nil
	mu.Unlock()
	if active {
		return continueActiveEvent(ctx, now)
	}
	return advanceRound(ctx, now)
}

// continueActiveEvent 续跑未完成事件。
func continueActiveEvent(ctx context.Context, now time.Time) error {
	mu.Lock()
	// 进程可能在「选中事件」与「清空回合」之间退出，这里补写回合摘要。
	if state.Round != nil {
		closeRoundLocked(state.Active.Event)
	}
	event := eventByIDLocked(state.Active.Event)
	if event == nil {
		logger.Warn(Module, "[生活] 未完成事件 %s 已不存在，清空断点", state.Active.Event)
		state.Active = nil
		saveStateLocked()
		mu.Unlock()
		setActivity(activity.KindLifeGeneral, "刚才想做的事已经不存在了，先歇一会儿")
		return nil
	}
	stepNo := state.Active.Step
	data := append(json.RawMessage(nil), state.Active.Data...)
	env := envFromStateLocked(now)
	mu.Unlock()

	run := event.NewRun()
	if stepNo == 0 && len(data) == 0 {
		// 进程在 Start 阶段崩溃：断点只有事件名，没有准备数据，重新准备一次。
		if err := run.Start(ctx, env); err != nil {
			failActive(event.ID(), fmt.Errorf("恢复事件准备失败: %w", err))
			return err
		}
	} else if err := run.Restore(data); err != nil {
		failActive(event.ID(), fmt.Errorf("恢复事件断点失败: %w", err))
		return err
	}
	logger.Info(Module, "[生活] 续跑事件 %s，第 %d 步", event.ID(), stepNo+1)
	return runOneEventStep(ctx, env, event, run, stepNo)
}

// startEventFromPick 回合第 5 步：判定愿望 → 强制事件 / 发呆 / 事件选择 → 启动事件。
func startEventFromPick(ctx context.Context, now time.Time) error {
	summary := judgeWishes(now)

	mu.Lock()
	if summary != state.WishSummary {
		state.WishSummary = summary
		saveStateLocked()
	}
	env := envFromStateLocked(now)

	// 1. 工具触发的强制事件：跳过发呆判定与选择，直接进入指定流程。
	if event := takeForcedEventLocked(&env); event != nil {
		if event.ID() == "diary" && !diaryDueLocked(now) {
			closeRoundLocked("")
			mu.Unlock()
			setActivity(activity.KindDiary, "想写日记，但离上一篇还不到一天")
			logger.Info(Module, "[生活] 日记距上次不足 24 小时，本次触发跳过且不消耗额度")
			return nil
		}
		return startEventLocked(ctx, now, env, event)
	}

	// 2. 固定 50% 发呆：本轮静默，不执行事件、不写活动状态、不消耗额度。
	if randHook(100) < dazeChance {
		closeRoundLocked("daze")
		mu.Unlock()
		logger.Info(Module, "[生活] 本轮发呆，静默")
		return nil
	}

	// 3. 收集仍有额度的事件类型；没有可选类型时同样发呆。
	available := availableEventsLocked(now)
	if len(available) == 0 {
		closeRoundLocked("daze")
		mu.Unlock()
		logger.Info(Module, "[生活] 今日事件额度已耗尽，本轮发呆")
		return nil
	}
	if len(available) == 1 {
		return startEventLocked(ctx, now, env, available[0])
	}

	// 4. 多于一种：把候选快照交给「生活选择」智能体，模型只能看到仍有额度的类型。
	candidates := make([]EventCandidate, 0, len(available))
	for _, event := range available {
		candidates = append(candidates, EventCandidate{
			ID:        event.ID(),
			Label:     eventLabel(event.ID()),
			Remaining: event.DailyQuota() - usedLocked(event.ID()),
		})
	}
	mu.Unlock()

	request := ChoiceRequest{
		Now: now, Mood: env.MoodLabel, Records: recordsOf(env), Candidates: candidates,
	}
	chosenID, err := chooseLifeEventHook(ctx, request)
	if err != nil {
		logger.Warn(Module, "[生活] 生活选择智能体失败，本轮发呆: %v", err)
		return finishAsDaze()
	}
	chosen := eventByID(chosenID)
	if chosen == nil || !containsEvent(available, chosenID) {
		logger.Warn(Module, "[生活] 生活选择智能体返回不可用事件 %q，本轮发呆", chosenID)
		return finishAsDaze()
	}

	mu.Lock()
	// 模型选择期间可能又登记了强制事件：用户明确请求优先。
	forced := false
	if event := takeForcedEventLocked(&env); event != nil {
		chosen, forced = event, true
	}
	if !forced && !eventHasQuotaLocked(chosen, now) {
		closeRoundLocked("daze")
		mu.Unlock()
		logger.Info(Module, "[生活] 事件 %s 的额度在判定期间被耗尽，本轮发呆", chosen.ID())
		return nil
	}
	return startEventLocked(ctx, now, env, chosen)
}

// startEventLocked 扣减额度、登记断点、结束回合并启动事件；调用方需持有 life 锁。
// 函数内部会释放锁。
func startEventLocked(ctx context.Context, now time.Time, env Env, event Event) error {
	if state.Used == nil {
		state.Used = map[string]int{}
	}
	state.Used[event.ID()]++
	triggered := state.Used[event.ID()]
	state.Active = &ActiveRun{Event: event.ID(), Step: 0, StartedAt: now.Unix()}
	saveStateLocked()
	closeRoundLocked(event.ID())
	mu.Unlock()

	run := event.NewRun()
	if err := run.Start(ctx, env); err != nil {
		failActive(event.ID(), err)
		return err
	}
	mu.Lock()
	if state.Active != nil && state.Active.Event == event.ID() {
		state.Active.Data = run.Snapshot()
		saveStateLocked()
	}
	mu.Unlock()
	logger.Info(Module, "[生活] 开始事件 %s，今日已触发 %d 次", event.ID(), triggered)

	return runOneEventStep(ctx, env, event, run, 0)
}

// finishAsDaze 在没有可执行事件时结束回合并保持静默。
func finishAsDaze() error {
	mu.Lock()
	closeRoundLocked("daze")
	mu.Unlock()
	return nil
}

// runOneEventStep 执行事件的下一步并推进断点。
// 这里是状态字段的兜底写入点：分支文案（ActivityRun）优先，其次步骤记录。
func runOneEventStep(ctx context.Context, env Env, event Event, run EventRun, stepNo int) error {
	step, err := run.Next(ctx, env)
	if err != nil {
		failActive(event.ID(), err)
		return err
	}
	text := activityTextOf(run, step)
	if !step.Done {
		mu.Lock()
		if state.Active != nil {
			state.Active.Step++
			state.Active.Data = run.Snapshot()
			saveStateLocked()
		}
		mu.Unlock()
		setActivity(event.ID(), text)
		logger.Info(Module, "[生活] 事件 %s 第 %d 步完成：%s", event.ID(), stepNo+1, step.Detail)
		return nil
	}

	mu.Lock()
	if state.LastRecords == nil {
		state.LastRecords = map[string]string{}
	}
	state.LastRecords[event.ID()] = step.Record
	state.Active = nil
	saveStateLocked()
	mu.Unlock()
	setActivity(event.ID(), text)
	logger.Info(Module, "[生活] 事件 %s 完成，记录=%s", event.ID(), step.Record)
	return nil
}

// closeRoundLocked 结束当前回合并写入可观测摘要；调用方需持有锁。
func closeRoundLocked(branch string) {
	if state.Round == nil {
		return
	}
	state.LastRound = &RoundSummary{
		StartedAt:  state.Round.StartedAt,
		FinishedAt: time.Now().Unix(),
		Branch:     branch,
		Steps:      state.Round.Steps,
	}
	state.Round = nil
	saveStateLocked()
	logger.Info(Module, "[生活] 回合结束，分支=%s，阶段=%d 个", emptyAs(branch, "无"), len(state.LastRound.Steps))
}

// takeForcedEventLocked 取出并清空强制事件；无强制事件时返回 nil。
func takeForcedEventLocked(env *Env) Event {
	if strings.TrimSpace(state.PendingEvent) == "" {
		return nil
	}
	id := state.PendingEvent
	env.Instruction = state.PendingInstruction
	env.Handles = append([]string(nil), state.PendingHandles...)
	state.PendingEvent = ""
	state.PendingInstruction = ""
	state.PendingHandles = nil
	saveStateLocked()
	event := eventByIDLocked(id)
	if event == nil {
		logger.Warn(Module, "[生活] 强制事件 %s 未注册，忽略本次强制触发", id)
		return nil
	}
	logger.Info(Module, "[生活] 强制事件优先，直接执行事件 %s", id)
	return event
}

func failActive(eventID string, err error) {
	record := failureRecord(eventID)
	text := failureActivity(eventID, err)
	mu.Lock()
	if state.LastRecords == nil {
		state.LastRecords = map[string]string{}
	}
	state.LastRecords[eventID] = record
	state.Active = nil
	saveStateLocked()
	mu.Unlock()
	setActivity(eventID, text)
	logger.Warn(Module, "[生活] 事件 %s 失败，已按「%s」记录: %v", eventID, record, err)
}

func failureRecord(eventID string) string {
	switch eventID {
	case "forum":
		return "逛了论坛（未完成）"
	case "watch":
		return "看视频没看成（未完成）"
	case "storyboard":
		return "想演绎一段故事（未完成）"
	case "diary":
		return "日记没写成（未完成）"
	case "speak":
		return "想说句话，但没说出来（未完成）"
	default:
		return "发呆中"
	}
}

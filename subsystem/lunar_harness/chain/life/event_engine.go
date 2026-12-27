package life

// event_engine.go 生活事件的触发、阶段推进、昼夜与跨日约束、心情联动。
//
// 设计要点：
//   - 只有生活链的空闲 Tick 才触发事件；真实用户回合永远不触发。
//   - 每次触发先看上一轮事件：未完成就继续推进一个步骤；已完成（或没有）
//     就随机选一个与当前昼夜兼容的主题，交给「生活规划」智能体深度设计新事件。
//   - 每个完整事件 4-16 步；每次触发只步进一个步骤，直到事件完成。
//   - 事件不可跨自然日：日切时丢弃昨日未完成事件，次日必须重新设计新事件。
//   - 严格昼夜：夜晚不执行白天步骤，白天不执行夜晚步骤。
//   - 步骤的 mood_effects 直接推动对应人物的心情，保证剧情与情绪方向一致。
//   - 整组事件完成后随机指定一位人格写日记（仅传事件纲要作为临时运行时消息）。

import (
	"context"
	"math/rand"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/agents/LifePlanner"
	"LunarSubsystem/LunarHarness/engine/emotion"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

const (
	// BaseEventChance 生活事件每次触发的基准概率；对应不触发概率 0.66。
	BaseEventChance = 0.34
	// BaseNoEventChance 基准不触发概率。
	BaseNoEventChance = 1 - BaseEventChance

	// eventDailySoftCap 每日软上限：超过后触发概率下调。
	eventDailySoftCap = 10
	// eventDailyHardCap 每日硬上限：不再触发新步骤。
	eventDailyHardCap = 16

	// eventHistoryLimit 近期事件标题保留条数，用于避免短期重复主题。
	eventHistoryLimit = 48

	// stepRoundsMin / stepRoundsMax 每个事件步骤触发的对话轮数（固定 6 轮一波）。
	stepRoundsMin = 6
	stepRoundsMax = 6

	// diaryMaxAttempts 日记任务最大尝试次数。
	diaryMaxAttempts = 3

	// plannerRetryDelay 生活规划失败后的重试间隔。
	plannerRetryDelay = 2 * time.Minute
)

// 测试可替换的随机源。
var (
	eventRandFloat = rand.Float64
	eventRandInt   = rand.Intn
	// resumePending 启动时发现未演完的步骤后置位，由下一次满足昼夜条件的 Tick 续演。
	resumePending bool
)

// plannerHook 生活事件设计入口；测试可替换。
var plannerHook = LifePlanner.Plan

// moodNudgeHook 心情推动入口；测试可替换。
var moodNudgeHook = func(persona, label string, strength float64, reason string) bool {
	return emotion.NudgeMoodWithReason(persona, label, strength, reason)
}

// flushEventState 把人格回合里累积的事件状态同步写入磁盘。
func flushEventState() {
	mu.Lock()
	defer mu.Unlock()
	if eventStateDirty {
		saveStateLocked()
	}
}

// EventOdds 返回基础触发 / 不触发概率。
func EventOdds() (trigger, noTrigger float64) {
	return BaseEventChance, BaseNoEventChance
}

// NextEventTurn 检查上一轮事件状态并推进一次生活事件。
//
// 返回 nil 表示本次不触发（闸门未通过、规划失败或昼夜不匹配）。
// 规划调用在锁外执行，避免阻塞状态读写；该函数由生活 Tick 的异步步骤调用。
func NextEventTurn(ctx context.Context, now time.Time) *EventTurn {
	if ctx == nil {
		ctx = context.Background()
	}
	mu.Lock()
	dayChanged := ensureEventDayLocked(now)
	if dayChanged {
		resumePending = false
	}
	// 重启后若上一次事件步骤只演到一半，优先按原步骤、原气泡续演剩余轮次。
	if resumePending {
		turn, ok := resumeActiveLocked(now)
		if ok {
			resumePending = false
			saveStateLocked()
			mu.Unlock()
			return turn
		}
		if dayChanged {
			saveStateLocked()
		}
		mu.Unlock()
		return nil
	}
	if !randomGateLocked(now) {
		if dayChanged {
			saveStateLocked()
		}
		mu.Unlock()
		return nil
	}
	if state.Event.Active != nil && state.Event.Active.Day == state.Event.Day && !state.Event.Active.Completed {
		turn, effects, ok := advanceActiveLocked(now)
		if !ok {
			if dayChanged {
				saveStateLocked()
			}
			mu.Unlock()
			return nil
		}
		saveStateLocked()
		mu.Unlock()
		applyMoodEffects(effects)
		return turn
	}

	theme, ok := pickTheme(now, state.Event.History, eventRandInt)
	if !ok {
		if dayChanged {
			saveStateLocked()
		}
		mu.Unlock()
		return nil
	}
	recent := recentEventTitlesLocked()
	day := state.Event.Day
	mu.Unlock()

	req := LifePlanner.Request{
		Theme:        theme.Title + "：" + theme.Hint,
		Period:       LifePlanner.PeriodOf(now.Hour()),
		Date:         now.Format("2006-01-02"),
		Weekday:      weekdayLabel(now),
		Clock:        now.Format("15:04"),
		RecentTitles: recent,
	}
	plan, err := plannerHook(ctx, req)
	if err != nil {
		logger.Warn(Module, "[生活事件] 生活规划失败（主题：%s），稍后重试: %v", theme.Title, err)
		mu.Lock()
		state.Event.NextEarliest = now.Add(plannerRetryDelay).Unix()
		saveStateLocked()
		mu.Unlock()
		return nil
	}
	plan.Normalize()
	if err := plan.Validate(req.Period); err != nil {
		logger.Warn(Module, "[生活事件] 生活规划方案无效（主题：%s）: %v", theme.Title, err)
		mu.Lock()
		state.Event.NextEarliest = now.Add(plannerRetryDelay).Unix()
		saveStateLocked()
		mu.Unlock()
		return nil
	}

	mu.Lock()
	state.Event.Active = &ActiveEvent{
		Day:       day,
		Plan:      plan,
		CreatedAt: now.Unix(),
	}
	turn, effects, ok := advanceActiveLocked(now)
	if !ok {
		saveStateLocked()
		mu.Unlock()
		return nil
	}
	saveStateLocked()
	mu.Unlock()
	applyMoodEffects(effects)
	return turn
}

// advanceActiveLocked 把当前事件推进一个步骤；调用方需持有锁。
func advanceActiveLocked(now time.Time) (*EventTurn, []LifePlanner.MoodEffect, bool) {
	active := state.Event.Active
	if active == nil || active.Completed || active.Day != state.Event.Day {
		return nil, nil, false
	}
	steps := active.Plan.Steps
	if active.CompletedSteps < 0 || active.CompletedSteps >= len(steps) {
		active.Completed = true
		return nil, nil, false
	}
	step := steps[active.CompletedSteps]
	period := LifePlanner.PeriodOf(now.Hour())
	if step.TimeOfDay != LifePlanner.PeriodAny && step.TimeOfDay != period {
		logger.Info(Module, "[生活事件] 步骤「%s」设定为%s，当前为%s，本轮不推进",
			step.Title, periodLabel(step.TimeOfDay), periodLabel(period))
		return nil, nil, false
	}
	index := active.CompletedSteps
	active.CompletedSteps++
	rounds := len(step.Beats)
	if rounds < 1 {
		rounds = stepRoundsMin
	}
	// 一波事件固定 6 轮：先手、后手、先手回应、后手回应、先手补充、后手补充。
	if rounds != 6 {
		rounds = 6
	}
	active.StepIndex = index
	active.StepRound = 1
	active.StepRounds = rounds
	if active.CompletedSteps >= len(steps) {
		active.Completed = true
		state.Event.PendingDiary = &DiaryTask{
			Day:       state.Event.Day,
			Persona:   randomPersonaLocked(),
			Outline:   active.Plan.Outline,
			CreatedAt: now.Unix(),
		}
	}

	state.Event.CountToday++
	state.Event.LastAt = now.Unix()
	state.Event.NextEarliest = now.Add(time.Duration(12+eventRandInt(17)) * time.Minute).Unix()
	state.Event.LastTitle = step.Title
	state.Event.LastLead = step.Plot
	state.Event.History = append(state.Event.History, active.Plan.Title)
	if len(state.Event.History) > eventHistoryLimit {
		state.Event.History = state.Event.History[len(state.Event.History)-eventHistoryLimit:]
	}

	opener := randomPersonaLocked()
	bubble := stepSceneText(active.Plan, step, index, len(steps), now)
	active.StepOpener = opener
	active.StepBubble = bubble
	beat := stepBeatText(active.Plan, step, index, len(steps), 1, rounds, now, opener)
	return &EventTurn{Opener: opener, Bubble: bubble, Content: beat, Rounds: rounds, Round: 1}, step.MoodEffects, true
}

// resumeActiveLocked 续演一个尚未走完的事件步骤（重启或会话中断后）。
// 返回 false 表示当前没有可续演步骤，或步骤昼夜与当前时段不符。
func resumeActiveLocked(now time.Time) (*EventTurn, bool) {
	active := state.Event.Active
	if active == nil || active.Completed || active.Day != state.Event.Day {
		return nil, false
	}
	if active.StepRounds <= 0 || active.StepRound < 1 || active.StepRound >= active.StepRounds {
		return nil, false
	}
	if active.StepIndex < 0 || active.StepIndex >= len(active.Plan.Steps) {
		return nil, false
	}
	step := active.Plan.Steps[active.StepIndex]
	period := LifePlanner.PeriodOf(now.Hour())
	if step.TimeOfDay != LifePlanner.PeriodAny && step.TimeOfDay != period {
		logger.Info(Module, "[生活事件] 未完成步骤「%s」需在%s续演，当前为%s，暂缓",
			step.Title, periodLabel(step.TimeOfDay), periodLabel(period))
		return nil, false
	}
	opener := active.StepOpener
	if opener != agentinfo.PersonaLunar && opener != agentinfo.PersonaCrystal {
		opener = randomPersonaLocked()
		active.StepOpener = opener
	}
	round := active.StepRound
	speaker := opener
	if round%2 == 0 {
		speaker = agentinfo.PersonaCrystal
		if opener == agentinfo.PersonaCrystal {
			speaker = agentinfo.PersonaLunar
		}
	}
	bubble := active.StepBubble
	if strings.TrimSpace(bubble) == "" {
		bubble = stepSceneText(active.Plan, step, active.StepIndex, len(active.Plan.Steps), now)
		active.StepBubble = bubble
	}
	beat := stepBeatText(active.Plan, step, active.StepIndex, len(active.Plan.Steps),
		round, active.StepRounds, now, speaker)
	return &EventTurn{
		Opener:  speaker,
		Bubble:  bubble,
		Content: beat,
		Rounds:  active.StepRounds - round + 1,
		Round:   round,
	}, true
}

// NextRoundCard 为当前步骤的下一轮对话生成舞台卡。
//
// 仅在当前自然日有未完成事件、且当前步骤还有后续轮次时返回；每次调用推进一轮。
func NextRoundCard(now time.Time, speaker string) *EventTurn {
	mu.Lock()
	defer mu.Unlock()
	active := state.Event.Active
	if active == nil || active.Completed || active.Day != state.Event.Day {
		return nil
	}
	if active.StepIndex < 0 || active.StepIndex >= len(active.Plan.Steps) {
		return nil
	}
	if active.StepRound < 1 || active.StepRound >= active.StepRounds {
		return nil
	}
	step := active.Plan.Steps[active.StepIndex]
	if active.StepRound >= len(step.Beats) {
		return nil
	}
	active.StepRound++
	content := stepBeatText(active.Plan, step, active.StepIndex, len(active.Plan.Steps),
		active.StepRound, active.StepRounds, now, speaker)
	saveStateLocked()
	return &EventTurn{
		Opener:  speaker,
		Content: content,
		Rounds:  active.StepRounds,
		Round:   active.StepRound,
	}
}

// applyMoodEffects 按步骤设计推动对应人物的心情。
func applyMoodEffects(effects []LifePlanner.MoodEffect) {
	if len(effects) == 0 {
		return
	}
	hook := moodNudgeHook
	if hook == nil {
		return
	}
	for _, effect := range effects {
		persona := LifePlanner.PersonaID(effect.Character)
		if persona == "" {
			continue
		}
		if hook(persona, effect.Mood, effect.Strength, effect.Reason) {
			logger.Info(Module, "[生活事件] %s 心情因「%s」向「%s」偏移 %.2f",
				effect.Character, effect.Reason, effect.Mood, effect.Strength)
		}
	}
}

// ensureEventDayLocked 跨自然日时重置当日计数并丢弃昨日未完成事件。
func ensureEventDayLocked(now time.Time) bool {
	day := now.Format("2006-01-02")
	if state.Event.Day == day {
		return false
	}
	if state.Event.Active != nil && state.Event.Active.Day != day {
		if !state.Event.Active.Completed {
			logger.Info(Module, "[生活事件] 昨日事件「%s」未完成，按跨日规则丢弃", state.Event.Active.Plan.Title)
		}
		state.Event.Active = nil
	}
	state.Event.Day = day
	state.Event.CountToday = 0
	return true
}

// randomGateLocked 每日上限、最短间隔与概率掷点。
func randomGateLocked(now time.Time) bool {
	if state.Event.CountToday >= eventDailyHardCap {
		return false
	}
	if now.Unix() < state.Event.NextEarliest {
		return false
	}
	chance := eventChanceAfterSilence(state.Event.LastAt, now)
	if state.Event.CountToday >= eventDailySoftCap {
		chance *= 0.45
	}
	return eventRandFloat() < chance
}

// eventChanceAfterSilence 安静越久越容易触发，但始终保留不触发空间。
func eventChanceAfterSilence(lastAt int64, now time.Time) float64 {
	if lastAt <= 0 {
		return BaseEventChance
	}
	silent := now.Sub(time.Unix(lastAt, 0))
	switch {
	case silent < 20*time.Minute:
		return 0.08
	case silent < 40*time.Minute:
		return 0.18
	case silent < 75*time.Minute:
		return 0.30
	case silent < 150*time.Minute:
		return 0.44
	default:
		return 0.55
	}
}

// randomPersonaLocked 在月华与琉璃之间随机选一位；调用方需持有锁。
func randomPersonaLocked() string {
	if eventRandInt(2) == 0 {
		return agentinfo.PersonaLunar
	}
	return agentinfo.PersonaCrystal
}

// recentEventTitlesLocked 最近发生过的生活事件标题。
func recentEventTitlesLocked() []string {
	start := len(state.Event.History) - 8
	if start < 0 {
		start = 0
	}
	return append([]string(nil), state.Event.History[start:]...)
}

// PendingDiaryTask 读取待生成的日记任务。
func PendingDiaryTask() (DiaryTask, bool) {
	mu.Lock()
	defer mu.Unlock()
	if state.Event.PendingDiary == nil {
		return DiaryTask{}, false
	}
	return *state.Event.PendingDiary, true
}

// CompleteDiaryTask 日记已入队，清除待办。
func CompleteDiaryTask(persona string) {
	mu.Lock()
	defer mu.Unlock()
	if state.Event.PendingDiary == nil {
		return
	}
	if persona != "" && state.Event.PendingDiary.Persona != persona {
		return
	}
	state.Event.PendingDiary = nil
	saveStateLocked()
}

// FailDiaryTask 日记入队失败：累计尝试次数，超过上限后放弃。
func FailDiaryTask(persona string) {
	mu.Lock()
	defer mu.Unlock()
	task := state.Event.PendingDiary
	if task == nil || (persona != "" && task.Persona != persona) {
		return
	}
	task.Attempts++
	if task.Attempts >= diaryMaxAttempts {
		logger.Warn(Module, "[生活事件] 日记生成连续 %d 次失败，放弃本次日记", task.Attempts)
		state.Event.PendingDiary = nil
	}
	saveStateLocked()
}

func periodLabel(period string) string {
	switch period {
	case LifePlanner.PeriodNight:
		return "夜晚"
	case LifePlanner.PeriodAny:
		return "通用"
	default:
		return "白天"
	}
}

func weekdayLabel(now time.Time) string {
	names := [...]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}
	return names[int(now.Weekday())]
}

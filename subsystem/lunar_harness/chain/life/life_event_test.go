package life

// life_event_test.go 生活事件步骤推进、跨日、昼夜约束、主题池与日记任务回归用例。

import (
	"context"
	"strings"
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/agents/LifePlanner"
	"LunarSubsystem/LunarHarness/internal/testenv"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

func resetState(t *testing.T) {
	t.Helper()
	flushEventState()
	testenv.Isolate(t)
	mu.Lock()
	state = State{Version: 1}
	eventStateDirty = false
	resumePending = false
	mu.Unlock()
}

func eventLocalTime(year int, month time.Month, day, hour, minute int) time.Time {
	return time.Date(year, month, day, hour, minute, 0, 0, time.Local)
}

func testPlan(period string, steps int) LifePlanner.EventPlan {
	plan := LifePlanner.EventPlan{
		Theme:      "整理旧物",
		Title:      "整理旧箱子",
		Outline:    "月华和琉璃一起翻出旧箱子，整理里面的旧物，最后把箱子收好。",
		Start:      "翻出旧箱子",
		Process:    "整理旧物并回忆往事",
		Ending:     "把箱子收好",
		Location:   "书房",
		Characters: []string{LifePlanner.CharacterLunar, LifePlanner.CharacterCrystal},
		Reward:     "找回了旧照片",
		Cost:       "花了一下午",
	}
	for i := range steps {
		stage := "经过"
		switch i {
		case 0:
			stage = "开始"
		case steps - 1:
			stage = "结尾"
		}
		plan.Steps = append(plan.Steps, LifePlanner.EventStep{
			Stage:      stage,
			Title:      "步骤",
			TimeOfDay:  period,
			Location:   "书房",
			Characters: []string{LifePlanner.CharacterLunar, LifePlanner.CharacterCrystal},
			Plot:       "翻出一件旧物",
			Action:     "把旧物摆在桌上",
			Incident:   "发现一张旧照片",
			MoodEffects: []LifePlanner.MoodEffect{{
				Character: LifePlanner.CharacterLunar,
				Mood:      "开心",
				Strength:  0.2,
				Reason:    "找到了珍贵的回忆",
			}},
			Beats: []LifePlanner.EventBeat{
				{Focus: "先手", Goal: "提出先整理哪一格", Detail: "旧箱子的铜扣有点生锈", Turn: "箱子底层压着一张旧照片", EndState: "两人决定先看照片"},
				{Focus: "后手", Goal: "辨认照片里的地点", Detail: "照片背面写着模糊的日期", Turn: "发现日期和印象里对不上", EndState: "两人约定一起查旧相册"},
				{Focus: "先手", Goal: "回应日期对不上的疑问", Detail: "旧相册封面写着年份", Turn: "相册里夹着另一张同日的照片", EndState: "线索指向同一段旧事"},
				{Focus: "后手", Goal: "再回应并补一个猜测", Detail: "照片边角有相同的折痕", Turn: "猜测被相册里的字迹支持", EndState: "两人决定先按年份整理"},
				{Focus: "先手", Goal: "补充被忽略的细节", Detail: "照片背面还有半行铅笔字", Turn: "半行字指向一个没听说过的名字", EndState: "留下名字的悬念"},
				{Focus: "后手", Goal: "收束这一拍并留钩子", Detail: "把照片夹进透明袋收好", Turn: "箱子角落还藏着一枚钥匙", EndState: "留下钥匙来历的悬念"},
			},
		})
	}
	return plan
}

func stubEventRandom(t *testing.T, floatValue float64, intValue int) {
	t.Helper()
	oldFloat, oldInt := eventRandFloat, eventRandInt
	eventRandFloat = func() float64 { return floatValue }
	eventRandInt = func(n int) int {
		if n <= 0 {
			return 0
		}
		return intValue % n
	}
	t.Cleanup(func() {
		eventRandFloat = oldFloat
		eventRandInt = oldInt
	})
}

func TestEventOddsKeepBaseNoEventChance(t *testing.T) {
	trigger, noTrigger := EventOdds()
	if trigger != BaseEventChance || noTrigger != BaseNoEventChance {
		t.Fatalf("概率口径错误：trigger=%v noTrigger=%v", trigger, noTrigger)
	}
	if noTrigger != 0.66 {
		t.Fatalf("基础不触发概率应为 0.66，实际 %v", noTrigger)
	}
}

func TestNextEventTurnAdvancesAndCompletes(t *testing.T) {
	resetState(t)
	stubEventRandom(t, 0.01, 0)
	plans := 0
	plannerHook = func(_ context.Context, req LifePlanner.Request) (LifePlanner.EventPlan, error) {
		plans++
		if req.Period != LifePlanner.PeriodDay {
			t.Fatalf("白天应请求 day 时段，实际 %q", req.Period)
		}
		return testPlan(LifePlanner.PeriodDay, 4), nil
	}
	t.Cleanup(func() { plannerHook = LifePlanner.Plan })
	oldMood := moodNudgeHook
	var nudged []string
	moodNudgeHook = func(persona, label string, strength float64, reason string) bool {
		nudged = append(nudged, persona+"/"+label+"/"+reason)
		return true
	}
	t.Cleanup(func() { moodNudgeHook = oldMood })

	now := eventLocalTime(2026, time.December, 12, 10, 0)
	for step := 1; step <= 4; step++ {
		turn := NextEventTurn(context.Background(), now.Add(time.Duration(step)*30*time.Minute))
		if turn == nil {
			t.Fatalf("第 %d 步应触发", step)
		}
		if turn.Opener != agentinfo.PersonaLunar && turn.Opener != agentinfo.PersonaCrystal {
			t.Fatalf("开场人格非法: %q", turn.Opener)
		}
		if turn.Rounds != 6 {
			t.Fatalf("每步对话轮数应固定为 6，实际 %d", turn.Rounds)
		}
		if !strings.Contains(turn.Bubble, "整理旧箱子") || !strings.Contains(turn.Bubble, "生活片段") {
			t.Fatalf("事件气泡缺少事件标题: %s", turn.Bubble)
		}
		if !strings.Contains(turn.Content, "整理旧箱子") {
			t.Fatalf("步骤节拍卡缺少事件标题: %s", turn.Content)
		}
	}
	if plans != 1 {
		t.Fatalf("同一事件只应设计一次，实际 %d 次", plans)
	}
	if len(nudged) != 4 {
		t.Fatalf("每一步都应推动心情，实际 %d 次", len(nudged))
	}
	mu.Lock()
	active := state.Event.Active
	mu.Unlock()
	if active == nil || !active.Completed {
		t.Fatalf("4 步后事件应完成: %+v", active)
	}
	task, ok := PendingDiaryTask()
	if !ok {
		t.Fatal("事件完成后应生成待写日记任务")
	}
	if task.Persona != agentinfo.PersonaLunar && task.Persona != agentinfo.PersonaCrystal {
		t.Fatalf("日记人格非法: %q", task.Persona)
	}
	if task.Outline == "" {
		t.Fatal("日记任务缺少事件纲要")
	}
}

func TestDayChangeDiscardsIncompleteEvent(t *testing.T) {
	resetState(t)
	stubEventRandom(t, 0.01, 0)
	plannerHook = func(_ context.Context, req LifePlanner.Request) (LifePlanner.EventPlan, error) {
		plan := testPlan(req.Period, 4)
		plan.Title = "事件-" + req.Date
		return plan, nil
	}
	t.Cleanup(func() { plannerHook = LifePlanner.Plan })

	day1 := eventLocalTime(2026, time.December, 12, 10, 0)
	if turn := NextEventTurn(context.Background(), day1); turn == nil {
		t.Fatal("第一天应触发事件")
	}
	mu.Lock()
	active1 := state.Event.Active
	mu.Unlock()
	if active1 == nil || active1.CompletedSteps != 1 {
		t.Fatalf("第一天应推进 1 步: %+v", active1)
	}

	day2 := eventLocalTime(2026, time.December, 13, 10, 0)
	turn := NextEventTurn(context.Background(), day2)
	if turn == nil {
		t.Fatal("次日应重新设计并触发全新事件")
	}
	mu.Lock()
	active2 := state.Event.Active
	count := state.Event.CountToday
	mu.Unlock()
	if active2 == nil || active2.Plan.Title != "事件-2026-12-13" {
		t.Fatalf("次日应生成新事件，不得继续昨日事件: %+v", active2)
	}
	if active2.CompletedSteps != 1 || count != 1 {
		t.Fatalf("次日应从头推进第 1 步且计数重置: steps=%d count=%d", active2.CompletedSteps, count)
	}
}

func TestNightStepNotExecutedInDaytime(t *testing.T) {
	resetState(t)
	stubEventRandom(t, 0.01, 0)
	mu.Lock()
	state.Event.Day = "2026-12-12"
	state.Event.Active = &ActiveEvent{
		Day:       "2026-12-12",
		Plan:      testPlan(LifePlanner.PeriodNight, 4),
		CreatedAt: eventLocalTime(2026, time.December, 12, 20, 0).Unix(),
	}
	mu.Unlock()

	day := eventLocalTime(2026, time.December, 12, 10, 0)
	if turn := NextEventTurn(context.Background(), day); turn != nil {
		t.Fatalf("白天不应执行夜晚事件: %+v", turn)
	}
	mu.Lock()
	steps := state.Event.Active.CompletedSteps
	mu.Unlock()
	if steps != 0 {
		t.Fatalf("时段不匹配不应推进步骤，实际 %d", steps)
	}

	night := eventLocalTime(2026, time.December, 12, 21, 0)
	if turn := NextEventTurn(context.Background(), night); turn == nil {
		t.Fatal("夜晚应推进夜晚事件")
	}
}

func TestThemePoolExcludesMealAndLateNight(t *testing.T) {
	forbidden := []string{"早餐", "午餐", "晚餐", "饭点", "点心", "夜宵", "睡前", "深夜", "熬夜", "床上"}
	for _, theme := range lifeThemes {
		for _, word := range forbidden {
			if strings.Contains(theme.Title, word) || strings.Contains(theme.Hint, word) {
				t.Fatalf("主题池不应包含饭点或深夜主题: %s / %s", theme.Title, theme.Hint)
			}
		}
		if theme.Period != LifePlanner.PeriodDay && theme.Period != LifePlanner.PeriodNight && theme.Period != "any" {
			t.Fatalf("主题时段非法: %+v", theme)
		}
	}
	dayTheme, ok := pickTheme(eventLocalTime(2026, time.December, 12, 10, 0), nil, func(int) int { return 0 })
	if !ok || (dayTheme.Period != LifePlanner.PeriodDay && dayTheme.Period != "any") {
		t.Fatalf("白天应抽到白天或通用主题: %+v", dayTheme)
	}
	nightTheme, ok := pickTheme(eventLocalTime(2026, time.December, 12, 22, 0), nil, func(int) int { return 0 })
	if !ok || (nightTheme.Period != LifePlanner.PeriodNight && nightTheme.Period != "any") {
		t.Fatalf("夜晚应抽到夜晚或通用主题: %+v", nightTheme)
	}
}

func TestNextRoundCardAdvancesBeatsAndStops(t *testing.T) {
	resetState(t)
	stubEventRandom(t, 0.01, 0)
	plannerHook = func(_ context.Context, req LifePlanner.Request) (LifePlanner.EventPlan, error) {
		return testPlan(req.Period, 4), nil
	}
	t.Cleanup(func() { plannerHook = LifePlanner.Plan })

	now := eventLocalTime(2026, time.December, 12, 10, 0)
	turn := NextEventTurn(context.Background(), now)
	if turn == nil {
		t.Fatal("应触发第一步")
	}
	if turn.Rounds != 6 || turn.Round != 1 {
		t.Fatalf("步骤轮数应固定为 6，实际 rounds=%d round=%d", turn.Rounds, turn.Round)
	}
	if !strings.Contains(turn.Bubble, "生活片段") || !strings.Contains(turn.Bubble, "行动：") {
		t.Fatalf("事件气泡缺少场景上下文:\n%s", turn.Bubble)
	}
	if !strings.Contains(turn.Content, "本轮目标") || !strings.Contains(turn.Content, "先手") {
		t.Fatalf("首轮节拍卡缺少本轮节拍:\n%s", turn.Content)
	}
	round2 := NextRoundCard(now.Add(time.Minute), agentinfo.PersonaCrystal)
	if round2 == nil || round2.Round != 2 || !strings.Contains(round2.Content, "第 2/6 轮") || !strings.Contains(round2.Content, "后手") {
		t.Fatalf("第二轮节拍卡异常: %+v", round2)
	}
	round6 := (*EventTurn)(nil)
	for i := 3; i <= 6; i++ {
		speaker := agentinfo.PersonaLunar
		if i%2 == 0 {
			speaker = agentinfo.PersonaCrystal
		}
		next := NextRoundCard(now.Add(time.Duration(i-1)*time.Minute), speaker)
		if next == nil || next.Round != i {
			t.Fatalf("第 %d 轮节拍卡异常: %+v", i, next)
		}
		round6 = next
	}
	if !strings.Contains(round6.Content, "最后一拍") {
		t.Fatalf("第六轮应提示收束: %+v", round6)
	}
	if extra := NextRoundCard(now.Add(7*time.Minute), agentinfo.PersonaCrystal); extra != nil {
		t.Fatalf("轮次耗尽后不应再生成节拍卡: %+v", extra)
	}
}

func TestResumeIncompleteStepAfterRestart(t *testing.T) {
	resetState(t)
	stubEventRandom(t, 0.01, 0)
	plannerHook = func(_ context.Context, req LifePlanner.Request) (LifePlanner.EventPlan, error) {
		return testPlan(req.Period, 4), nil
	}
	t.Cleanup(func() { plannerHook = LifePlanner.Plan })

	now := eventLocalTime(2026, time.December, 12, 10, 0)
	if turn := NextEventTurn(context.Background(), now); turn == nil {
		t.Fatal("应触发第一步")
	}
	mu.Lock()
	state.Event.Active.StepRound = 3
	state.Event.Active.StepOpener = agentinfo.PersonaLunar
	state.Event.Active.StepBubble = "生活片段 · 续演测试气泡"
	saveStateLocked()
	resumePending = true
	mu.Unlock()

	resumed := NextEventTurn(context.Background(), now.Add(30*time.Minute))
	if resumed == nil {
		t.Fatal("重启后应续演未完成步骤")
	}
	if resumed.Round != 3 || resumed.Rounds != 4 || resumed.Opener != agentinfo.PersonaLunar {
		t.Fatalf("续演轮次/开场者异常: %+v", resumed)
	}
	if resumed.Bubble != "生活片段 · 续演测试气泡" || !strings.Contains(resumed.Content, "第 3/6 轮") {
		t.Fatalf("续演应复用原气泡并给出当前轮节拍: bubble=%q content=%q", resumed.Bubble, resumed.Content)
	}
	mu.Lock()
	pending := resumePending
	mu.Unlock()
	if pending {
		t.Fatal("续演后应清除启动续演标记")
	}
	next := NextRoundCard(now.Add(31*time.Minute), agentinfo.PersonaCrystal)
	if next == nil || next.Round != 4 {
		t.Fatalf("续演后应能继续推进到第 4 轮: %+v", next)
	}
}

func TestAnyPeriodStepAllowedAtNight(t *testing.T) {
	resetState(t)
	stubEventRandom(t, 0.01, 0)
	mu.Lock()
	state.Event.Day = "2026-12-12"
	plan := testPlan(LifePlanner.PeriodAny, 4)
	state.Event.Active = &ActiveEvent{
		Day:       "2026-12-12",
		Plan:      plan,
		CreatedAt: eventLocalTime(2026, time.December, 12, 15, 0).Unix(),
	}
	mu.Unlock()

	if turn := NextEventTurn(context.Background(), eventLocalTime(2026, time.December, 12, 20, 0)); turn == nil {
		t.Fatal("通用时段步骤在夜晚也应允许推进")
	}
}

func TestTopicContinuationChance(t *testing.T) {
	resetState(t)
	now := eventLocalTime(2026, time.December, 12, 10, 50)
	stubEventRandom(t, 0.1, 0)

	if topic := MaybeTopicContinuation(now, agentinfo.PersonaLunar, agentinfo.PersonaCrystal); topic != nil {
		t.Fatalf("没有上一轮话题时不应延续: %+v", topic)
	}
	mu.Lock()
	state.Event.Day = now.Format("2006-01-02")
	state.Event.LastAt = now.Add(-10 * time.Minute).Unix()
	state.Event.LastTitle = "整理旧箱子"
	state.Event.LastLead = "翻出一张旧照片。"
	count := state.Event.CountToday
	mu.Unlock()

	topic := MaybeTopicContinuation(now, agentinfo.PersonaLunar, agentinfo.PersonaCrystal)
	if topic == nil {
		t.Fatal("0.10 应触发话题延续")
	}
	if !strings.Contains(topic.ContextText(), "整理旧箱子") {
		t.Fatalf("新鲜事件应作为话题参考:\n%s", topic.ContextText())
	}
	mu.Lock()
	if state.Event.CountToday != count {
		t.Fatalf("话题延续不应计入事件次数：%d → %d", count, state.Event.CountToday)
	}
	mu.Unlock()
	if topic := MaybeTopicContinuation(now.Add(5*time.Minute), agentinfo.PersonaLunar, agentinfo.PersonaCrystal); topic != nil {
		t.Fatalf("冷却内不应重复话题延续: %+v", topic)
	}
}

func TestStepTriggersEventTurnOrDiary(t *testing.T) {
	resetState(t)
	previousIdle := idleHook
	previousMood := moodStepHook
	previousAffection := affectionStepHook
	previousDaily := dailyMoodStepHook
	previousEvent := eventTurnHook
	previousDiary := diaryHook
	moodStepHook = nil
	affectionStepHook = nil
	dailyMoodStepHook = nil
	idleHook = nil
	eventTurnHook = nil
	diaryHook = nil
	t.Cleanup(func() {
		idleHook = previousIdle
		moodStepHook = previousMood
		affectionStepHook = previousAffection
		dailyMoodStepHook = previousDaily
		eventTurnHook = previousEvent
		diaryHook = previousDiary
	})

	// 无事件（0.99 不触发）时按交替顺序唤醒。
	stubEventRandom(t, 0.99, 0)
	woken := make([]string, 0, 2)
	idleHook = func(persona string) { woken = append(woken, persona) }
	if err := Step(context.Background()); err != nil {
		t.Fatalf("生活 Tick 不应报错: %v", err)
	}
	if err := Step(context.Background()); err != nil {
		t.Fatalf("生活 Tick 不应报错: %v", err)
	}
	if len(woken) != 2 || woken[0] != agentinfo.PersonaLunar || woken[1] != agentinfo.PersonaCrystal {
		t.Fatalf("应按月华 → 琉璃顺序唤醒，实际 %v", woken)
	}

	// 有待写日记时优先交给日记钩子，且不再唤醒空闲人格。
	resetState(t)
	moodStepHook = nil
	affectionStepHook = nil
	dailyMoodStepHook = nil
	idleHook = nil
	eventTurnHook = nil
	mu.Lock()
	state.Event.PendingDiary = &DiaryTask{Day: "2026-12-12", Persona: agentinfo.PersonaCrystal, Outline: "纲要"}
	mu.Unlock()
	var gotPersona, gotOutline string
	diaryHook = func(persona, outline string) bool {
		gotPersona, gotOutline = persona, outline
		return true
	}
	if err := Step(context.Background()); err != nil {
		t.Fatalf("生活 Tick 不应报错: %v", err)
	}
	if gotPersona != agentinfo.PersonaCrystal || gotOutline != "纲要" {
		t.Fatalf("日记任务未正确交给人格: %q / %q", gotPersona, gotOutline)
	}
	if _, ok := PendingDiaryTask(); ok {
		t.Fatal("日记入队后应清除待办")
	}
}

func TestNextIdlePersonaAlternates(t *testing.T) {
	resetState(t)
	if got := nextIdlePersona(); got != agentinfo.PersonaLunar {
		t.Fatalf("首次应唤醒月华，实际 %s", got)
	}
	markWoke(time.Now(), agentinfo.PersonaLunar)
	if got := nextIdlePersona(); got != agentinfo.PersonaCrystal {
		t.Fatalf("月华之后应唤醒琉璃，实际 %s", got)
	}
	markWoke(time.Now(), agentinfo.PersonaCrystal)
	if got := nextIdlePersona(); got != agentinfo.PersonaLunar {
		t.Fatalf("琉璃之后应唤醒月华，实际 %s", got)
	}
}

func TestIdleThresholdFollowsTickInterval(t *testing.T) {
	mu.Lock()
	previous := tickInterval
	previousThreshold := idleThreshold
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		tickInterval = previous
		idleThreshold = previousThreshold
		mu.Unlock()
	})

	SetTickInterval(200 * time.Millisecond)
	if got, want := IdleThreshold(), int(idleActivation/(200*time.Millisecond)); got != want {
		t.Fatalf("200ms 间隔下阈值应为 %d，实际 %d", want, got)
	}
	SetTickInterval(time.Second)
	if got, want := IdleThreshold(), 900; got != want {
		t.Fatalf("1s 间隔下阈值应为 %d，实际 %d", want, got)
	}
}

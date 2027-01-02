package life

// life_event_test.go 事件驱动分支生活事件引擎的回归用例：
// 模板开场与未决决策续发、真实账本、状态结算、守卫与兜底、跨日与昼夜规则、
// 所有分支可达终点、日记账本以及 Step 调度优先级。

import (
	"context"
	"strings"
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/agents/LifePlanner"
	"LunarSubsystem/LunarHarness/engine/petstate"
	"LunarSubsystem/LunarHarness/internal/testenv"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

func resetState(t *testing.T) {
	t.Helper()
	flushEventState()
	testenv.Isolate(t)
	mu.Lock()
	state = State{Version: stateVersion}
	eventStateDirty = false
	clear(dispatchedDecisions)
	mu.Unlock()
	petstate.ResetForTest()
	t.Cleanup(func() {
		flushEventState()
		mu.Lock()
		state = State{Version: stateVersion}
		eventStateDirty = false
		clear(dispatchedDecisions)
		mu.Unlock()
		petstate.ResetForTest()
	})
}

func eventLocalTime(year int, month time.Month, day, hour, minute int) time.Time {
	return time.Date(year, month, day, hour, minute, 0, 0, time.Local)
}

// testBranchTemplate 返回一张覆盖所有校验约束的分支事件模板：
// 4 个决策节点 + 5 个结束节点；包含相对目标数值、星月币消费门槛与不同结局。
func testBranchTemplate(period string) LifePlanner.EventTemplate {
	return LifePlanner.EventTemplate{
		Theme:    "整理旧物",
		Title:    "傍晚的旧唱片机",
		Period:   period,
		Location: "书房",
		Premise:  "两人在书房整理旧箱子时发现一台落灰的旧唱片机，箱子里还压着旧唱片和明信片。",
		Start:    "arrival",
		Nodes: []LifePlanner.EventNode{
			{
				ID:        "arrival",
				Situation: "旧书箱摆在书房地板中央，铜扣生锈，旁边放着一把小撬棍。",
				Options: []LifePlanner.EventOption{
					{
						ID: "a1", Label: "先检查箱扣", Next: "inspect",
						Operation: "蹲下检查生锈的铜扣",
						Event:     "铜扣松了半圈，箱盖缝里透出一股旧纸味",
						Effects:   LifePlanner.EventEffects{Mood: map[string]int{"self": 2}, Satiety: map[string]int{"self": -2}},
					},
					{
						ID: "a2", Label: "直接掀开箱盖", Next: "inspect",
						Operation: "用力掀开箱盖",
						Event:     "箱盖弹开，里面的旧唱片和纸张散出一点灰尘",
						Effects:   LifePlanner.EventEffects{Mood: map[string]int{"self": 1, "other": 1}, Satiety: map[string]int{"self": -3}},
					},
					{
						ID: "a3", Label: "下楼买杯果茶再回来", Guard: &LifePlanner.EventGuard{MinCoins: 6}, Next: "tea",
						Operation: "去楼下小卖铺买了一瓶果茶再回来",
						Event:     "带着一瓶果茶回到书房，箱子还安静躺在原处",
						Effects:   LifePlanner.EventEffects{Coins: -6, Satiety: map[string]int{"self": 8}, Mood: map[string]int{"self": 2}},
					},
				},
			},
			{
				ID:        "inspect",
				Situation: "箱子里有旧唱片、一叠明信片和一台落灰的唱片机。",
				Options: []LifePlanner.EventOption{
					{
						ID: "b1", Label: "试着修唱片机", Next: "music",
						Operation: "擦净唱针，接通电源试转",
						Event:     "转盘慢慢转起来，唱针划过唱片发出沙沙声",
						Effects:   LifePlanner.EventEffects{Mood: map[string]int{"self": 4}, Satiety: map[string]int{"self": -3}},
					},
					{
						ID: "b2", Label: "翻看明信片", Next: "postcards",
						Operation: "逐张翻看旧明信片",
						Event:     "明信片背面写着多年前的旅行日期和几行字",
						Effects:   LifePlanner.EventEffects{Mood: map[string]int{"self": 2, "other": 2}, Satiety: map[string]int{"self": -2}},
					},
					{
						ID: "b3", Label: "招呼对方一起过来看", Next: "together",
						Operation: "扬声招呼对方过来",
						Event:     "对方闻声走过来，站在箱子旁低头看",
						Effects:   LifePlanner.EventEffects{Mood: map[string]int{"self": 1, "other": 3}, Satiety: map[string]int{"self": -1}},
					},
				},
			},
			{
				ID:        "tea",
				Situation: "桌角放着刚买回来的果茶，箱子还等着被打开。",
				Options: []LifePlanner.EventOption{
					{
						ID: "c1", Label: "喝完果茶再开箱", Next: "inspect",
						Operation: "喝了几口果茶，重新蹲回箱子前",
						Event:     "箱子里的旧物露出来，果茶的甜味留在桌边",
						Effects:   LifePlanner.EventEffects{Mood: map[string]int{"self": 1}, Satiety: map[string]int{"self": 4}},
					},
					{
						ID: "c2", Label: "把果茶递给对方", Next: "together",
						Operation: "把果茶递给对方",
						Event:     "对方接过果茶，凑过来看箱子里的东西",
						Effects:   LifePlanner.EventEffects{Mood: map[string]int{"self": 1, "other": 3}, Satiety: map[string]int{"other": 6}},
					},
				},
			},
			{
				ID:        "together",
				Situation: "两人围着旧箱子，唱片机和一叠明信片都摆在眼前。",
				Options: []LifePlanner.EventOption{
					{
						ID: "d1", Label: "一起试放那张唱片", Next: "end_music",
						Operation: "一起把无标唱片放上唱盘",
						Event:     "唱针落下，一段略带杂音的旋律在书房里慢慢响起来",
						Effects:   LifePlanner.EventEffects{Mood: map[string]int{"self": 4, "other": 4}, Satiety: map[string]int{"self": -2, "other": -1}},
					},
					{
						ID: "d2", Label: "把明信片分一分慢慢看", Next: "end_cards",
						Operation: "把明信片分成两摞递过去一半",
						Event:     "两人各自低头读着明信片上的旧字迹，偶尔念出一句",
						Effects:   LifePlanner.EventEffects{Mood: map[string]int{"self": 3, "other": 3}, Satiety: map[string]int{"self": -1}},
					},
					{
						ID: "d3", Label: "拍掉灰尘把箱子收好", Next: "end_tidy",
						Operation: "掸掉箱盖上的灰，把东西归回箱里",
						Event:     "箱子被重新扣好，推到书架旁边",
						Effects:   LifePlanner.EventEffects{Mood: map[string]int{"self": 1, "other": 1}, Satiety: map[string]int{"self": -1}},
					},
				},
			},
			{ID: "music", Terminal: true, Situation: "旧唱片在唱机上缓缓转着，书房里浮着轻微的沙沙声。"},
			{ID: "postcards", Terminal: true, Situation: "明信片摊在桌面，日期和字迹把两个人拉回很久以前的某个下午。"},
			{ID: "end_music", Terminal: true, Situation: "旋律放完，唱针轻轻抬起，窗外的天色已经暗了一点。"},
			{ID: "end_cards", Terminal: true, Situation: "明信片读到最后一张，两人把散开的纸页按日期理好。"},
			{ID: "end_tidy", Terminal: true, Situation: "旧箱子重新靠在书架边，地板上只剩一圈被挪开的灰尘印。"},
		},
	}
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

func usePlanner(t *testing.T, fn func(context.Context, LifePlanner.Request) (LifePlanner.EventTemplate, error)) {
	t.Helper()
	old := plannerHook
	plannerHook = fn
	t.Cleanup(func() { plannerHook = old })
}

func useMoodNudgeRecorder(t *testing.T) *[]moodNudgeCall {
	t.Helper()
	old := moodNudgeHook
	calls := make([]moodNudgeCall, 0, 4)
	moodNudgeHook = func(persona, label string, strength float64, reason string) bool {
		calls = append(calls, moodNudgeCall{Persona: persona, Label: label, Strength: strength, Reason: reason})
		return true
	}
	t.Cleanup(func() { moodNudgeHook = old })
	return &calls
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

func TestNextEventTurnStartsTemplateAndResumePending(t *testing.T) {
	resetState(t)
	stubEventRandom(t, 0.01, 0)
	nudges := useMoodNudgeRecorder(t)
	plans := 0
	usePlanner(t, func(_ context.Context, req LifePlanner.Request) (LifePlanner.EventTemplate, error) {
		plans++
		if req.Period != LifePlanner.PeriodDay {
			t.Fatalf("白天应请求 day 时段，实际 %q", req.Period)
		}
		return testBranchTemplate(LifePlanner.PeriodDay), nil
	})

	now := eventLocalTime(2026, time.December, 12, 10, 0)
	before := petstate.Snapshot(now)
	turn := NextEventTurn(context.Background(), now)
	if turn == nil {
		t.Fatal("应触发生活事件的首张决策卡")
	}
	if plans != 1 || turn.Step != 1 || turn.Actor != petstate.PersonaLunar || turn.DecisionID == "" {
		t.Fatalf("首张决策卡异常: plans=%d turn=%+v", plans, turn)
	}
	if !strings.Contains(turn.Bubble, "傍晚的旧唱片机") || !strings.Contains(turn.Bubble, "书房") {
		t.Fatalf("开场气泡缺少事件标题或地点:\n%s", turn.Bubble)
	}
	for _, want := range []string{"life_choose_action", "已执行操作", "已发生事件", "星月币：120 / 999", "[a1]", "[a2]", "[a3]"} {
		if !strings.Contains(turn.Decision, want) {
			t.Fatalf("决策卡缺少 %q:\n%s", want, turn.Decision)
		}
	}
	afterStart := petstate.Snapshot(now)
	if afterStart.Coins != before.Coins || afterStart.MoodOf(petstate.PersonaLunar) != before.MoodOf(petstate.PersonaLunar) ||
		afterStart.SatietyOf(petstate.PersonaLunar) != before.SatietyOf(petstate.PersonaLunar) {
		t.Fatalf("仅开场不应结算任何数值变化: before=%+v after=%+v", before, afterStart)
	}

	// 同一未决决策在人格回合处理中不应被生活 Tick 重复派发。
	if dup := NextEventTurn(context.Background(), now.Add(time.Second)); dup != nil {
		t.Fatalf("已派发未决决策不应重复生成: %+v", dup)
	}
	// 模拟重启：内存中的派发表为空，未决决策应原样重发且不消耗新步骤。
	mu.Lock()
	clear(dispatchedDecisions)
	countBefore := state.Event.CountToday
	mu.Unlock()
	resumed := NextEventTurn(context.Background(), now.Add(2*time.Second))
	if resumed == nil {
		t.Fatal("重启后应原样续发未决决策")
	}
	if resumed.DecisionID != turn.DecisionID || resumed.Bubble != "" || resumed.Step != 1 {
		t.Fatalf("续发决策结构异常: %+v", resumed)
	}
	mu.Lock()
	if state.Event.CountToday != countBefore {
		t.Fatalf("续发未决决策不应增加当日决策计数: %d → %d", countBefore, state.Event.CountToday)
	}
	mu.Unlock()

	// 非行动者与不存在的选项都不能落账，未决决策保持可重试。
	if _, err := ResolveDecision(turn.DecisionID, petstate.PersonaCrystal, "a1"); err == nil {
		t.Fatal("非行动者不应能替当前行动者做决定")
	}
	if _, err := ResolveDecision(turn.DecisionID, petstate.PersonaLunar, "not_exists"); err == nil {
		t.Fatal("不存在的 option_id 应被拒绝")
	}

	first, err := ResolveDecision(turn.DecisionID, petstate.PersonaLunar, "a3")
	if err != nil {
		t.Fatalf("合法选择应被接受: %v", err)
	}
	if first.Completed || first.OptionLabel != "下楼买杯果茶再回来" || !strings.Contains(first.Bubble, "去楼下小卖铺买了一瓶果茶再回来") {
		t.Fatalf("首步结果异常: %+v", first)
	}
	afterFirst := petstate.Snapshot(now)
	if afterFirst.Coins != 114 {
		t.Fatalf("消费 6 星月币后余额应为 114，实际 %d", afterFirst.Coins)
	}
	if afterFirst.SatietyOf(petstate.PersonaLunar) != 78 || afterFirst.MoodOf(petstate.PersonaLunar) != 62 {
		t.Fatalf("首步自我效果结算错误: satiety=%d mood=%d", afterFirst.SatietyOf(petstate.PersonaLunar), afterFirst.MoodOf(petstate.PersonaLunar))
	}
	if afterFirst.MoodOf(petstate.PersonaCrystal) != 60 || afterFirst.SatietyOf(petstate.PersonaCrystal) != 70 {
		t.Fatalf("仅 self 效果不应影响对方状态: %+v", afterFirst)
	}
	if len(*nudges) == 0 || (*nudges)[0].Persona != petstate.PersonaLunar || (*nudges)[0].Label != "满足" {
		t.Fatalf("心情变化应向情绪标签推动: %+v", *nudges)
	}
	mu.Lock()
	active := state.Event.Active
	if active == nil || active.NodeID != "tea" || len(active.Ledger) != 1 || active.Ledger[0].Operation != "去楼下小卖铺买了一瓶果茶再回来" {
		t.Fatalf("首步账本或节点推进异常: %+v", active)
	}
	if active.Ledger[0].MoodDelta[petstate.PersonaLunar] != 2 || active.Ledger[0].CoinsDelta != -6 {
		t.Fatalf("账本应记录实际生效的数值变化: %+v", active.Ledger[0])
	}
	mu.Unlock()

	// 第二步轮到另一位人格，决策卡带上真实账本，且不重复发开场气泡。
	time2 := now.Add(30 * time.Minute)
	secondTurn := NextEventTurn(context.Background(), time2)
	if secondTurn == nil {
		t.Fatal("间隔后应生成下一张决策卡")
	}
	if secondTurn.Actor != petstate.PersonaCrystal || secondTurn.Step != 2 || secondTurn.Bubble != "" {
		t.Fatalf("第二步决策卡异常: %+v", secondTurn)
	}
	for _, want := range []string{"第 1 步 月华：去楼下小卖铺买了一瓶果茶再回来", "第 1 步：带着一瓶果茶回到书房", "[c1]", "[c2]"} {
		if !strings.Contains(secondTurn.Decision, want) {
			t.Fatalf("第二步决策卡缺少真实账本或选项 %q:\n%s", want, secondTurn.Decision)
		}
	}
	if strings.Contains(secondTurn.Decision, "[a1]") {
		t.Fatalf("新一轮决策卡不应再出现上一节点的选项:\n%s", secondTurn.Decision)
	}
	second, err := ResolveDecision(secondTurn.DecisionID, petstate.PersonaCrystal, "c2")
	if err != nil || second.Completed {
		t.Fatalf("第二步结算异常: err=%v res=%+v", err, second)
	}
	afterSecond := petstate.Snapshot(time2)
	if afterSecond.MoodOf(petstate.PersonaCrystal) != 61 {
		t.Fatalf("琉璃自身心情应 +1，实际 %d", afterSecond.MoodOf(petstate.PersonaCrystal))
	}
	if afterSecond.MoodOf(petstate.PersonaLunar) != 65 || afterSecond.SatietyOf(petstate.PersonaLunar) != 84 {
		t.Fatalf("other 效果应作用到月华: mood=%d satiety=%d", afterSecond.MoodOf(petstate.PersonaLunar), afterSecond.SatietyOf(petstate.PersonaLunar))
	}

	time3 := time2.Add(30 * time.Minute)
	thirdTurn := NextEventTurn(context.Background(), time3)
	if thirdTurn == nil || thirdTurn.Actor != petstate.PersonaLunar || thirdTurn.Step != 3 {
		t.Fatalf("第三步应轮到月华: %+v", thirdTurn)
	}
	third, err := ResolveDecision(thirdTurn.DecisionID, petstate.PersonaLunar, "d1")
	if err != nil || !third.Completed {
		t.Fatalf("到达结束节点应完成事件: err=%v res=%+v", err, third)
	}
	if !strings.Contains(third.Bubble, "旋律放完") {
		t.Fatalf("结束步的结果气泡应带上收束场景:\n%s", third.Bubble)
	}
	afterThird := petstate.Snapshot(time3)
	if afterThird.MoodOf(petstate.PersonaLunar) != 69 || afterThird.MoodOf(petstate.PersonaCrystal) != 65 {
		t.Fatalf("第三步双向心情效果异常: lunar=%d crystal=%d", afterThird.MoodOf(petstate.PersonaLunar), afterThird.MoodOf(petstate.PersonaCrystal))
	}
	if afterThird.SatietyOf(petstate.PersonaLunar) != 82 || afterThird.SatietyOf(petstate.PersonaCrystal) != 69 {
		t.Fatalf("第三步双向饱食效果异常: lunar=%d crystal=%d", afterThird.SatietyOf(petstate.PersonaLunar), afterThird.SatietyOf(petstate.PersonaCrystal))
	}
	if _, err := ResolveDecision(thirdTurn.DecisionID, petstate.PersonaLunar, "d1"); err == nil {
		t.Fatal("已完成的决策不应能重复落账")
	}

	task, ok := PendingDiaryTask()
	if !ok {
		t.Fatal("事件完成后应生成日记任务")
	}
	for _, want := range []string{"事件：傍晚的旧唱片机", "去楼下小卖铺买了一瓶果茶再回来", "把果茶递给对方", "一起把无标唱片放上唱盘", "收束场景：旋律放完", "星月币-6"} {
		if !strings.Contains(task.Record, want) {
			t.Fatalf("日记账本记录缺少 %q:\n%s", want, task.Record)
		}
	}
	if plans != 1 {
		t.Fatalf("同一事件应只设计一次模板，实际调用 %d 次", plans)
	}
}

func TestGuardFiltersOptionsAndFallbackSelectsFromReply(t *testing.T) {
	resetState(t)
	stubEventRandom(t, 0.01, 0)
	useMoodNudgeRecorder(t)
	usePlanner(t, func(_ context.Context, req LifePlanner.Request) (LifePlanner.EventTemplate, error) {
		return testBranchTemplate(req.Period), nil
	})
	now := eventLocalTime(2026, time.December, 12, 10, 0)
	petstate.EnsureDaily(now) // 锁定当日自然日检测，避免快照时补发基础星月币
	petstate.AddCoins(-118, "test") // 初始 120 → 2，买不起 6 星月币的果茶
	turn := NextEventTurn(context.Background(), now)
	if turn == nil {
		t.Fatal("应触发生活事件")
	}
	if strings.Contains(turn.Decision, "[a3]") {
		t.Fatalf("余额不足时带门槛选项不应出现在决策卡:\n%s", turn.Decision)
	}
	if !strings.Contains(turn.Decision, "[a1]") || !strings.Contains(turn.Decision, "[a2]") || !strings.Contains(turn.Decision, "星月币：2 / 999") {
		t.Fatalf("决策卡应列出可用选项与真实余额:\n%s", turn.Decision)
	}

	res, err := ResolveDecisionFallback(turn.DecisionID, petstate.PersonaLunar, "我想直接掀开箱盖看看里面有什么")
	if err != nil {
		t.Fatalf("兜底选择不应报错: %v", err)
	}
	if res.OptionID != "a2" || !res.Fallback || res.OptionLabel != "直接掀开箱盖" {
		t.Fatalf("兜底应命中与回复最匹配的行动: %+v", res)
	}
	mu.Lock()
	entry := state.Event.Active.Ledger[0]
	mu.Unlock()
	if !entry.Fallback || entry.OptionID != "a2" {
		t.Fatalf("账本应记录兜底来源: %+v", entry)
	}
	after := petstate.Snapshot(now)
	if after.MoodOf(petstate.PersonaLunar) != 61 || after.MoodOf(petstate.PersonaCrystal) != 61 || after.SatietyOf(petstate.PersonaLunar) != 67 {
		t.Fatalf("相对目标效果结算异常: %+v", after)
	}
	// 兜底选择也要清除待决并通过派发保护防止重复。
	if dup := NextEventTurn(context.Background(), now.Add(time.Minute)); dup != nil {
		t.Fatalf("已落账事件不应立即重复派发: %+v", dup)
	}
}

func TestDayRolloverDiscardsOldEventAndStartsFresh(t *testing.T) {
	resetState(t)
	stubEventRandom(t, 0.01, 0)
	useMoodNudgeRecorder(t)
	plans := 0
	usePlanner(t, func(_ context.Context, req LifePlanner.Request) (LifePlanner.EventTemplate, error) {
		plans++
		return testBranchTemplate(req.Period), nil
	})
	day1 := eventLocalTime(2026, time.December, 12, 10, 0)
	turn := NextEventTurn(context.Background(), day1)
	if turn == nil {
		t.Fatal("第一天应触发事件")
	}
	if _, err := ResolveDecision(turn.DecisionID, petstate.PersonaLunar, "a1"); err != nil {
		t.Fatalf("第一步应落账: %v", err)
	}

	day2 := eventLocalTime(2026, time.December, 13, 10, 0)
	next := NextEventTurn(context.Background(), day2)
	if next == nil {
		t.Fatal("次日应开始新事件")
	}
	if plans != 2 || next.Step != 1 || next.Actor != petstate.PersonaLunar {
		t.Fatalf("跨日后应重新设计并从头开始: plans=%d turn=%+v", plans, next)
	}
	mu.Lock()
	active := state.Event.Active
	if state.Event.Day != "2026-12-13" || state.Event.CountToday != 1 {
		t.Fatalf("跨日状态重置异常: day=%s count=%d", state.Event.Day, state.Event.CountToday)
	}
	if active == nil || len(active.Ledger) != 0 || active.NodeID != "arrival" || active.Day != "2026-12-13" {
		t.Fatalf("新事件不应继承昨日账本与节点: %+v", active)
	}
	mu.Unlock()
}

func TestEventPeriodStrictAndAnyAllowed(t *testing.T) {
	t.Run("day template paused at night", func(t *testing.T) {
		resetState(t)
		stubEventRandom(t, 0.01, 0)
		useMoodNudgeRecorder(t)
		usePlanner(t, func(_ context.Context, req LifePlanner.Request) (LifePlanner.EventTemplate, error) {
			return testBranchTemplate(LifePlanner.PeriodDay), nil
		})
		day := eventLocalTime(2026, time.December, 12, 10, 0)
		turn := NextEventTurn(context.Background(), day)
		if turn == nil {
			t.Fatal("白天应触发事件")
		}
		if _, err := ResolveDecision(turn.DecisionID, petstate.PersonaLunar, "a1"); err != nil {
			t.Fatalf("第一步应落账: %v", err)
		}
		night := eventLocalTime(2026, time.December, 12, 20, 0)
		if got := NextEventTurn(context.Background(), night); got != nil {
			t.Fatalf("白天事件在夜晚不应推进: %+v", got)
		}
		mu.Lock()
		if state.Event.Active == nil || state.Event.Active.Pending != nil || len(state.Event.Active.Ledger) != 1 {
			t.Fatalf("暂缓时不应生成新决策或改动账本: %+v", state.Event.Active)
		}
		mu.Unlock()
	})

	t.Run("any template allowed at night", func(t *testing.T) {
		resetState(t)
		stubEventRandom(t, 0.01, 0)
		useMoodNudgeRecorder(t)
		usePlanner(t, func(_ context.Context, req LifePlanner.Request) (LifePlanner.EventTemplate, error) {
			return testBranchTemplate(LifePlanner.PeriodAny), nil
		})
		afternoon := eventLocalTime(2026, time.December, 12, 15, 0)
		turn := NextEventTurn(context.Background(), afternoon)
		if turn == nil {
			t.Fatal("下午应触发通用时段事件")
		}
		if _, err := ResolveDecision(turn.DecisionID, petstate.PersonaLunar, "a1"); err != nil {
			t.Fatalf("第一步应落账: %v", err)
		}
		night := eventLocalTime(2026, time.December, 12, 20, 0)
		next := NextEventTurn(context.Background(), night)
		if next == nil || next.Actor != petstate.PersonaCrystal || next.Step != 2 {
			t.Fatalf("通用时段事件夜晚应轮到琉璃继续: %+v", next)
		}
	})
}

func TestEveryBranchReachesTerminalAndRecordsLedger(t *testing.T) {
	paths := map[string][]string{
		"check-repair":       {"a1", "b1"},
		"check-cards":        {"a1", "b2"},
		"check-together":     {"a1", "b3", "d1"},
		"open-repair":        {"a2", "b1"},
		"open-together-tidy": {"a2", "b3", "d3"},
		"tea-inspect-cards":  {"a3", "c1", "b2"},
		"tea-share-cards":    {"a3", "c2", "d2"},
	}
	for name, path := range paths {
		t.Run(name, func(t *testing.T) {
			resetState(t)
			stubEventRandom(t, 0.01, 0)
			useMoodNudgeRecorder(t)
			usePlanner(t, func(_ context.Context, req LifePlanner.Request) (LifePlanner.EventTemplate, error) {
				return testBranchTemplate(LifePlanner.PeriodAny), nil
			})
			now := eventLocalTime(2026, time.December, 12, 10, 0)
			turn := NextEventTurn(context.Background(), now)
			for i, optionID := range path {
				if i > 0 {
					now = now.Add(30 * time.Minute)
					turn = NextEventTurn(context.Background(), now)
				}
				if turn == nil {
					t.Fatalf("第 %d 步应生成决策卡", i+1)
				}
				res, err := ResolveDecision(turn.DecisionID, turn.Actor, optionID)
				if err != nil {
					t.Fatalf("第 %d 步选择 %s 失败: %v", i+1, optionID, err)
				}
				wantCompleted := i == len(path)-1
				if res.Completed != wantCompleted {
					t.Fatalf("第 %d 步完成状态=%v，期望 %v", i+1, res.Completed, wantCompleted)
				}
			}
			mu.Lock()
			active := state.Event.Active
			if active == nil || !active.Completed || len(active.Ledger) != len(path) {
				t.Fatalf("事件收束或账本异常: %+v", active)
			}
			for i, entry := range active.Ledger {
				if entry.OptionID != path[i] || entry.Step != i+1 || entry.Operation == "" || entry.Event == "" {
					t.Fatalf("第 %d 条账本异常: %+v", i+1, entry)
				}
			}
			mu.Unlock()
			task, ok := PendingDiaryTask()
			if !ok || !strings.Contains(task.Record, "真实经过") || !strings.Contains(task.Record, "收束场景") {
				t.Fatalf("应有基于真实账本的日记任务: ok=%v task=%+v", ok, task)
			}
		})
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
	state.Event.LastTitle = "傍晚的旧唱片机"
	state.Event.LastLead = "唱针落下，旋律慢慢响起来。"
	count := state.Event.CountToday
	mu.Unlock()

	topic := MaybeTopicContinuation(now, agentinfo.PersonaLunar, agentinfo.PersonaCrystal)
	if topic == nil {
		t.Fatal("0.10 应触发话题延续")
	}
	if !strings.Contains(topic.ContextText(), "傍晚的旧唱片机") {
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
	previousPetState := petStateStepHook
	previousMood := moodStepHook
	previousAffection := affectionStepHook
	previousDaily := dailyMoodStepHook
	previousEvent := eventTurnHook
	previousDiary := diaryHook
	petStateStepHook = nil
	moodStepHook = nil
	affectionStepHook = nil
	dailyMoodStepHook = nil
	idleHook = nil
	eventTurnHook = nil
	diaryHook = nil
	t.Cleanup(func() {
		idleHook = previousIdle
		petStateStepHook = previousPetState
		moodStepHook = previousMood
		affectionStepHook = previousAffection
		dailyMoodStepHook = previousDaily
		eventTurnHook = previousEvent
		diaryHook = previousDiary
	})

	// 无事件时按交替顺序唤醒。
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

	// 有待写日记时优先交给日记钩子，且不触发事件或空闲唤醒。
	mu.Lock()
	state.Event.PendingDiary = &DiaryTask{Day: "2026-12-12", Persona: agentinfo.PersonaCrystal, Title: "旧唱片机", Record: "真实账本记录"}
	mu.Unlock()
	woken = nil
	eventCalled := false
	eventTurnHook = func(EventTurn) { eventCalled = true }
	var gotPersona, gotRecord string
	diaryHook = func(persona, record string) bool {
		gotPersona, gotRecord = persona, record
		return true
	}
	if err := Step(context.Background()); err != nil {
		t.Fatalf("生活 Tick 不应报错: %v", err)
	}
	if gotPersona != agentinfo.PersonaCrystal || gotRecord != "真实账本记录" {
		t.Fatalf("日记任务未正确交给对应人格: %q / %q", gotPersona, gotRecord)
	}
	if eventCalled || len(woken) != 0 {
		t.Fatalf("日记优先时不应再推进事件或空闲唤醒: event=%v woken=%v", eventCalled, woken)
	}
	if _, ok := PendingDiaryTask(); ok {
		t.Fatal("日记入队后应清除待办")
	}

	// 事件路径：生活 Tick 把决策卡交给事件钩子；未决期间不重复派发。
	mu.Lock()
	state.Event.PendingDiary = nil
	state.Event.NextEarliest = 0
	mu.Unlock()
	stubEventRandom(t, 0.01, 0)
	useMoodNudgeRecorder(t)
	usePlanner(t, func(_ context.Context, req LifePlanner.Request) (LifePlanner.EventTemplate, error) {
		return testBranchTemplate(req.Period), nil
	})
	var gotTurn EventTurn
	turnCalls := 0
	eventTurnHook = func(turn EventTurn) {
		turnCalls++
		gotTurn = turn
	}
	diaryHook = nil
	if err := Step(context.Background()); err != nil {
		t.Fatalf("事件生活 Tick 不应报错: %v", err)
	}
	if turnCalls != 1 || gotTurn.DecisionID == "" || !strings.Contains(gotTurn.Decision, "life_choose_action") {
		t.Fatalf("生活 Tick 应把决策卡交给事件钩子: calls=%d turn=%+v", turnCalls, gotTurn)
	}
	if err := Step(context.Background()); err != nil {
		t.Fatalf("第二次生活 Tick 不应报错: %v", err)
	}
	if turnCalls != 1 {
		t.Fatalf("同一未决决策在派发后不应被下一个 Tick 重复派发，实际 %d 次", turnCalls)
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

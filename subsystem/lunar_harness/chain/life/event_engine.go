package life

// event_engine.go 事件驱动分支生活事件的运行时引擎。
//
// 每次生活 Tick 先做自然日切换与随机闸门；通过闸门后：
//   - 若当前事件有未决决策（例如重启后），原样重发同一张决策卡，不消耗新步骤；
//   - 若当前事件未完成，为当前节点准备下一张决策卡，由轮换或随机选定的人格在
//     自己的正常回合里通过 life_choose_action 选择行动并落账；
//   - 若没有进行中的事件，随机主题交给「生活规划」设计分支模板，建立事件实例并
//     发出开场气泡与第一张决策卡。
//
// 数值只在人格实际选择行动后按选项的类型化效果结算，已执行操作与已发生事件
// 记入真实账本；整段事件收束时用账本生成日记任务。引擎不写台词、不固定节拍。

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"sync/atomic"
	"time"

	"LunarSubsystem/LunarHarness/agents/LifePlanner"
	"LunarSubsystem/LunarHarness/engine/emotion"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/petstate"
)

const (
	// BaseEventChance 生活事件每次触发的基准概率；对应不触发概率 0.66。
	BaseEventChance = 0.34
	// BaseNoEventChance 基准不触发概率。
	BaseNoEventChance = 1 - BaseEventChance

	// eventDailySoftCap 每日软上限：当日决策次数超过后触发概率下调。
	eventDailySoftCap = 10
	// eventDailyHardCap 每日硬上限：当日决策次数达到后不再推进生活事件。
	eventDailyHardCap = 16

	// eventHistoryLimit 近期事件标题保留条数，用于避免短期重复主题。
	eventHistoryLimit = 48

	// diaryMaxAttempts 日记任务最大尝试次数。
	diaryMaxAttempts = 3

	// plannerRetryDelay 生活规划失败后的重试间隔。
	plannerRetryDelay = 2 * time.Minute
)

// DecisionToolName 人格回合中用于选择生活事件行动的工具名。
const DecisionToolName = "life_choose_action"

// 测试可替换的随机源。
var (
	eventRandFloat = rand.Float64
	eventRandInt   = rand.Intn
	decisionSeq    atomic.Uint64
	// dispatchedDecisions 已派发但尚未落账的决策 ID（仅内存）：避免生活 Tick 在
	// 人格回合处理期间反复重发同一决策卡；重启后该表为空，未决决策会自动续发。
	dispatchedDecisions = map[string]bool{}
)

// plannerHook 生活事件模板设计入口；测试可替换。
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

// NextEventTurn 检查当前事件状态并产出一次生活事件决策。
//
// 返回 nil 表示本次不触发（闸门未通过、规划失败、昼夜不匹配或没有可行动选项）。
// 规划调用在锁外执行；该函数由生活 Tick 的异步步骤调用。
func NextEventTurn(ctx context.Context, now time.Time) *EventTurn {
	if ctx == nil {
		ctx = context.Background()
	}
	mu.Lock()
	dayChanged := ensureEventDayLocked(now)
	active := state.Event.Active
	period := LifePlanner.PeriodOf(now.Hour())

	// 未决决策优先原样续发：不重新掷点、不消耗步骤，也不重复发开场气泡。
	if active != nil && active.Day == state.Event.Day && !active.Completed && active.Pending != nil {
		if !eventPeriodAllowed(active.Template.Period, period) {
			logger.Info(Module, "[生活事件] 未决决策「%s」设定为%s，当前为%s，暂缓",
				active.Template.Title, periodLabel(active.Template.Period), periodLabel(period))
			if dayChanged {
				saveStateLocked()
			}
			mu.Unlock()
			return nil
		}
		if dispatchedDecisions[active.Pending.ID] {
			if dayChanged {
				saveStateLocked()
			}
			mu.Unlock()
			return nil
		}
		if turn, ok := pendingTurnLocked(active, now); ok {
			dispatchedDecisions[turn.DecisionID] = true
			if dayChanged {
				saveStateLocked()
			}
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

	if active != nil && active.Day == state.Event.Day && !active.Completed {
		if !eventPeriodAllowed(active.Template.Period, period) {
			logger.Info(Module, "[生活事件] 事件「%s」设定为%s，当前为%s，本轮不推进",
				active.Template.Title, periodLabel(active.Template.Period), periodLabel(period))
			if dayChanged {
				saveStateLocked()
			}
			mu.Unlock()
			return nil
		}
		turn, ok := prepareDecisionLocked(now, false)
		if !ok {
			saveStateLocked()
			mu.Unlock()
			return nil
		}
		dispatchedDecisions[turn.DecisionID] = true
		saveStateLocked()
		mu.Unlock()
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
		Period:       period,
		Date:         now.Format("2006-01-02"),
		Weekday:      weekdayLabel(now),
		Clock:        now.Format("15:04"),
		RecentTitles: recent,
	}
	tpl, err := plannerHook(ctx, req)
	if err != nil {
		logger.Warn(Module, "[生活事件] 生活规划失败（主题：%s），稍后重试: %v", theme.Title, err)
		mu.Lock()
		state.Event.NextEarliest = now.Add(plannerRetryDelay).Unix()
		saveStateLocked()
		mu.Unlock()
		return nil
	}
	tpl.Normalize()
	if tpl.Period == "" {
		tpl.Period = req.Period
	}
	if err := tpl.Validate(req.Period); err != nil {
		logger.Warn(Module, "[生活事件] 分支事件模板无效（主题：%s）: %v", theme.Title, err)
		mu.Lock()
		state.Event.NextEarliest = now.Add(plannerRetryDelay).Unix()
		saveStateLocked()
		mu.Unlock()
		return nil
	}

	mu.Lock()
	if state.Event.Day != day {
		// 设计模板期间跨了自然日，丢弃这份昨日的模板，避免把旧事件塞进新一天。
		mu.Unlock()
		logger.Info(Module, "[生活事件] 模板设计期间已跨日，丢弃主题「%s」", tpl.Title)
		return nil
	}
	if state.Event.Active != nil && state.Event.Active.Day == day && !state.Event.Active.Completed {
		// 已有进行中的事件（并发保护）：不覆盖，留给下一次 Tick 推进。
		mu.Unlock()
		return nil
	}
	createActiveLocked(tpl, now)
	turn, ok := prepareDecisionLocked(now, true)
	if !ok {
		saveStateLocked()
		mu.Unlock()
		return nil
	}
	dispatchedDecisions[turn.DecisionID] = true
	saveStateLocked()
	mu.Unlock()
	logger.Info(Module, "[生活事件] 新事件「%s」开始，%d 个节点", tpl.Title, len(tpl.Nodes))
	return turn
}

// createActiveLocked 建立一个新的事件实例并记入历史；调用方需持有锁。
func createActiveLocked(tpl LifePlanner.EventTemplate, now time.Time) {
	state.Event.Active = &ActiveEvent{
		Day:       state.Event.Day,
		Template:  tpl,
		NodeID:    tpl.Start,
		CreatedAt: now.Unix(),
		UpdatedAt: now.Unix(),
	}
	state.Event.LastTitle = tpl.Title
	state.Event.LastLead = tpl.Premise
	state.Event.History = append(state.Event.History, tpl.Title)
	if len(state.Event.History) > eventHistoryLimit {
		state.Event.History = state.Event.History[len(state.Event.History)-eventHistoryLimit:]
	}
}

// pendingTurnLocked 为已存在的未决决策重建决策卡（重启续发/跨 Tick 重试）；调用方需持有锁。
func pendingTurnLocked(active *ActiveEvent, now time.Time) (*EventTurn, bool) {
	pending := active.Pending
	if pending == nil || pending.ID == "" || len(pending.OptionIDs) == 0 {
		return nil, false
	}
	node, ok := active.Template.Node(pending.NodeID)
	if !ok || node.Terminal {
		delete(dispatchedDecisions, pending.ID)
		active.Pending = nil
		return nil, false
	}
	if pending.Actor != petstate.PersonaLunar && pending.Actor != petstate.PersonaCrystal {
		pending.Actor = randomPersonaLocked()
	}
	snap := petstate.Snapshot(now)
	decision := buildDecisionCard(active, node, pending, snap, now)
	return &EventTurn{
		DecisionID: pending.ID,
		Actor:      pending.Actor,
		Decision:   decision,
		Step:       len(active.Ledger) + 1,
	}, true
}

// prepareDecisionLocked 为当前事件节点准备下一次决策；调用方需持有锁。
//
// withOpeningBubble 为 true 时（事件刚开始）附带开场场景气泡。
func prepareDecisionLocked(now time.Time, withOpeningBubble bool) (*EventTurn, bool) {
	active := state.Event.Active
	if active == nil || active.Completed || active.Day != state.Event.Day {
		return nil, false
	}
	node, ok := active.Template.Node(active.NodeID)
	if !ok || node.Terminal {
		completeActiveLocked(active, now)
		return nil, false
	}
	if len(active.Ledger) >= LifePlanner.MaxDecisions {
		completeActiveLocked(active, now)
		return nil, false
	}
	actor := ""
	if active.LastActor == petstate.PersonaLunar || active.LastActor == petstate.PersonaCrystal {
		actor = otherPersonaID(active.LastActor)
	} else {
		actor = randomPersonaLocked()
	}
	snap := petstate.Snapshot(now)
	optionIDs := make([]string, 0, len(node.Options))
	for _, opt := range node.Options {
		if optionAvailable(opt, actor, snap) {
			optionIDs = append(optionIDs, opt.ID)
		}
	}
	if len(optionIDs) == 0 {
		// 校验层要求每个决策节点至少有一个无前置条件的行动；这里只作防御性兜底。
		logger.Warn(Module, "[生活事件] 节点 %s 在 %s 的当前状态下没有满足门槛的选项，回退为全部选项",
			node.ID, petstate.PersonaName(actor))
		for _, opt := range node.Options {
			optionIDs = append(optionIDs, opt.ID)
		}
	}
	if len(optionIDs) == 0 {
		completeActiveLocked(active, now)
		return nil, false
	}
	pending := &PendingDecision{
		ID:         nextDecisionID(now),
		Actor:      actor,
		NodeID:     active.NodeID,
		OptionIDs:  optionIDs,
		PreparedAt: now.Unix(),
	}
	active.Pending = pending
	active.UpdatedAt = now.Unix()

	state.Event.CountToday++
	state.Event.LastAt = now.Unix()
	state.Event.NextEarliest = now.Add(time.Duration(12+eventRandInt(17)) * time.Minute).Unix()
	state.Event.LastTitle = active.Template.Title
	if len(active.Ledger) > 0 {
		state.Event.LastLead = active.Ledger[len(active.Ledger)-1].Event
	} else {
		state.Event.LastLead = active.Template.Premise
	}

	bubble := ""
	if withOpeningBubble {
		bubble = buildOpeningBubble(active.Template, now)
	}
	decision := buildDecisionCard(active, node, pending, snap, now)
	return &EventTurn{
		DecisionID: pending.ID,
		Actor:      actor,
		Bubble:     bubble,
		Decision:   decision,
		Step:       len(active.Ledger) + 1,
	}, true
}

// completeActiveLocked 收束当前事件并用真实账本创建日记任务；调用方需持有锁。
func completeActiveLocked(active *ActiveEvent, now time.Time) {
	if active == nil || active.Completed {
		return
	}
	if active.Pending != nil {
		delete(dispatchedDecisions, active.Pending.ID)
	}
	active.Completed = true
	active.Pending = nil
	active.UpdatedAt = now.Unix()
	state.Event.PendingDiary = &DiaryTask{
		Day:       state.Event.Day,
		Persona:   randomPersonaLocked(),
		Title:     active.Template.Title,
		Record:    buildDiaryRecord(active, now),
		CreatedAt: now.Unix(),
	}
	if node, ok := active.Template.Node(active.NodeID); ok && strings.TrimSpace(node.Situation) != "" {
		state.Event.LastTitle = active.Template.Title
		state.Event.LastLead = node.Situation
	}
}

// DecisionOptionIDs 返回指定未决决策当前提供的可选项 ID 列表。
func DecisionOptionIDs(decisionID string) []string {
	decisionID = strings.TrimSpace(decisionID)
	if decisionID == "" {
		return nil
	}
	mu.Lock()
	defer mu.Unlock()
	active := state.Event.Active
	if active == nil || active.Completed || active.Pending == nil || active.Pending.ID != decisionID {
		return nil
	}
	return append([]string(nil), active.Pending.OptionIDs...)
}

// ResolveDecision 校验并落账人格的一次行动选择，结算类型化效果并推进事件节点。
func ResolveDecision(decisionID, actor, optionID string) (DecisionResolution, error) {
	return resolveDecision(decisionID, actor, optionID, false)
}

// ResolveDecisionFallback 在模型没有调用决策工具时，按回复文本匹配可用选项并兜底落账。
func ResolveDecisionFallback(decisionID, actor, replyText string) (DecisionResolution, error) {
	mu.Lock()
	active := state.Event.Active
	if active == nil || active.Completed || active.Pending == nil || active.Pending.ID != decisionID {
		mu.Unlock()
		return DecisionResolution{}, errors.New("当前没有待决定的生活事件行动（可能已经处理过或事件已结束）")
	}
	if active.Pending.Actor != actor {
		mu.Unlock()
		return DecisionResolution{}, fmt.Errorf("现在轮到 %s 决定，不是 %s", petstate.PersonaName(active.Pending.Actor), petstate.PersonaName(actor))
	}
	optionID := pickFallbackOptionLocked(active, replyText)
	mu.Unlock()
	if optionID == "" {
		return DecisionResolution{}, errors.New("当前没有可用的生活事件行动选项")
	}
	logger.Warn(Module, "[生活事件] %s 未调用 %s，按回复文本兜底选择 %s（决策 %s）",
		petstate.PersonaName(actor), DecisionToolName, optionID, decisionID)
	return resolveDecision(decisionID, actor, optionID, true)
}

func resolveDecision(decisionID, actor, optionID string, fallback bool) (DecisionResolution, error) {
	decisionID = strings.TrimSpace(decisionID)
	optionID = strings.TrimSpace(optionID)
	now := time.Now()
	mu.Lock()
	var nudges []moodNudgeCall
	active := state.Event.Active
	if active == nil || active.Completed || active.Pending == nil || active.Pending.ID != decisionID {
		mu.Unlock()
		return DecisionResolution{}, errors.New("当前没有待决定的生活事件行动（可能已经处理过或事件已结束）")
	}
	pending := active.Pending
	if pending.Actor != actor {
		mu.Unlock()
		return DecisionResolution{}, fmt.Errorf("现在轮到 %s 决定，不是 %s", petstate.PersonaName(pending.Actor), petstate.PersonaName(actor))
	}
	node, ok := active.Template.Node(pending.NodeID)
	if !ok || node.Terminal {
		delete(dispatchedDecisions, pending.ID)
		active.Pending = nil
		saveStateLocked()
		mu.Unlock()
		return DecisionResolution{}, errors.New("事件已收束，没有可选择的行动")
	}
	var chosen *LifePlanner.EventOption
	allowed := false
	for _, id := range pending.OptionIDs {
		if id == optionID {
			allowed = true
			break
		}
	}
	if allowed {
		for i := range node.Options {
			if node.Options[i].ID == optionID {
				chosen = &node.Options[i]
				break
			}
		}
	}
	if !allowed || chosen == nil {
		ids := strings.Join(pending.OptionIDs, "、")
		mu.Unlock()
		return DecisionResolution{}, fmt.Errorf("option_id「%s」不在本轮可行行动中；当前可行选项：%s", optionID, ids)
	}

	step := len(active.Ledger) + 1
	reason := fmt.Sprintf("生活事件「%s」：%s", active.Template.Title, chosen.Label)
	effects := resolveEventEffects(chosen.Effects, actor)
	moodDelta, satietyDelta, coinsDelta, moodCalls := applyResolvedEffects(reason, effects)
	nudges = append(nudges, moodCalls...)
	entry := LedgerEntry{
		Step:         step,
		At:           now.Unix(),
		Actor:        actor,
		NodeID:       pending.NodeID,
		OptionID:     chosen.ID,
		Label:        chosen.Label,
		Operation:    chosen.Operation,
		Event:        chosen.Event,
		MoodDelta:    moodDelta,
		SatietyDelta: satietyDelta,
		CoinsDelta:   coinsDelta,
		Fallback:     fallback,
	}
	active.Ledger = append(active.Ledger, entry)
	active.StepCount = len(active.Ledger)
	active.NodeID = chosen.Next
	active.LastActor = actor
	active.Pending = nil
	delete(dispatchedDecisions, decisionID)
	active.UpdatedAt = now.Unix()
	state.Event.LastTitle = active.Template.Title
	state.Event.LastLead = chosen.Event
	eventTitle := active.Template.Title

	completed := false
	terminalSituation := ""
	if nextNode, ok := active.Template.Node(active.NodeID); !ok || nextNode.Terminal || len(active.Ledger) >= LifePlanner.MaxDecisions {
		if ok && nextNode.Terminal {
			terminalSituation = nextNode.Situation
		}
		completeActiveLocked(active, now)
		completed = true
	}
	bubble := buildOutcomeBubble(active, entry, terminalSituation, now)
	result := DecisionResolution{
		DecisionID:  decisionID,
		Actor:       actor,
		OptionID:    chosen.ID,
		OptionLabel: chosen.Label,
		Bubble:      bubble,
		ToolResult:  buildDecisionToolResult(entry, active, completed),
		Completed:   completed,
		Fallback:    fallback,
	}
	saveStateLocked()
	mu.Unlock()

	hook := moodNudgeHook
	if hook != nil {
		for _, call := range nudges {
			if hook(call.Persona, call.Label, call.Strength, call.Reason) {
				logger.Info(Module, "[生活事件] %s 因「%s」心情向「%s」偏移 %.2f",
					petstate.PersonaName(call.Persona), call.Reason, call.Label, call.Strength)
			}
		}
	}
	logger.Info(Module, "[生活事件] 第 %d 步：%s 选择「%s」（%s，%s）", entry.Step, petstate.PersonaName(actor), entry.Label, entry.OptionID, eventTitle)
	return result, nil
}

// buildDecisionToolResult 构造回填给模型的私有工具结果。
func buildDecisionToolResult(entry LedgerEntry, active *ActiveEvent, completed bool) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("已记录第 %d 步：%s 选择了「%s」。已执行操作：%s；已发生事件：%s。",
		entry.Step, petstate.PersonaName(entry.Actor), entry.Label, entry.Operation, entry.Event))
	if summary := ledgerEffectSummary(entry); summary != "" {
		b.WriteString("实际数值变化：")
		b.WriteString(summary)
		b.WriteString("。")
	}
	if node, ok := active.Template.Node(active.NodeID); ok && !completed {
		b.WriteString("眼前的情境随之变为：")
		b.WriteString(node.Situation)
		b.WriteString(" 下一次行动将由另一位人格决定。")
	}
	if completed {
		b.WriteString("这次生活事件已在此收束，日记会依据真实账本生成。")
	}
	b.WriteString("请立刻用你平时的口吻自然说出你的反应或接下来要做的事；不要复述工具结果，不要报数值，不要提选项编号或系统。")
	return b.String()
}

// pickFallbackOptionLocked 在未决决策的可行选项中按回复文本粗略匹配；无匹配时取第一个可用项。
func pickFallbackOptionLocked(active *ActiveEvent, replyText string) string {
	if active == nil || active.Pending == nil {
		return ""
	}
	node, ok := active.Template.Node(active.Pending.NodeID)
	if !ok {
		return ""
	}
	allowed := make(map[string]bool, len(active.Pending.OptionIDs))
	for _, id := range active.Pending.OptionIDs {
		allowed[id] = true
	}
	reply := strings.TrimSpace(replyText)
	bestID := ""
	bestScore := -1
	for _, opt := range node.Options {
		if !allowed[opt.ID] {
			continue
		}
		score := 0
		if reply != "" {
			if strings.Contains(reply, opt.Label) {
				score += 20
			}
			score += bigramOverlap(opt.Label, reply)*3 + bigramOverlap(opt.Operation, reply)*2 + bigramOverlap(opt.Event, reply)
		}
		if score > bestScore {
			bestScore = score
			bestID = opt.ID
		}
	}
	return bestID
}

// bigramOverlap 统计 a 的汉字二元组有多少出现在 b 中，用于粗略意图匹配。
func bigramOverlap(a, b string) int {
	ar := []rune(stripPunctuation(a))
	if len(ar) < 2 {
		return 0
	}
	seen := make(map[string]bool, len(ar))
	for i := 0; i+1 < len(ar); i++ {
		seen[string(ar[i:i+2])] = true
	}
	count := 0
	for gram := range seen {
		if strings.Contains(b, gram) {
			count++
		}
	}
	return count
}

func stripPunctuation(text string) string {
	var b strings.Builder
	for _, r := range text {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= 0x4E00 && r <= 0x9FFF) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func nextDecisionID(now time.Time) string {
	return fmt.Sprintf("life-%d-%d", now.Unix(), decisionSeq.Add(1))
}

// ReleaseDecisionDispatch 释放一个已派发但未落账的决策：下一次空闲 Tick 可原样重发。
//
// 用于人格回合在调用模型前就失败、没有完成任何选择的情况；不会改变已落账账本。
func ReleaseDecisionDispatch(decisionID string) {
	decisionID = strings.TrimSpace(decisionID)
	if decisionID == "" {
		return
	}
	mu.Lock()
	delete(dispatchedDecisions, decisionID)
	mu.Unlock()
}

func eventPeriodAllowed(eventPeriod, current string) bool {
	if eventPeriod == "" || eventPeriod == LifePlanner.PeriodAny {
		return true
	}
	return eventPeriod == current
}

// ensureEventDayLocked 跨自然日时重置当日计数并丢弃昨日未完成事件。
func ensureEventDayLocked(now time.Time) bool {
	day := now.Format("2006-01-02")
	if state.Event.Day == day {
		return false
	}
	if state.Event.Active != nil && state.Event.Active.Day != day {
		if !state.Event.Active.Completed {
			logger.Info(Module, "[生活事件] 昨日事件「%s」未完成，按跨日规则丢弃", state.Event.Active.Template.Title)
		}
		if state.Event.Active.Pending != nil {
			delete(dispatchedDecisions, state.Event.Active.Pending.ID)
		}
		state.Event.Active = nil
	}
	clear(dispatchedDecisions)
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
		return petstate.PersonaLunar
	}
	return petstate.PersonaCrystal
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

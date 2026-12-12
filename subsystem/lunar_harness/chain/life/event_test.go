package life

// event_test.go 生活事件系统的概率、槽位、场景与内容拼接回归用例。

import (
	"strings"
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

func stubEventRandom(t *testing.T, floats ...float64) {
	t.Helper()
	oldFloat, oldInt := eventRandFloat, eventRandInt
	floatIndex := 0
	eventRandFloat = func() float64 {
		if len(floats) == 0 {
			return 0.99
		}
		if floatIndex >= len(floats) {
			return floats[len(floats)-1]
		}
		value := floats[floatIndex]
		floatIndex++
		return value
	}
	eventRandInt = func(n int) int {
		if n <= 0 {
			return 0
		}
		return 0
	}
	t.Cleanup(func() {
		eventRandFloat = oldFloat
		eventRandInt = oldInt
	})
}

func eventLocalTime(year int, month time.Month, day, hour, minute int) time.Time {
	return time.Date(year, month, day, hour, minute, 0, 0, time.Local)
}

// 只有月华与琉璃的互动回合才有资格触发；真实用户、同一人格都不行。
func TestMaybeLifeEventOnlyPersonaPair(t *testing.T) {
	resetState(t)
	stubEventRandom(t, 0.99)
	now := eventLocalTime(2026, time.December, 12, 10, 50)

	cases := []struct {
		persona string
		partner string
	}{
		{agentinfo.SpeakerLunar, agentinfo.SpeakerLunar},
		{agentinfo.PersonaLunar, agentinfo.PersonaLunar},
		{"", agentinfo.SpeakerCrystal},
		{agentinfo.SpeakerLunar, "用户"},
	}
	for _, item := range cases {
		if event := MaybeLifeEvent(now, item.persona, item.partner); event != nil {
			t.Fatalf("%s/%s 不应该触发事件", item.persona, item.partner)
		}
	}

	// 真正的一对人格在同样随机值下允许进入掷点流程，但 0.99 仍应保持安静。
	if event := MaybeLifeEvent(now, agentinfo.SpeakerLunar, agentinfo.SpeakerCrystal); event != nil {
		t.Fatalf("基础不触发概率应覆盖 0.99，实际触发了 %+v", event)
	}
}

// 基础触发 / 不触发概率必须明确，且 0.66 的不触发区间真的不会出事件。
func TestBaseNoEventChance(t *testing.T) {
	resetState(t)
	trigger, noTrigger := EventOdds()
	if trigger != BaseEventChance || noTrigger != BaseNoEventChance {
		t.Fatalf("概率口径错误：trigger=%v noTrigger=%v", trigger, noTrigger)
	}
	if noTrigger != 0.66 {
		t.Fatalf("基础不触发概率应为 0.66，实际 %v", noTrigger)
	}
	now := eventLocalTime(2026, time.December, 12, 10, 50)

	stubEventRandom(t, 0.50)
	if event := MaybeLifeEvent(now, agentinfo.PersonaLunar, agentinfo.PersonaCrystal); event != nil {
		t.Fatalf("0.50 落在不触发区间，不应出事件: %+v", event)
	}

	stubEventRandom(t, 0.10)
	event := MaybeLifeEvent(now, agentinfo.PersonaLunar, agentinfo.PersonaCrystal)
	if event == nil {
		t.Fatal("0.10 应触发一次生活事件")
	}
	if event.Lead == "" || event.Detail == "" {
		t.Fatalf("事件内容不完整: %+v", event)
	}
}

// 早餐槽位当天只掷一次；失败后当天不会因为再次对话而重新掷点。
func TestMealSlotIndependentSkip(t *testing.T) {
	resetState(t)
	now := eventLocalTime(2026, time.December, 12, 6, 5)
	stubEventRandom(t, 0.99)

	if event := MaybeLifeEvent(now, agentinfo.PersonaLunar, agentinfo.PersonaCrystal); event != nil {
		t.Fatalf("0.99 应跳过早餐，实际触发 %+v", event)
	}
	mu.Lock()
	slot := state.Event.Slots[slotKey(state.Event.Day, "breakfast")]
	mu.Unlock()
	if slot.Status != "skipped" {
		t.Fatalf("早餐应标记 skipped，实际 %q", slot.Status)
	}

	// 即使换成必然成功，也不会重掷已经跳过的槽位。
	stubEventRandom(t, 0.99)
	if event := MaybeLifeEvent(now.Add(10*time.Minute), agentinfo.PersonaLunar, agentinfo.PersonaCrystal); event != nil {
		t.Fatalf("已跳过的早餐不应补触发: %+v", event)
	}
	mu.Lock()
	slot = state.Event.Slots[slotKey(state.Event.Day, "breakfast")]
	mu.Unlock()
	if slot.Status != "skipped" || slot.FireAt != 0 {
		t.Fatalf("早餐不应被重新计划: %+v", slot)
	}
}

// 早餐掷点成功后在窗口内触发一次，并且不会重复。
func TestMealSlotFiresOnce(t *testing.T) {
	resetState(t)
	now := eventLocalTime(2026, time.December, 12, 6, 5)
	stubEventRandom(t, 0.01)

	event := MaybeLifeEvent(now, agentinfo.SpeakerLunar, agentinfo.SpeakerCrystal)
	if event == nil {
		t.Fatal("早餐掷点成功后应触发")
	}
	if event.Category != EventMeal || event.Slot != "breakfast" {
		t.Fatalf("应触发早餐，实际 %+v", event)
	}
	if event.Scene != SceneDining {
		t.Fatalf("早餐场景应为餐桌，实际 %q", event.Scene)
	}

	mu.Lock()
	count := state.Event.CountToday
	mu.Unlock()
	stubEventRandom(t, 0.99)
	if event := MaybeLifeEvent(now.Add(20*time.Minute), agentinfo.PersonaLunar, agentinfo.PersonaCrystal); event != nil {
		t.Fatalf("同一早餐槽位不应再次触发: %+v", event)
	}
	mu.Lock()
	if state.Event.CountToday != count {
		t.Fatalf("重复回合不应增加计数：%d → %d", count, state.Event.CountToday)
	}
	mu.Unlock()
}

// 窗口结束仍未触发时标记 missed，不会在窗口外补提醒。
func TestMealWindowMissed(t *testing.T) {
	resetState(t)
	now := eventLocalTime(2026, time.December, 12, 7, 30)
	stubEventRandom(t, 0.99)

	if event := MaybeLifeEvent(now, agentinfo.PersonaLunar, agentinfo.PersonaCrystal); event != nil {
		t.Fatalf("早餐窗口已过，不应触发: %+v", event)
	}
	mu.Lock()
	slot := state.Event.Slots[slotKey(state.Event.Day, "breakfast")]
	mu.Unlock()
	if slot.Status != "missed" {
		t.Fatalf("早餐应标记 missed，实际 %q", slot.Status)
	}
}

// 每天固定三个饭点 + 三个随机点心时段，点心时刻必须落在预设范围内。
func TestSixDailySlots(t *testing.T) {
	if len(mealSpecs) != 3 || len(snackRanges) != 3 {
		t.Fatalf("应有 3 个饭点和 3 个点心时段，实际 %d/%d", len(mealSpecs), len(snackRanges))
	}
	wantStart := []int{6 * 60, 12 * 60, 18 * 60}
	for index, spec := range mealSpecs {
		if spec.Start != wantStart[index] {
			t.Fatalf("%s 起始时间应为 %d，实际 %d", spec.Label, wantStart[index], spec.Start)
		}
		if spec.Chance <= 0 || spec.Chance >= 1 {
			t.Fatalf("%s 的独立概率应在 (0,1) 内，实际 %v", spec.Label, spec.Chance)
		}
	}

	resetState(t)
	now := eventLocalTime(2026, time.December, 12, 10, 50)
	stubEventRandom(t, 0.5)
	mu.Lock()
	ensureEventDayLocked(now)
	times := append([]string(nil), state.Event.SnackTimes...)
	mu.Unlock()

	if len(times) != 3 {
		t.Fatalf("应有 3 个点心时刻，实际 %v", times)
	}
	for index, value := range times {
		minute, ok := parseClock(value)
		if !ok {
			t.Fatalf("点心时刻 %q 无法解析", value)
		}
		span := snackRanges[index]
		if minute < span.Start || minute > span.End {
			t.Fatalf("%s 落在范围外：%s，应在 %s-%s", span.Label, value, formatClock(span.Start), formatClock(span.End))
		}
	}
}

// 场景切换必须走合法转移表，并同步更新当前场景。
func TestSceneMoveUpdatesScene(t *testing.T) {
	resetState(t)
	mu.Lock()
	state.Event.Scene = SceneLivingRoom
	mu.Unlock()
	stubEventRandom(t, 0.2)

	mu.Lock()
	event := buildSceneEventLocked(eventLocalTime(2026, time.December, 12, 15, 0))
	mu.Unlock()
	if event == nil {
		t.Fatal("客厅应能产生场景切换事件")
	}
	if event.MoveFrom != SceneLivingRoom || event.MoveTo == "" || event.MoveTo == event.MoveFrom {
		t.Fatalf("场景转移不合法: %+v", event)
	}
	if event.Scene != event.MoveTo {
		t.Fatalf("事件场景应等于目标场景: %+v", event)
	}
	if event.Lead == "" || event.Detail == "" {
		t.Fatalf("场景事件内容不完整: %+v", event)
	}

	recordEventLocked(*event, eventLocalTime(2026, time.December, 12, 15, 0))
	mu.Lock()
	defer mu.Unlock()
	if state.Event.Scene != event.MoveTo {
		t.Fatalf("记录事件后当前场景应为 %s，实际 %s", event.MoveTo, state.Event.Scene)
	}
}

// 在餐桌等非客厅位置停留过久时，会优先安排一次场景切换，避免一直困在同一处。
func TestScenePressureAfterStaying(t *testing.T) {
	resetState(t)
	now := eventLocalTime(2026, time.December, 12, 21, 0)
	stubEventRandom(t, 0.1)
	mu.Lock()
	state.Event.Scene = SceneDining
	state.Event.CategoryAt = map[string]int64{string(EventScene): now.Add(-2 * time.Hour).Unix()}
	category := pickCategoryLocked(now, EventAnchors{})
	mu.Unlock()
	if category != EventScene {
		t.Fatalf("久坐餐桌后应优先安排场景切换，实际 %s", category)
	}
}

// 没有新事件时，按独立概率给一次话题延续提示；提示不改变事件计数。
func TestTopicContinuationChance(t *testing.T) {
	resetState(t)
	now := eventLocalTime(2026, time.December, 12, 10, 50)
	stubEventRandom(t, 0.1)

	if topic := MaybeTopicContinuation(now, agentinfo.PersonaLunar, agentinfo.PersonaCrystal); topic != nil {
		t.Fatalf("没有上一轮话题时不应延续: %+v", topic)
	}

	mu.Lock()
	state.Event.Day = now.Format("2006-01-02")
	state.Event.LastAt = now.Add(-10 * time.Minute).Unix()
	state.Event.LastTitle = "早餐时间"
	state.Event.LastLead = "到了早餐的点，今天想弄点豆浆和油条。"
	count := state.Event.CountToday
	mu.Unlock()

	topic := MaybeTopicContinuation(now, agentinfo.PersonaLunar, agentinfo.PersonaCrystal)
	if topic == nil {
		t.Fatal("0.10 应触发话题延续")
	}
	if !strings.Contains(topic.ContextText(), "早餐时间") {
		t.Fatalf("新鲜事件应作为话题参考:\n%s", topic.ContextText())
	}
	if strings.Contains(topic.ContextText(), agentinfo.SpeakerLunar) || strings.Contains(topic.ContextText(), agentinfo.SpeakerCrystal) {
		t.Fatalf("话题延续不应携带人格名:\n%s", topic.ContextText())
	}
	mu.Lock()
	if state.Event.CountToday != count {
		t.Fatalf("话题延续不应计入事件次数：%d → %d", count, state.Event.CountToday)
	}
	mu.Unlock()

	// 15 分钟冷却内不重复提示。
	if topic := MaybeTopicContinuation(now.Add(5*time.Minute), agentinfo.PersonaLunar, agentinfo.PersonaCrystal); topic != nil {
		t.Fatalf("冷却内不应重复话题延续: %+v", topic)
	}
}

// 话题延续同样有概率留白，并且不会无限引用很久以前的事件。
func TestTopicContinuationLeavesSilence(t *testing.T) {
	resetState(t)
	now := eventLocalTime(2026, time.December, 12, 15, 0)
	mu.Lock()
	state.Event.Day = now.Format("2006-01-02")
	state.Event.LastAt = now.Add(-10 * time.Minute).Unix()
	mu.Unlock()

	stubEventRandom(t, 0.9)
	if topic := MaybeTopicContinuation(now, agentinfo.PersonaLunar, agentinfo.PersonaCrystal); topic != nil {
		t.Fatalf("0.90 应选择留白: %+v", topic)
	}

	mu.Lock()
	state.Event.LastAt = now.Add(-2 * time.Hour).Unix()
	state.Event.LastContinueAt = 0
	mu.Unlock()
	stubEventRandom(t, 0.1)
	if topic := MaybeTopicContinuation(now, agentinfo.PersonaLunar, agentinfo.PersonaCrystal); topic != nil {
		t.Fatalf("超过新鲜度不应强行延续: %+v", topic)
	}
}

// 话题延续只属于一对人格的空闲互动。
func TestTopicContinuationOnlyPersonaPair(t *testing.T) {
	resetState(t)
	now := eventLocalTime(2026, time.December, 12, 15, 0)
	mu.Lock()
	state.Event.LastAt = now.Add(-10 * time.Minute).Unix()
	mu.Unlock()
	stubEventRandom(t, 0.1)

	for _, pair := range [][2]string{
		{agentinfo.SpeakerLunar, "用户"},
		{agentinfo.PersonaLunar, agentinfo.PersonaLunar},
		{"", agentinfo.SpeakerCrystal},
	} {
		if topic := MaybeTopicContinuation(now, pair[0], pair[1]); topic != nil {
			t.Fatalf("%s/%s 不应触发话题延续", pair[0], pair[1])
		}
	}
}

// 所有维度都能产出内容，且同一维度连续生成时不会只剩一个模板。
func TestAllCategoriesCompose(t *testing.T) {
	resetState(t)
	anchors := EventAnchors{
		Wishes:    []string{"去海边住两天", "把旧画补完"},
		Creations: []string{"之前做过的《雨夜车站》"},
	}
	now := eventLocalTime(2026, time.December, 21, 20, 30) // 冬至前后，节日种子可用
	stubEventRandom(t, 0.2)

	categories := []EventCategory{
		EventWeather, EventSocial, EventFood, EventNews, EventCreation,
		EventVideo, EventShopping, EventConsumption, EventTravel, EventScience,
		EventFestival, EventWish, EventChore, EventExercise, EventGame, EventBedtime,
	}
	for _, category := range categories {
		mu.Lock()
		state.Event.Scene = SceneLivingRoom
		event := buildCategoryEventLocked(category, now, anchors)
		mu.Unlock()
		if event == nil {
			t.Fatalf("%s 维度没有可用种子", category)
		}
		if event.Lead == "" || event.Detail == "" {
			t.Fatalf("%s 事件内容不完整: %+v", category, event)
		}
		if strings.Contains(event.ContextText(), agentinfo.SpeakerLunar) || strings.Contains(event.ContextText(), agentinfo.SpeakerCrystal) {
			t.Fatalf("%s 事件上下文不应携带人格名: %s", category, event.ContextText())
		}
	}

	signatures := make(map[string]bool)
	oldFloat, oldInt := eventRandFloat, eventRandInt
	sequence := 0
	eventRandFloat = func() float64 {
		sequence++
		return float64(sequence%97) / 97
	}
	eventRandInt = func(n int) int {
		sequence++
		if n <= 0 {
			return 0
		}
		return sequence % n
	}
	for i := 0; i < 40; i++ {
		mu.Lock()
		event := buildCategoryEventLocked(EventSocial, now, anchors)
		mu.Unlock()
		if event != nil {
			signatures[event.Signature] = true
		}
	}
	eventRandFloat, eventRandInt = oldFloat, oldInt
	if len(signatures) < 6 {
		t.Fatalf("同一维度重复生成过于单一，只有 %d 种签名", len(signatures))
	}
}

// 事件上下文只描述场景，不写台词、不带用户标识。
func TestEventContextText(t *testing.T) {
	event := LifeEvent{
		Category: EventWeather,
		Title:    "天气变化",
		Scene:    SceneBalcony,
		MoveFrom: SceneLivingRoom,
		MoveTo:   SceneBalcony,
		Lead:     "风把衣角吹得拍着栏杆。",
		Detail:   "远处的天色比屋里亮。",
		Spark:    "想起还有衣服没收。",
		Hook:     "问对方要不要一起收。",
		At:       time.Now().Unix(),
	}
	text := event.ContextText()
	for _, want := range []string{"## 此刻的生活", "场景：阳台", "刚从客厅过来", "由头：", "细节：", "可以聊："} {
		if !strings.Contains(text, want) {
			t.Fatalf("运行时上下文缺少 %q:\n%s", want, text)
		}
	}
	for _, forbidden := range []string{agentinfo.SpeakerLunar, agentinfo.SpeakerCrystal, "用户"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("运行时上下文不应包含 %q:\n%s", forbidden, text)
		}
	}
}

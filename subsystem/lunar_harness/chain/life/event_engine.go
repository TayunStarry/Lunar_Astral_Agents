package life

// event_engine.go 生活事件的概率、槽位、场景与内容拼接引擎。
//
// 设计要点：
//   - 只有「月华 ↔ 琉璃」的互动回合才有资格触发；真实用户回合永远不触发。
//   - 非饭点事件每回合独立掷点，基础不触发概率 0.66；安静越久概率越高，
//     并用随机最短间隔、分类冷却与每日软上限避免固定频率。
//   - 三个饭点 + 三个随机点心时段，每个槽位当天只掷一次独立概率；
//     掷失败就跳过当天，不会到点强制提醒。
//   - 全部为本地模板与权重随机，不调用模型、不访问网络，不阻塞人格回复。

import (
	"hash/fnv"
	"math/rand"
	"sort"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

const (
	// BaseEventChance 非饭点事件每回合的基础触发概率；
	// 对应的明确不触发概率是 BaseNoEventChance（0.66）。
	BaseEventChance = 0.34
	// BaseNoEventChance 基础不触发概率：每回合独立掷点，0.66 不出事件。
	BaseNoEventChance = 1 - BaseEventChance

	// eventDailySoftCap 每日软上限：超过后随机事件概率明显下调。
	eventDailySoftCap = 10
	// eventDailyHardCap 每日硬上限：随机事件不再发生（饭点槽位不受影响）。
	eventDailyHardCap = 16

	// eventCategoryCooldown 同一维度的冷却时间。
	eventCategoryCooldown = 70 * time.Minute
	// eventSceneCooldown 场景切换事件的冷却时间。
	eventSceneCooldown = 28 * time.Minute
	// eventHistoryLimit 近期事件签名保留条数，用于避免短期重复。
	eventHistoryLimit = 48
)

// 测试可替换的随机源；生产环境使用 math/rand 的进程级随机序列。
var (
	eventRandFloat = rand.Float64
	eventRandInt   = rand.Intn
)

// eventAnchorProvider 由人格链注入的联动素材提供者，受 mu 保护。
var eventAnchorProvider func() EventAnchors

// eventStateDirty 事件状态有变更、等待下一次生活 Tick 或延迟落盘。
// 人格回合里只改内存并置位，不在回复路径上做磁盘写入。
var (
	eventStateDirty    bool
	eventSaveScheduled bool
	eventSaveTimer     *time.Timer
	// eventSaveEpoch 使已到期的延迟落盘失效：同步落盘后旧定时器不得再写磁盘。
	eventSaveEpoch uint64
)

// SetEventAnchorProvider 注册愿望 / 历史创作素材的来源。
//
// 只在随机闸门通过后调用，避免每个没有事件的回合都查询演绎任务或愿望清单。
func SetEventAnchorProvider(provider func() EventAnchors) {
	mu.Lock()
	eventAnchorProvider = provider
	mu.Unlock()
}

// EventOdds 返回基础触发 / 不触发概率，便于状态栏与测试核对。
func EventOdds() (trigger, noTrigger float64) {
	return BaseEventChance, BaseNoEventChance
}

// MaybeLifeEvent 尝试为一次人格互动生成生活事件。
//
// persona / partner 可以是人格标识（lunar / crystal）或说话人名（月华 / 琉璃）；
// 只有两者恰好是不同人格时才继续。now 由调用方传入，便于测试与回放。
func MaybeLifeEvent(now time.Time, persona, partner string) *LifeEvent {
	if !isPersonaPair(persona, partner) {
		return nil
	}

	mu.Lock()
	provider := eventAnchorProvider
	dirty := ensureEventDayLocked(now)
	event, slotDirty := maybeSlotEventLocked(now, EventAnchors{})
	dirty = dirty || slotDirty
	if event == nil {
		if !randomGateLocked(now) {
			if dirty {
				markEventStateDirtyLocked()
			}
			mu.Unlock()
			return nil
		}
		// 只有随机闸门已经通过才去取愿望 / 历史创作素材；
		// 普通回合不会触碰这些外部数据。
		mu.Unlock()
		anchors := EventAnchors{}
		if provider != nil {
			anchors = provider()
		}
		mu.Lock()
		if state.Event.CountToday >= eventDailyHardCap || now.Unix() < state.Event.NextEarliest {
			if dirty {
				markEventStateDirtyLocked()
			}
			mu.Unlock()
			return nil
		}
		event = buildRandomEventLocked(now, anchors)
	}
	if event == nil {
		if dirty {
			markEventStateDirtyLocked()
		}
		mu.Unlock()
		return nil
	}

	recordEventLocked(*event, now)
	markEventStateDirtyLocked()
	mu.Unlock()
	return event
}

// markEventStateDirtyLocked 标记事件状态并在短暂延迟后异步落盘。
// 回复回合只承担一次内存标记；磁盘写入在后台定时器里完成。
func markEventStateDirtyLocked() {
	eventStateDirty = true
	if eventSaveScheduled {
		return
	}
	eventSaveScheduled = true
	eventSaveEpoch++
	epoch := eventSaveEpoch
	eventSaveTimer = time.AfterFunc(300*time.Millisecond, func() {
		mu.Lock()
		defer mu.Unlock()
		if epoch != eventSaveEpoch {
			// 已被同步落盘取代，旧定时器不再触碰磁盘。
			return
		}
		if eventStateDirty {
			saveStateLocked()
			eventStateDirty = false
		}
		eventSaveScheduled = false
		eventSaveTimer = nil
	})
}

// flushEventState 把人格回合里累积的事件状态同步写入磁盘。
//
// 它会作废尚未触发的延迟落盘，避免同一份状态被写两次；生活 Tick
// 每 200ms 调用一次，因此人格链不需要自己维护落盘协程。
func flushEventState() {
	mu.Lock()
	defer mu.Unlock()
	eventSaveEpoch++
	eventSaveScheduled = false
	if eventSaveTimer != nil {
		eventSaveTimer.Stop()
		eventSaveTimer = nil
	}
	if !eventStateDirty {
		return
	}
	saveStateLocked()
	eventStateDirty = false
}

// ==== 日期与槽位 ====

func ensureEventDayLocked(now time.Time) bool {
	changed := false
	day := now.Format("2006-01-02")
	if state.Event.Slots == nil {
		state.Event.Slots = make(map[string]EventSlot)
		changed = true
	}
	if state.Event.CategoryAt == nil {
		state.Event.CategoryAt = make(map[string]int64)
		changed = true
	}
	if state.Event.Scene == "" {
		state.Event.Scene = SceneLivingRoom
		changed = true
	}
	if state.Event.Day != day {
		state.Event.Day = day
		state.Event.CountToday = 0
		state.Event.Slots = make(map[string]EventSlot)
		changed = true
	}
	for key := range state.Event.Slots {
		if !strings.HasPrefix(key, day+"|") {
			delete(state.Event.Slots, key)
			changed = true
		}
	}
	if state.Event.SnackDay != day || len(state.Event.SnackTimes) != len(snackRanges) {
		times := make([]string, 0, len(snackRanges))
		for _, span := range snackRanges {
			minute := span.Start + eventRandInt(span.End-span.Start+1)
			times = append(times, formatClock(minute))
		}
		state.Event.SnackDay = day
		state.Event.SnackTimes = times
		changed = true
	}
	return changed
}

type slotSpec struct {
	ID       string
	Label    string
	Title    string
	Category EventCategory
	Start    int
	Window   int
	Chance   float64
	Scene    string
	Menus    []string
	Details  []string
	Hooks    []string
}

// allSlotSpecsLocked 把三个饭点与三个随机点心时段展开成统一槽位。
func allSlotSpecsLocked() []slotSpec {
	out := make([]slotSpec, 0, len(mealSpecs)+len(snackRanges))
	for _, spec := range mealSpecs {
		out = append(out, slotSpec{
			ID:       spec.ID,
			Label:    spec.Label,
			Title:    spec.Title,
			Category: EventMeal,
			Start:    spec.Start,
			Window:   spec.Window,
			Chance:   spec.Chance,
			Scene:    spec.Scene,
			Menus:    spec.Menus,
			Details:  spec.Details,
			Hooks:    spec.Hooks,
		})
	}
	for index, span := range snackRanges {
		if index >= len(state.Event.SnackTimes) {
			continue
		}
		minute, ok := parseClock(state.Event.SnackTimes[index])
		if !ok {
			continue
		}
		out = append(out, slotSpec{
			ID:       "snack-" + string(rune('0'+index)),
			Label:    span.Label,
			Title:    span.Label,
			Category: EventSnack,
			Start:    minute - 10,
			Window:   45,
			Chance:   span.Chance,
			Scene:    span.Scene,
			Menus:    span.Menus,
			Details:  span.Detail,
			Hooks:    span.Hooks,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

func parseClock(value string) (int, bool) {
	value = strings.TrimSpace(value)
	parts := strings.Split(value, ":")
	if len(parts) != 2 {
		return 0, false
	}
	hour := 0
	minute := 0
	for _, ch := range parts[0] {
		if ch < '0' || ch > '9' {
			return 0, false
		}
		hour = hour*10 + int(ch-'0')
	}
	for _, ch := range parts[1] {
		if ch < '0' || ch > '9' {
			return 0, false
		}
		minute = minute*10 + int(ch-'0')
	}
	if hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return 0, false
	}
	return hour*60 + minute, true
}

func slotBounds(now time.Time, spec slotSpec) (time.Time, time.Time) {
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).
		Add(time.Duration(spec.Start) * time.Minute)
	return start, start.Add(time.Duration(spec.Window) * time.Minute)
}

func slotKey(day, id string) string {
	return day + "|" + id
}

// maybeSlotEventLocked 处理当天饭点 / 点心槽位。
//
// 每个槽位只在第一次落入窗口时掷一次独立概率；失败标记 skipped，
// 成功则在窗口内随机一个触发时刻。窗口结束仍未触发则标记 missed。
func maybeSlotEventLocked(now time.Time, anchors EventAnchors) (*LifeEvent, bool) {
	dirty := false
	day := state.Event.Day
	for _, spec := range allSlotSpecsLocked() {
		start, end := slotBounds(now, spec)
		key := slotKey(day, spec.ID)
		slot, exists := state.Event.Slots[key]
		if !exists {
			if now.Before(start) {
				continue
			}
			if now.After(end) {
				state.Event.Slots[key] = EventSlot{Status: "missed"}
				dirty = true
				continue
			}
			if eventRandFloat() >= spec.Chance {
				state.Event.Slots[key] = EventSlot{Status: "skipped"}
				dirty = true
				continue
			}
			fireAt := start.Add(time.Duration(eventRandInt(spec.Window+1)) * time.Minute)
			state.Event.Slots[key] = EventSlot{Status: "planned", FireAt: fireAt.Unix()}
			dirty = true
			slot = state.Event.Slots[key]
			exists = true
		}
		if !exists || slot.Status != "planned" {
			continue
		}
		if now.After(end) {
			state.Event.Slots[key] = EventSlot{Status: "missed"}
			dirty = true
			continue
		}
		if now.Unix() < slot.FireAt {
			continue
		}
		if now.Unix() < state.Event.NextEarliest {
			continue
		}
		state.Event.Slots[key] = EventSlot{Status: "fired", FireAt: slot.FireAt}
		dirty = true
		return buildSlotEvent(spec, now, anchors), true
	}
	return nil, dirty
}

// ==== 非饭点随机事件 ====

// randomGateLocked 判断本轮非饭点事件是否通过闸门。
//
// 闸门只做每日上限、最短间隔与概率掷点；通过后才去取联动素材并选维度，
// 避免没有事件的回合反复查询愿望 / 演绎任务。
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

// buildRandomEventLocked 在闸门已通过后选择维度并生成事件。
func buildRandomEventLocked(now time.Time, anchors EventAnchors) *LifeEvent {
	category := pickCategoryLocked(now, anchors)
	if category == "" {
		return nil
	}
	if category == EventScene {
		return buildSceneEventLocked(now)
	}
	return buildCategoryEventLocked(category, now, anchors)
}

// eventChanceAfterSilence 安静越久越容易发生，但始终保留不触发空间。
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

// scenePressureLocked 在非客厅 / 非卧室场景停留过久时优先安排一次场景切换。
func scenePressureLocked(now time.Time) (EventCategory, bool) {
	scene := state.Event.Scene
	if scene == "" || scene == SceneLivingRoom || scene == SceneBedroom || scene == SceneBed {
		return "", false
	}
	if len(sceneMoves[scene]) == 0 {
		return "", false
	}
	if last := state.Event.CategoryAt[string(EventScene)]; last > 0 {
		threshold := 90 * time.Minute
		if scene == SceneDining || scene == SceneKitchen {
			threshold = 60 * time.Minute
		}
		if now.Sub(time.Unix(last, 0)) < threshold {
			return "", false
		}
	}
	if eventRandFloat() >= 0.6 {
		return "", false
	}
	return EventScene, true
}

func pickCategoryLocked(now time.Time, anchors EventAnchors) EventCategory {
	// 场景压力：在餐桌 / 厨房 / 阳台等位置停留超过 90 分钟时，
	// 给一次较高的「换个地方」机会，避免场景事件太少导致一直困在同一处。
	if category, ok := scenePressureLocked(now); ok {
		return category
	}
	band := eventBandOf(now)
	scene := state.Event.Scene
	festival, _ := festivalNear(now)
	weighted := make([]weightedChoice, 0, len(eventWeightTable))
	for _, row := range eventWeightTable {
		category := row.Category
		if category == EventMeal || category == EventSnack {
			continue
		}
		weight := eventWeightFor(category, band)
		if weight <= 0 {
			continue
		}
		switch category {
		case EventFestival:
			if festival == "" {
				weight = 0
			} else {
				weight *= 2.2
			}
		case EventBedtime:
			if band != bandNight && band != bandDeepNight {
				weight = 0
			} else if scene == SceneBed || scene == SceneBedroom {
				weight *= 1.6
			}
		case EventCreation:
			if len(anchors.Creations) == 0 {
				weight *= 0.35
			} else {
				weight *= 1.6
			}
		case EventWish:
			if len(anchors.Wishes) == 0 {
				weight *= 0.3
			} else {
				weight *= 1.5
			}
		case EventChore:
			if nearMeal(now, 90, 95) {
				weight *= 1.5
			}
		case EventFood:
			if nearMeal(now, 70, 0) {
				weight *= 1.35
			}
			if nearMeal(now, 0, 45) {
				weight *= 0.7
			}
		case EventExercise:
			if band == bandMorning || band == bandEvening {
				weight *= 1.3
			}
		case EventGame:
			if band == bandEvening || band == bandNight {
				weight *= 1.3
			}
			if band == bandDeepNight {
				weight *= 0.6
			}
		case EventVideo:
			if band == bandNight {
				weight *= 1.2
			}
		case EventScene:
			if len(sceneMoves[scene]) == 0 {
				weight = 0
			}
		case EventSocial, EventNews:
			if band == bandDeepNight {
				weight *= 0.5
			}
		}
		if last, ok := state.Event.CategoryAt[string(category)]; ok {
			since := now.Sub(time.Unix(last, 0))
			cooldown := eventCategoryCooldown
			if category == EventScene {
				cooldown = eventSceneCooldown
			}
			if since < cooldown {
				weight *= 0.15
			}
		}
		if category == state.Event.LastCategory {
			weight *= 0.2
		}
		if weight > 0 {
			weighted = append(weighted, weightedChoice{weight: weight, value: string(category)})
		}
	}
	picked := pickWeighted(weighted)
	if picked == "" {
		return EventWeather
	}
	return EventCategory(picked)
}

// nearMeal 判断当前时刻是否落在某个饭点前后窗口内。
func nearMeal(now time.Time, before, after int) bool {
	minute := now.Hour()*60 + now.Minute()
	for _, spec := range mealSpecs {
		if minute >= spec.Start-before && minute <= spec.Start+after {
			return true
		}
	}
	return false
}

// ==== 内容构建 ====

func buildSlotEvent(spec slotSpec, now time.Time, anchors EventAnchors) *LifeEvent {
	scene := state.Event.Scene
	detailParts := make([]string, 0, 3)
	for _, item := range pickN(spec.Details, 2) {
		detailParts = append(detailParts, resolveEventText(item, now, anchors, scene, "", ""))
	}
	if sensory := pickOne(sceneSensory[spec.Scene]); sensory != "" {
		detailParts = append(detailParts, sensory)
	}
	title := spec.Title
	if title == "" {
		title = spec.Label
	}
	menu := pickOne(spec.Menus)
	var lead string
	if spec.Category == EventMeal {
		lead = "到了" + spec.Label + "的点，今天想弄点" + menu + "。"
	} else {
		lead = "到了" + spec.Label + "的时候，手边正好有" + menu + "。"
	}
	event := &LifeEvent{
		Category: spec.Category,
		Slot:     spec.ID,
		Seed:     spec.ID,
		Title:    title,
		Scene:    spec.Scene,
		Lead:     lead,
		Detail:   joinSentences(detailParts),
		Spark:    maybeSpark(spec.Category, now),
		Hook:     pickOne(spec.Hooks),
		At:       now.Unix(),
	}
	if scene != "" && scene != spec.Scene {
		event.MoveFrom = scene
		event.MoveTo = spec.Scene
	}
	event.Signature = eventSignature(event)
	event.ID = event.Signature
	return event
}

func buildCategoryEventLocked(category EventCategory, now time.Time, anchors EventAnchors) *LifeEvent {
	band := eventBandOf(now)
	scene := state.Event.Scene
	seed, ok := pickSeedLocked(category, band, scene, now, anchors)
	if !ok {
		return nil
	}
	season := seasonOf(now)
	weatherA, weatherB := pickWeatherPair(season)

	details := make([]string, 0, 3)
	for _, item := range pickN(seed.Details, 2) {
		details = append(details, resolveEventText(item, now, anchors, scene, weatherA, weatherB))
	}
	if len(details) == 0 {
		if sensory := pickOne(sceneSensory[scene]); sensory != "" {
			details = append(details, sensory)
		}
	}
	eventScene := scene
	if seed.ForceScene != "" {
		eventScene = seed.ForceScene
	}
	hook := pickOne(seed.Hooks)
	if hook == "" {
		hook = pickOne(genericHooks)
	}
	event := &LifeEvent{
		Category: category,
		Seed:     seed.ID,
		Title:    eventCategoryTitle(category),
		Scene:    eventScene,
		Lead:     resolveEventText(seed.Lead, now, anchors, scene, weatherA, weatherB),
		Detail:   joinSentences(details),
		Spark:    maybeSpark(category, now),
		Hook:     resolveEventText(hook, now, anchors, scene, weatherA, weatherB),
		At:       now.Unix(),
	}
	if eventScene != scene {
		event.MoveFrom = scene
		event.MoveTo = eventScene
	}
	event.Signature = eventSignature(event)
	event.ID = event.Signature
	return event
}

func buildSceneEventLocked(now time.Time) *LifeEvent {
	scene := state.Event.Scene
	moves := sceneMoves[scene]
	if len(moves) == 0 {
		return nil
	}
	move := moves[eventRandInt(len(moves))]
	details := make([]string, 0, 2)
	if sensory := pickOne(sceneSensory[move.To]); sensory != "" {
		details = append(details, "到了"+move.To+"，"+sensory+"。")
	}
	if sensory := pickOne(sceneSensory[scene]); sensory != "" {
		details = append(details, "身后还留着刚才的"+sensory+"。")
	}
	event := &LifeEvent{
		Category: EventScene,
		Title:    "换个地方",
		Scene:    move.To,
		MoveFrom: scene,
		MoveTo:   move.To,
		Lead:     move.Lead + "。",
		Detail:   joinSentences(details),
		Spark:    maybeSpark(EventScene, now),
		Hook:     pickOne([]string{"问对方要不要一起", "说一句这里比刚才安静", "让对方猜自己为什么忽然换地方"}),
		At:       now.Unix(),
	}
	event.Signature = eventSignature(event)
	event.ID = event.Signature
	return event
}

// pickSeedLocked 在当前时间带、场景与素材条件下抽取一个内容种子。
func pickSeedLocked(category EventCategory, band eventBand, scene string, now time.Time, anchors EventAnchors) (eventSeed, bool) {
	candidates := make([]eventSeed, 0, 4)
	for _, seed := range eventSeeds[category] {
		if !eventBandAllowed(seed, band) {
			continue
		}
		if seed.ForceScene == "" && !eventSceneAllowed(seed, scene) {
			continue
		}
		if seed.Anchor == "creation" && len(anchors.Creations) == 0 {
			continue
		}
		if seed.Anchor == "wish" && len(anchors.Wishes) == 0 {
			continue
		}
		if seed.Anchor == "festival" {
			if name, _ := festivalNear(now); name == "" {
				continue
			}
		}
		if seedRecentlyUsedLocked(seed.ID) {
			continue
		}
		candidates = append(candidates, seed)
	}
	if len(candidates) == 0 {
		for _, seed := range eventSeeds[category] {
			if !eventBandAllowed(seed, band) {
				continue
			}
			if seed.ForceScene == "" && !eventSceneAllowed(seed, scene) {
				continue
			}
			if seed.Anchor == "creation" && len(anchors.Creations) == 0 {
				continue
			}
			if seed.Anchor == "wish" && len(anchors.Wishes) == 0 {
				continue
			}
			if seed.Anchor == "festival" {
				if name, _ := festivalNear(now); name == "" {
					continue
				}
			}
			candidates = append(candidates, seed)
		}
	}
	if len(candidates) == 0 {
		return eventSeed{}, false
	}
	choices := make([]weightedChoice, 0, len(candidates))
	for _, seed := range candidates {
		weight := seed.Weight
		if weight <= 0 {
			weight = 1
		}
		choices = append(choices, weightedChoice{weight: weight, value: seed.ID})
	}
	picked := pickWeighted(choices)
	for _, seed := range candidates {
		if seed.ID == picked {
			return seed, true
		}
	}
	return candidates[0], true
}

func seedRecentlyUsedLocked(id string) bool {
	start := len(state.Event.History) - 10
	if start < 0 {
		start = 0
	}
	needle := "|" + id + "|"
	for _, signature := range state.Event.History[start:] {
		if strings.Contains(signature, needle) {
			return true
		}
	}
	return false
}

// resolveEventText 替换事件模板里的占位符。
func resolveEventText(text string, now time.Time, anchors EventAnchors, scene, weatherA, weatherB string) string {
	if text == "" {
		return ""
	}
	season := seasonOf(now)
	replacements := map[string]string{
		"{weather}":        weatherA,
		"{weather_detail}": weatherB,
		"{weather_action}": pickOne(seasonalActions[season]),
		"{season}":         season,
		"{sensory}":        pickOne(sceneSensory[scene]),
		"{creation}":       pickCreation(anchors),
		"{wish}":           pickWish(anchors),
		"{festival}":       festivalName(now),
	}
	for placeholder, value := range replacements {
		text = strings.ReplaceAll(text, placeholder, value)
	}
	return text
}

func pickWeatherPair(season string) (string, string) {
	pool := seasonalWeather[season]
	if len(pool) == 0 {
		return "", ""
	}
	first := pickOne(pool)
	second := first
	if len(pool) > 1 {
		for attempt := 0; attempt < 3 && second == first; attempt++ {
			second = pickOne(pool)
		}
	}
	if second == first {
		second = ""
	}
	return first, second
}

func pickCreation(anchors EventAnchors) string {
	if len(anchors.Creations) == 0 {
		return "之前那张没做完的画"
	}
	return pickOne(anchors.Creations)
}

func pickWish(anchors EventAnchors) string {
	if len(anchors.Wishes) == 0 {
		return "清单上一直没做的那件事"
	}
	return pickOne(anchors.Wishes)
}

func festivalName(now time.Time) string {
	if name, _ := festivalNear(now); name != "" {
		return name
	}
	return "最近的那个节日"
}

func maybeSpark(category EventCategory, now time.Time) string {
	if eventRandFloat() >= 0.55 {
		return ""
	}
	compatible := sparkCompatibility[category]
	if len(compatible) == 0 {
		return ""
	}
	band := eventBandOf(now)
	eligible := make([]EventCategory, 0, len(compatible))
	for _, candidate := range compatible {
		if candidate == EventBedtime && band != bandNight && band != bandDeepNight {
			continue
		}
		if candidate == EventFestival {
			if name, _ := festivalNear(now); name == "" {
				continue
			}
		}
		eligible = append(eligible, candidate)
	}
	if len(eligible) == 0 {
		return ""
	}
	sparkCategory := eligible[eventRandInt(len(eligible))]
	pool := eventSparks[sparkCategory]
	if len(pool) == 0 {
		return ""
	}
	return pickOne(pool)
}

func eventSignature(event *LifeEvent) string {
	hasher := fnv.New32a()
	_, _ = hasher.Write([]byte(event.Category))
	_, _ = hasher.Write([]byte("|"))
	_, _ = hasher.Write([]byte(event.Seed))
	_, _ = hasher.Write([]byte("|"))
	_, _ = hasher.Write([]byte(event.Scene))
	_, _ = hasher.Write([]byte("|"))
	_, _ = hasher.Write([]byte(event.Lead))
	_, _ = hasher.Write([]byte("|"))
	_, _ = hasher.Write([]byte(event.Detail))
	_, _ = hasher.Write([]byte("|"))
	_, _ = hasher.Write([]byte(event.Hook))
	return string(event.Category) + "|" + event.Seed + "|" + event.Scene + "|" + shortHash(hasher.Sum32())
}

func shortHash(value uint32) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, 8)
	for shift := 28; shift >= 0; shift -= 4 {
		out = append(out, digits[(value>>uint(shift))&0xf])
	}
	return string(out)
}

func eventCategoryTitle(category EventCategory) string {
	switch category {
	case EventWeather:
		return "天气变化"
	case EventSocial:
		return "身边趣闻"
	case EventFood:
		return "和吃有关"
	case EventNews:
		return "网上刷到"
	case EventCreation:
		return "旧作回想"
	case EventVideo:
		return "视频推荐"
	case EventShopping:
		return "逛街购物"
	case EventConsumption:
		return "想买点什么"
	case EventTravel:
		return "想去的地方"
	case EventScience:
		return "冷知识"
	case EventFestival:
		return "节日气氛"
	case EventWish:
		return "愿望清单"
	case EventChore:
		return "家务琐事"
	case EventExercise:
		return "活动一下"
	case EventGame:
		return "游戏"
	case EventBedtime:
		return "睡前"
	case EventScene:
		return "换个地方"
	case EventMeal:
		return "饭点"
	case EventSnack:
		return "点心时间"
	default:
		return "生活片段"
	}
}

// ==== 记录与状态 ====

func recordEventLocked(event LifeEvent, now time.Time) {
	state.Event.CountToday++
	state.Event.LastAt = now.Unix()
	state.Event.NextEarliest = now.Add(time.Duration(12+eventRandInt(17)) * time.Minute).Unix()
	state.Event.LastCategory = event.Category
	state.Event.LastTitle = event.Title
	state.Event.LastLead = event.Lead
	if state.Event.CategoryAt == nil {
		state.Event.CategoryAt = make(map[string]int64)
	}
	state.Event.CategoryAt[string(event.Category)] = now.Unix()
	if event.MoveTo != "" {
		state.Event.Scene = event.MoveTo
	}
	state.Event.History = append(state.Event.History, event.Signature)
	if len(state.Event.History) > eventHistoryLimit {
		state.Event.History = state.Event.History[len(state.Event.History)-eventHistoryLimit:]
	}
}

// ==== 通用工具 ====

type weightedChoice struct {
	weight float64
	value  string
}

func pickWeighted(choices []weightedChoice) string {
	total := 0.0
	for _, choice := range choices {
		if choice.weight > 0 {
			total += choice.weight
		}
	}
	if total <= 0 {
		return ""
	}
	roll := eventRandFloat() * total
	last := ""
	for _, choice := range choices {
		if choice.weight <= 0 {
			continue
		}
		last = choice.value
		roll -= choice.weight
		if roll <= 0 {
			return choice.value
		}
	}
	return last
}

func pickOne(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[eventRandInt(len(values))]
}

func pickN(values []string, count int) []string {
	if count <= 0 || len(values) == 0 {
		return nil
	}
	if count > len(values) {
		count = len(values)
	}
	indexes := make([]int, len(values))
	for i := range indexes {
		indexes[i] = i
	}
	// 只打乱前 count 个位置，避免为两条细节做整表洗牌。
	for i := 0; i < count; i++ {
		j := i + eventRandInt(len(indexes)-i)
		indexes[i], indexes[j] = indexes[j], indexes[i]
	}
	out := make([]string, 0, count)
	for _, index := range indexes[:count] {
		if value := strings.TrimSpace(values[index]); value != "" {
			out = append(out, value)
		}
	}
	return out
}

func joinSentences(parts []string) string {
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		out = append(out, sentence(part))
	}
	return strings.Join(out, "")
}

func sentence(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	runes := []rune(text)
	switch runes[len(runes)-1] {
	case '。', '！', '？', '…', '~', '～':
		return text
	default:
		return text + "。"
	}
}

func isPersonaPair(persona, partner string) bool {
	left := personaIDOf(persona)
	right := personaIDOf(partner)
	return left != "" && right != "" && left != right
}

func personaIDOf(value string) string {
	switch strings.TrimSpace(value) {
	case agentinfo.PersonaLunar, agentinfo.SpeakerLunar:
		return agentinfo.PersonaLunar
	case agentinfo.PersonaCrystal, agentinfo.SpeakerCrystal:
		return agentinfo.PersonaCrystal
	default:
		return ""
	}
}

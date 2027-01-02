package petstate

// state.go 统一状态的持久化与全部数值规则。
//
// 并发口径：所有读写都在 mu 保护下完成；状态文件位于 LocalDir 下的
// database/json/pet_state.json。LocalDir 改变（测试隔离）时自动从新目录重载。

import (
	"encoding/json"
	"math"
	"strings"
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/persistence"
)

const moduleName = "PetState"

var (
	mu          sync.Mutex
	state       State
	loaded      bool
	loadedDir   string
	stateRev    uint64
	hookMu      sync.Mutex
	emotionHook func(persona, label string, strength float64)
)

// SetEmotionHook 注入心情联动钩子：数值心情变化后同步推进人格情绪向量。
func SetEmotionHook(hook func(persona, label string, strength float64)) {
	hookMu.Lock()
	emotionHook = hook
	hookMu.Unlock()
}

func notifyEmotionHook(persona, label string, strength float64) {
	hookMu.Lock()
	hook := emotionHook
	hookMu.Unlock()
	if hook != nil {
		hook(persona, label, strength)
	}
}

func clampInt(value, minValue, maxValue int) int {
	if value < minValue {
		return minValue
	}
	if value > maxValue {
		return maxValue
	}
	return value
}

func defaultState() State {
	return State{
		Version: StateVersion,
		Coins:   InitialCoins,
		Satiety: map[string]int{
			PersonaLunar:   SatietyInitial,
			PersonaCrystal: SatietyInitial,
		},
		Mood: map[string]int{
			PersonaLunar:   MoodInitial,
			PersonaCrystal: MoodInitial,
		},
		MoodDrainMicro: map[string]int64{},
	}
}

// normalizeStateLocked 修正磁盘数据或旧数据的非法取值，保证后续计算的边界安全。
func normalizeStateLocked(st *State) {
	if st.Version <= 0 {
		st.Version = StateVersion
	}
	st.Coins = clampInt(st.Coins, 0, CoinsMax)
	if st.Satiety == nil {
		st.Satiety = map[string]int{}
	}
	if st.Mood == nil {
		st.Mood = map[string]int{}
	}
	if st.MoodDrainMicro == nil {
		st.MoodDrainMicro = map[string]int64{}
	}
	for _, persona := range []string{PersonaLunar, PersonaCrystal} {
		satiety, ok := st.Satiety[persona]
		if !ok {
			satiety = SatietyInitial
		}
		st.Satiety[persona] = clampInt(satiety, 0, SatietyMax)
		mood, ok := st.Mood[persona]
		if !ok {
			mood = MoodInitial
		}
		st.Mood[persona] = clampInt(mood, MoodMin, MoodMax)
		if st.MoodDrainMicro[persona] < 0 {
			st.MoodDrainMicro[persona] = 0
		}
	}
	if len(st.Inventory) > 0 {
		kept := st.Inventory[:0]
		for _, batch := range st.Inventory {
			if batch.Count <= 0 || batch.Kind == "" {
				continue
			}
			if batch.Label == "" {
				if food, ok := FoodByKind(batch.Kind); ok {
					batch.Label = food.Label
				}
			}
			kept = append(kept, batch)
		}
		st.Inventory = kept
	}
	if len(st.Records) > PurchaseRecordLimit {
		st.Records = append([]PurchaseRecord(nil), st.Records[len(st.Records)-PurchaseRecordLimit:]...)
	}
	if len(st.Meals) > MealRecordLimit {
		st.Meals = append([]MealRecord(nil), st.Meals[len(st.Meals)-MealRecordLimit:]...)
	}
	for i := range st.Meals {
		meal := &st.Meals[i]
		if meal.Persona == "" {
			meal.Persona = PersonaLunar
		}
		if meal.Label == "" && meal.Kind != "" {
			if food, ok := FoodByKind(meal.Kind); ok {
				meal.Label = food.Label
			}
		}
	}
}

// ensureLoadedLocked 在首次访问或 LocalDir 变化时从磁盘装载统一状态。
func ensureLoadedLocked() {
	if loaded && loadedDir == config.LocalDir {
		return
	}
	st := defaultState()
	if raw, ok := persistence.ReadFileBytes(stateFile); ok && len(raw) > 0 {
		var disk State
		if err := json.Unmarshal(raw, &disk); err == nil {
			st = disk
		} else {
			logger.Warn(moduleName, "统一状态文件解析失败，回落默认状态: %v", err)
		}
	}
	normalizeStateLocked(&st)
	state = st
	loaded = true
	loadedDir = config.LocalDir
	stateRev++
}

// saveChangeLocked 在状态发生可见变化后落盘并推进版本号。
func saveChangeLocked(now time.Time) {
	stateRev++
	if !now.IsZero() {
		state.UpdatedAt = now.UnixMilli()
	}
	raw, err := json.MarshalIndent(&state, "", "  ")
	if err != nil {
		logger.Warn(moduleName, "统一状态序列化失败: %v", err)
		return
	}
	if err := persistence.WriteFileAtomic(stateFile, raw); err != nil {
		logger.Warn(moduleName, "写入统一状态失败: %v", err)
	}
}

// purgeExpiredLocked 清理已过期的库存（保质期 1 天）。
func purgeExpiredLocked(now time.Time) bool {
	nowMS := now.UnixMilli()
	if len(state.Inventory) == 0 {
		return false
	}
	kept := state.Inventory[:0]
	changed := false
	for _, batch := range state.Inventory {
		if batch.Count <= 0 {
			changed = true
			continue
		}
		if batch.ExpiresAt <= nowMS {
			changed = true
			continue
		}
		kept = append(kept, batch)
	}
	if changed {
		state.Inventory = kept
	}
	return changed
}

// ensureDailyLocked 每个自然日检测一次余额并发放小额基础星月币，同时清理过期库存。
func ensureDailyLocked(now time.Time) (granted int, changed bool) {
	if purgeExpiredLocked(now) {
		changed = true
	}
	today := now.Format("2006-01-02")
	if state.LastDailyDay != today {
		state.LastDailyDay = today
		changed = true
		if state.Coins < DailyAllowanceThreshold {
			before := state.Coins
			state.Coins = clampInt(state.Coins+DailyAllowanceAmount, 0, CoinsMax)
			granted = state.Coins - before
		}
	}
	return granted, changed
}

// stockCountLocked 某类食物当前库存总数。
func stockCountLocked(kind string) int {
	total := 0
	for _, batch := range state.Inventory {
		if batch.Kind == kind {
			total += batch.Count
		}
	}
	return total
}

// EnsureDaily 执行一次自然日检测（余额低于 99 发放 30 星月币，清理过期库存）。
func EnsureDaily(now time.Time) int {
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	granted, changed := ensureDailyLocked(now)
	if changed {
		saveChangeLocked(now)
	}
	return granted
}

// Snapshot 返回统一状态快照（会触发每日检测与过期清理，并清理到期库存）。
func Snapshot(now time.Time) Status {
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	if _, changed := ensureDailyLocked(now); changed {
		saveChangeLocked(now)
	}
	snap := Status{
		Coins:      state.Coins,
		Satiety:    map[string]int{},
		Mood:       map[string]int{},
		HasShopPos: state.HasShopPos,
		ShopX:      state.ShopX,
		ShopY:      state.ShopY,
		Today:      now.Format("2006-01-02"),
		Version:    stateRev,
	}
	for persona, value := range state.Satiety {
		snap.Satiety[persona] = value
	}
	for persona, value := range state.Mood {
		snap.Mood[persona] = value
	}
	// 库存按食物目录顺序聚合，方便小卖铺直接渲染。
	type aggregate struct {
		item InventoryItem
	}
	byKind := map[string]*aggregate{}
	for _, batch := range state.Inventory {
		agg, ok := byKind[batch.Kind]
		if !ok {
			agg = &aggregate{item: InventoryItem{Kind: batch.Kind, Label: batch.Label, ExpiresAt: batch.ExpiresAt}}
			byKind[batch.Kind] = agg
		}
		agg.item.Count += batch.Count
		if batch.ExpiresAt > 0 && (agg.item.ExpiresAt == 0 || batch.ExpiresAt < agg.item.ExpiresAt) {
			agg.item.ExpiresAt = batch.ExpiresAt
		}
	}
	for _, food := range foodCatalog {
		if agg, ok := byKind[food.Kind]; ok {
			if agg.item.Label == "" {
				agg.item.Label = food.Label
			}
			snap.Inventory = append(snap.Inventory, agg.item)
			delete(byKind, food.Kind)
		}
	}
	for _, agg := range byKind {
		snap.Inventory = append(snap.Inventory, agg.item)
	}
	records := make([]PurchaseRecord, 0, len(state.Records))
	for i := len(state.Records) - 1; i >= 0; i-- {
		records = append(records, state.Records[i])
	}
	snap.Records = records
	if len(state.Meals) > 0 {
		meals := make([]MealRecord, 0, len(state.Meals))
		for i := len(state.Meals) - 1; i >= 0; i-- {
			meals = append(meals, state.Meals[i])
		}
		snap.Meals = meals
	}
	return snap
}

// Tick 推进时间相关的状态：过期清理、每日发放、饥饿心情流失。
//
// freeActive 表示月华当前处于自由移动状态（随机位移 / 追随鼠标 / 显示按键 /
// 待机 / 小卖铺觅食等自主行为）；仅当饱食度低于总上限 50% 且处于自由移动时，
// 心情值按固定速率持续下降。
func Tick(now time.Time, freeActive bool, dt time.Duration) {
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	_, changed := ensureDailyLocked(now)
	if freeActive && dt > 0 {
		stepMS := dt.Milliseconds()
		if stepMS > 0 && state.Satiety[PersonaLunar] < HungryThreshold {
			// 以微点（1 点 = 1,000,000）累计，避免 16ms / 33ms 单拍整除截断导致流失速率偏低甚至归零。
			acc := state.MoodDrainMicro[PersonaLunar] + stepMS*int64(HungryMoodDrainMilliPerMinute)*1000/60000
			if acc >= 1_000_000 {
				points := int(acc / 1_000_000)
				acc %= 1_000_000
				before := state.Mood[PersonaLunar]
				state.Mood[PersonaLunar] = clampInt(before-points, MoodMin, MoodMax)
				if state.Mood[PersonaLunar] != before {
					changed = true
				}
			}
			// 未满 1 点的余量只更新内存累计，不触发落盘；每降满 1 点或清零时才写盘，
			// 避免 30/60fps 节拍下每秒数十次写状态文件。
			if state.MoodDrainMicro[PersonaLunar] != acc {
				state.MoodDrainMicro[PersonaLunar] = acc
			}
		} else if state.MoodDrainMicro[PersonaLunar] != 0 {
			state.MoodDrainMicro[PersonaLunar] = 0
			changed = true
		}
	}
	if changed {
		saveChangeLocked(now)
	}
}

// Buy 在小卖铺购买 qty 份食物：扣减星月币、写入库存批次与购买记录。
func Buy(now time.Time, buyer, kind string, qty int) (BuyOutcome, error) {
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	purged := purgeExpiredLocked(now)
	food, ok := FoodByKind(kind)
	if !ok {
		if purged {
			saveChangeLocked(now)
		}
		return BuyOutcome{}, ErrUnknownFood
	}
	if qty <= 0 {
		if purged {
			saveChangeLocked(now)
		}
		return BuyOutcome{}, ErrInvalidQuantity
	}
	if stockCountLocked(kind)+qty > InventoryMaxPerKind {
		if purged {
			saveChangeLocked(now)
		}
		return BuyOutcome{}, ErrStockFull
	}
	total := food.Price * qty
	if total > state.Coins {
		if purged {
			saveChangeLocked(now)
		}
		return BuyOutcome{}, ErrInsufficientCoins
	}
	buyer = strings.TrimSpace(buyer)
	if buyer == "" {
		buyer = "玩家"
	}
	state.Coins -= total
	nowMS := now.UnixMilli()
	state.Inventory = append(state.Inventory, InventoryBatch{
		Kind:      food.Kind,
		Label:     food.Label,
		Count:     qty,
		BoughtAt:  nowMS,
		ExpiresAt: now.Add(InventoryShelfLife).UnixMilli(),
	})
	state.Records = append(state.Records, PurchaseRecord{
		At:        nowMS,
		Buyer:     buyer,
		Kind:      food.Kind,
		Label:     food.Label,
		Count:     qty,
		UnitPrice: food.Price,
		Total:     total,
	})
	if len(state.Records) > PurchaseRecordLimit {
		state.Records = append([]PurchaseRecord(nil), state.Records[len(state.Records)-PurchaseRecordLimit:]...)
	}
	saveChangeLocked(now)
	return BuyOutcome{Food: food, Count: qty, TotalPrice: total, CoinsAfter: state.Coins}, nil
}

// applyFeedLocked 把一份食物作用于指定人格（调用方需持锁且已移除库存），并记录实际进食。
//
// 规则：
//   - 玩家投喂：饱食度 + 食物配置值，心情值 + 食物配置值（额外心情值）；
//   - 月华自行进食：只恢复饱食度；仅当进食前饱食度处于舒适区间时增加心情值；
//   - 进食后饱食度高于吃撑阈值：判定吃撑，心情值下降。
func applyFeedLocked(now time.Time, persona string, food Food, byPlayer bool, source string) FeedOutcome {
	satietyBefore := state.Satiety[persona]
	satietyAfter := clampInt(satietyBefore+food.Satiety, 0, SatietyMax)
	moodBefore := state.Mood[persona]
	delta := 0
	if byPlayer {
		delta += food.Mood
	} else if satietyBefore >= ComfortableMinSatiety && satietyBefore <= ComfortableMaxSatiety {
		delta += food.Mood
	}
	overstuffed := satietyAfter > OverfullThreshold
	if overstuffed {
		delta -= OverfullMoodPenalty
	}
	moodAfter := clampInt(moodBefore+delta, MoodMin, MoodMax)
	state.Satiety[persona] = satietyAfter
	state.Mood[persona] = moodAfter
	out := FeedOutcome{
		At:            now.UnixMilli(),
		Source:        source,
		Food:          food,
		ByPlayer:      byPlayer,
		SatietyBefore: satietyBefore,
		SatietyAfter:  satietyAfter,
		MoodBefore:    moodBefore,
		MoodAfter:     moodAfter,
		MoodDelta:     moodAfter - moodBefore,
		Overstuffed:   overstuffed,
	}
	state.Meals = append(state.Meals, MealRecord{
		At:            out.At,
		Persona:       persona,
		Kind:          food.Kind,
		Label:         food.Label,
		Source:        source,
		SatietyBefore: out.SatietyBefore,
		SatietyAfter:  out.SatietyAfter,
		MoodDelta:     out.MoodDelta,
		Overstuffed:   out.Overstuffed,
	})
	if len(state.Meals) > MealRecordLimit {
		state.Meals = append([]MealRecord(nil), state.Meals[len(state.Meals)-MealRecordLimit:]...)
	}
	return out
}

func feedHookArgs(out FeedOutcome) (string, float64, bool) {
	if out.MoodDelta == 0 {
		return "", 0, false
	}
	if out.MoodDelta > 0 {
		strength := 0.15 + math.Min(0.25, float64(out.MoodDelta)/40)
		return "开心", strength, true
	}
	strength := 0.15 + math.Min(0.25, float64(-out.MoodDelta)/40)
	return "失望", strength, true
}

// FeedFromInventory 从库存取出一份指定食物喂给指定人格（FIFO：优先消耗最早到期批次）。
func FeedFromInventory(now time.Time, persona, kind string, byPlayer bool) (FeedOutcome, error) {
	mu.Lock()
	ensureLoadedLocked()
	purged := purgeExpiredLocked(now)
	food, ok := FoodByKind(kind)
	if !ok {
		if purged {
			saveChangeLocked(now)
		}
		mu.Unlock()
		return FeedOutcome{}, ErrUnknownFood
	}
	index := -1
	for i, batch := range state.Inventory {
		if batch.Kind == kind && batch.Count > 0 {
			if index < 0 || batch.ExpiresAt < state.Inventory[index].ExpiresAt {
				index = i
			}
		}
	}
	if index < 0 {
		if purged {
			saveChangeLocked(now)
		}
		mu.Unlock()
		return FeedOutcome{}, ErrNoStock
	}
	state.Inventory[index].Count--
	if state.Inventory[index].Count <= 0 {
		state.Inventory = append(state.Inventory[:index], state.Inventory[index+1:]...)
	}
	source := MealSourcePlayerFeed
	if !byPlayer {
		source = MealSourceInventory
	}
	out := applyFeedLocked(now, persona, food, byPlayer, source)
	out.Remaining = stockCountLocked(kind)
	saveChangeLocked(now)
	mu.Unlock()
	notifyFeedHook(persona, out)
	return out, nil
}

// EatAnyFromInventory 月华自行从库存取一份食物吃掉（优先消耗最早到期批次）。
func EatAnyFromInventory(now time.Time, persona string, byPlayer bool) (FeedOutcome, bool) {
	mu.Lock()
	ensureLoadedLocked()
	purged := purgeExpiredLocked(now)
	index := -1
	for i, batch := range state.Inventory {
		if batch.Count <= 0 {
			continue
		}
		if index < 0 || batch.ExpiresAt < state.Inventory[index].ExpiresAt {
			index = i
		}
	}
	if index < 0 {
		if purged {
			saveChangeLocked(now)
		}
		mu.Unlock()
		return FeedOutcome{}, false
	}
	batch := state.Inventory[index]
	food, ok := FoodByKind(batch.Kind)
	if !ok {
		food = Food{Kind: batch.Kind, Label: batch.Label}
	}
	state.Inventory[index].Count--
	if state.Inventory[index].Count <= 0 {
		state.Inventory = append(state.Inventory[:index], state.Inventory[index+1:]...)
	}
	out := applyFeedLocked(now, persona, food, byPlayer, MealSourceInventory)
	out.Remaining = stockCountLocked(batch.Kind)
	saveChangeLocked(now)
	mu.Unlock()
	notifyFeedHook(persona, out)
	return out, true
}

// SelfBuyAndEat 月华在小卖铺自行购买一份能负担得起的食物并立即吃掉。
//
// 选择规则：余额可负担且未达库存上限的食物中，优先饱食度最高，其次价格最低，
// 再按目录顺序；没有可负担食物时返回 false。
func SelfBuyAndEat(now time.Time) (SelfBuyOutcome, bool) {
	mu.Lock()
	ensureLoadedLocked()
	purged := purgeExpiredLocked(now)
	var chosen Food
	found := false
	for _, food := range foodCatalog {
		if food.Price > state.Coins {
			continue
		}
		if stockCountLocked(food.Kind) >= InventoryMaxPerKind {
			continue
		}
		if !found || food.Satiety > chosen.Satiety || (food.Satiety == chosen.Satiety && food.Price < chosen.Price) {
			chosen = food
			found = true
		}
	}
	if !found {
		if purged {
			saveChangeLocked(now)
		}
		mu.Unlock()
		return SelfBuyOutcome{}, false
	}
	nowMS := now.UnixMilli()
	state.Coins -= chosen.Price
	state.Inventory = append(state.Inventory, InventoryBatch{
		Kind:      chosen.Kind,
		Label:     chosen.Label,
		Count:     1,
		BoughtAt:  nowMS,
		ExpiresAt: now.Add(InventoryShelfLife).UnixMilli(),
	})
	state.Records = append(state.Records, PurchaseRecord{
		At:        nowMS,
		Buyer:     LunarName,
		Kind:      chosen.Kind,
		Label:     chosen.Label,
		Count:     1,
		UnitPrice: chosen.Price,
		Total:     chosen.Price,
	})
	if len(state.Records) > PurchaseRecordLimit {
		state.Records = append([]PurchaseRecord(nil), state.Records[len(state.Records)-PurchaseRecordLimit:]...)
	}
	// 吃掉刚买的这一份（消耗最早到期且同种类的批次）。
	index := -1
	for i, batch := range state.Inventory {
		if batch.Kind == chosen.Kind && batch.Count > 0 {
			if index < 0 || batch.ExpiresAt < state.Inventory[index].ExpiresAt {
				index = i
			}
		}
	}
	var feed FeedOutcome
	if index >= 0 {
		state.Inventory[index].Count--
		if state.Inventory[index].Count <= 0 {
			state.Inventory = append(state.Inventory[:index], state.Inventory[index+1:]...)
		}
		feed = applyFeedLocked(now, PersonaLunar, chosen, false, MealSourceSelfBuy)
		feed.Remaining = stockCountLocked(chosen.Kind)
	}
	saveChangeLocked(now)
	coinsAfter := state.Coins
	mu.Unlock()
	if feed.Food.Kind != "" {
		notifyFeedHook(PersonaLunar, feed)
	}
	return SelfBuyOutcome{
		Bought: true,
		Buy:    BuyOutcome{Food: chosen, Count: 1, TotalPrice: chosen.Price, CoinsAfter: coinsAfter},
		Feed:   feed,
	}, true
}

func notifyFeedHook(persona string, out FeedOutcome) {
	if label, strength, ok := feedHookArgs(out); ok {
		notifyEmotionHook(persona, label, strength)
	}
}

// ApplyMoveCost 月华执行一次移动动作，扣除固定数值的饱食度。
func ApplyMoveCost(now time.Time, persona string) int {
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	before := state.Satiety[persona]
	after := clampInt(before-MoveSatietyCost, 0, SatietyMax)
	if after == before {
		return 0
	}
	state.Satiety[persona] = after
	saveChangeLocked(now)
	return after - before
}

// AdjustSatiety 通用饱食度增减（生活事件等）。
func AdjustSatiety(persona string, delta int) int {
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	before := state.Satiety[persona]
	after := clampInt(before+delta, 0, SatietyMax)
	if after == before {
		return 0
	}
	state.Satiety[persona] = after
	saveChangeLocked(time.Now())
	return after - before
}

// AdjustMood 通用心情值增减（生活事件等）。
func AdjustMood(persona string, delta int, reason string) int {
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	before := state.Mood[persona]
	after := clampInt(before+delta, MoodMin, MoodMax)
	if after == before {
		return 0
	}
	state.Mood[persona] = after
	saveChangeLocked(time.Now())
	if reason != "" {
		logger.Info(moduleName, "%s 心情值 %+d -> %d（%s）", persona, after-before, after, reason)
	}
	return after - before
}

// AddCoins 通用星月币增减：下限 0，上限 999，超出上限部分不再累加。
func AddCoins(delta int, reason string) int {
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	before := state.Coins
	after := clampInt(before+delta, 0, CoinsMax)
	if after == before {
		return 0
	}
	state.Coins = after
	saveChangeLocked(time.Now())
	if reason != "" {
		logger.Info(moduleName, "星月币 %+d -> %d（%s）", after-before, after, reason)
	}
	return after - before
}

// AwardCreation 月华完成一次创作（图像 / 音乐）后发放对应星月币。
func AwardCreation(now time.Time, kind string) int {
	reward := 0
	switch kind {
	case CreationKindImage:
		reward = CreationRewardImage
	case CreationKindMusic:
		reward = CreationRewardMusic
	default:
		return 0
	}
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	before := state.Coins
	state.Coins = clampInt(before+reward, 0, CoinsMax)
	actual := state.Coins - before
	if actual != 0 {
		saveChangeLocked(now)
	}
	logger.Info(moduleName, "创作完成（%s），发放星月币 %+d -> %d", kind, actual, state.Coins)
	return actual
}

// ShopPos 读取悬浮小摊图标上次保存的屏幕位置。
func ShopPos() (x, y int, ok bool) {
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	return state.ShopX, state.ShopY, state.HasShopPos
}

// SetShopPos 保存悬浮小摊图标的屏幕位置（拖拽结束后调用）。
func SetShopPos(x, y int) {
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	if state.HasShopPos && state.ShopX == x && state.ShopY == y {
		return
	}
	state.ShopX = x
	state.ShopY = y
	state.HasShopPos = true
	saveChangeLocked(time.Now())
}

// Version 当前状态版本号（小卖铺界面用于判断是否需要重绘）。
func Version() uint64 {
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	return stateRev
}

// ResetForTest 重置内存中的统一状态为默认值（跨包测试在隔离 LocalDir 后调用）。
func ResetForTest() {
	mu.Lock()
	defer mu.Unlock()
	state = defaultState()
	normalizeStateLocked(&state)
	loaded = true
	loadedDir = config.LocalDir
	stateRev++
	saveChangeLocked(time.Now())
}

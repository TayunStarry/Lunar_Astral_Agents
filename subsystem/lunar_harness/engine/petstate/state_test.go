package petstate

import (
	"strings"
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/internal/testenv"
)

func resetForTest(t *testing.T) {
	t.Helper()
	testenv.Isolate(t)
	SetEmotionHook(nil)
	ResetForTest()
}

func TestDailyAllowanceAndCap(t *testing.T) {
	resetForTest(t)
	day1 := time.Date(2027, 1, 1, 9, 0, 0, 0, time.Local)
	// 初始 120 降到 20：当日首次检测应补发 30。
	AddCoins(-(InitialCoins - 20), "test")
	if got := EnsureDaily(day1); got != DailyAllowanceAmount {
		t.Fatalf("余额低于 99 应发放 %d，实际 %d", DailyAllowanceAmount, got)
	}
	if coins := Snapshot(day1).Coins; coins != 50 {
		t.Fatalf("发放后余额应为 50，实际 %d", coins)
	}
	// 同一自然日不重复发放。
	if got := EnsureDaily(day1.Add(10 * time.Hour)); got != 0 {
		t.Fatalf("同一自然日不应重复发放，实际 %d", got)
	}
	// 补到 99 以上后，次日不再发放。
	AddCoins(60, "test")
	if coins := Snapshot(day1).Coins; coins != 110 {
		t.Fatalf("余额应为 110，实际 %d", coins)
	}
	if got := EnsureDaily(day1.AddDate(0, 0, 1)); got != 0 {
		t.Fatalf("余额不低于 99 不应发放，实际 %d", got)
	}
	// 再次花到 20，隔日可再领。
	AddCoins(-90, "test")
	day3 := day1.AddDate(0, 0, 2)
	if got := EnsureDaily(day3); got != DailyAllowanceAmount {
		t.Fatalf("新自然日应再次发放，实际 %d", got)
	}
	// 上限 999：超出部分不再累加。
	AddCoins(5000, "test")
	if coins := Snapshot(day3).Coins; coins != CoinsMax {
		t.Fatalf("余额上限应为 %d，实际 %d", CoinsMax, coins)
	}
	if actual := AddCoins(50, "test"); actual != 0 {
		t.Fatalf("满额后不应继续累加，实际 %d", actual)
	}
}

func TestCreationRewardsAndCap(t *testing.T) {
	resetForTest(t)
	now := time.Date(2027, 1, 1, 10, 0, 0, 0, time.Local)
	base := Snapshot(now).Coins
	if got := AwardCreation(now, CreationKindImage); got != CreationRewardImage {
		t.Fatalf("图像创作应发放 %d，实际 %d", CreationRewardImage, got)
	}
	if got := AwardCreation(now, CreationKindMusic); got != CreationRewardMusic {
		t.Fatalf("音乐创作应发放 %d，实际 %d", CreationRewardMusic, got)
	}
	if coins := Snapshot(now).Coins; coins != base+CreationRewardImage+CreationRewardMusic {
		t.Fatalf("创作奖励后余额不符: %d", coins)
	}
	AddCoins(CoinsMax, "test")
	if got := AwardCreation(now, CreationKindImage); got != 0 {
		t.Fatalf("达到上限后不应累加，实际 %d", got)
	}
	if coins := Snapshot(now).Coins; coins != CoinsMax {
		t.Fatalf("余额应停在上限 %d，实际 %d", CoinsMax, coins)
	}
}

func TestPurchaseInventoryCapAndRecords(t *testing.T) {
	resetForTest(t)
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.Local)
	AddCoins(CoinsMax, "test") // 拉满余额便于测试

	out, err := Buy(now, "子幽", "cake", 2)
	if err != nil {
		t.Fatalf("购买失败: %v", err)
	}
	if out.TotalPrice != 24 || out.Count != 2 {
		t.Fatalf("购买结果不符: %+v", out)
	}
	snap := Snapshot(now)
	if snap.Coins != CoinsMax-24 || snap.InventoryCount("cake") != 2 {
		t.Fatalf("扣款或库存不符: coins=%d inventory=%d", snap.Coins, snap.InventoryCount("cake"))
	}
	if len(snap.Records) != 1 || snap.Records[0].Buyer != "子幽" || snap.Records[0].Count != 2 || snap.Records[0].At != now.UnixMilli() {
		t.Fatalf("购买记录不符: %+v", snap.Records)
	}
	// 单种类型最多 10 份。
	if _, err := Buy(now, "子幽", "cake", 9); err != ErrStockFull {
		t.Fatalf("超过 10 份应被拒绝，实际 %v", err)
	}
	if _, err := Buy(now, "子幽", "cake", 8); err != nil {
		t.Fatalf("补到 10 份应成功: %v", err)
	}
	if snap := Snapshot(now); snap.InventoryCount("cake") != InventoryMaxPerKind {
		t.Fatalf("库存应为 %d，实际 %d", InventoryMaxPerKind, snap.InventoryCount("cake"))
	}
	if _, err := Buy(now, "子幽", "cake", 1); err != ErrStockFull {
		t.Fatalf("库存满后应拒绝，实际 %v", err)
	}
	// 不存在的食物 / 非法数量。
	if _, err := Buy(now, "子幽", "air", 1); err != ErrUnknownFood {
		t.Fatalf("未知食物应报错，实际 %v", err)
	}
	if _, err := Buy(now, "子幽", "drink", 0); err != ErrInvalidQuantity {
		t.Fatalf("非法数量应报错，实际 %v", err)
	}
	// 余额不足。
	AddCoins(-CoinsMax, "test")
	if _, err := Buy(now, "子幽", "drink", 1); err != ErrInsufficientCoins {
		t.Fatalf("余额不足应报错，实际 %v", err)
	}
	// 记录只保留最近 30 条。
	AddCoins(CoinsMax, "test")
	for i := 0; i < 35; i++ {
		ts := now.Add(time.Duration(i+1) * time.Minute)
		if _, err := Buy(ts, "子幽", "drink", 1); err != nil {
			t.Fatalf("第 %d 次购买失败: %v", i, err)
		}
		if _, err := FeedFromInventory(ts, PersonaLunar, "drink", true); err != nil {
			t.Fatalf("第 %d 次投喂失败: %v", i, err)
		}
	}
	snap = Snapshot(now.Add(time.Hour))
	if len(snap.Records) != PurchaseRecordLimit {
		t.Fatalf("购买记录应保留最近 %d 条，实际 %d", PurchaseRecordLimit, len(snap.Records))
	}
	if snap.Records[0].At < snap.Records[len(snap.Records)-1].At {
		t.Fatal("购买记录应最新在前")
	}
	if len(snap.Meals) != MealRecordLimit {
		t.Fatalf("进食记录应保留最近 %d 条，实际 %d", MealRecordLimit, len(snap.Meals))
	}
	if snap.Meals[0].At < snap.Meals[len(snap.Meals)-1].At {
		t.Fatal("进食记录应最新在前")
	}
	if snap.Meals[0].Label != "饮料" || snap.Meals[0].Source != MealSourcePlayerFeed {
		t.Fatalf("最近一条进食记录应记录被投喂的饮料: %+v", snap.Meals[0])
	}
}

func TestExpiry(t *testing.T) {
	resetForTest(t)
	t0 := time.Date(2027, 1, 3, 8, 0, 0, 0, time.Local)
	if _, err := Buy(t0, "子幽", "noodles", 2); err != nil {
		t.Fatal(err)
	}
	if count := Snapshot(t0.Add(23 * time.Hour)).InventoryCount("noodles"); count != 2 {
		t.Fatalf("保质期内库存应保留，实际 %d", count)
	}
	fresh := t0.Add(24*time.Hour + time.Second)
	snap := Snapshot(fresh)
	if len(snap.Inventory) != 0 {
		t.Fatalf("超过 1 天应自动清除库存，实际 %+v", snap.Inventory)
	}
	if _, err := FeedFromInventory(fresh, PersonaLunar, "noodles", true); err != ErrNoStock {
		t.Fatalf("过期后不应可投喂，实际 %v", err)
	}
}

func TestPlayerFeedRules(t *testing.T) {
	resetForTest(t)
	now := time.Date(2027, 1, 4, 9, 0, 0, 0, time.Local)
	if _, err := Buy(now, "子幽", "cake", 1); err != nil {
		t.Fatal(err)
	}
	AdjustSatiety(PersonaLunar, 40-70)  // 40
	AdjustMood(PersonaLunar, 50-60, "") // 50
	out, err := FeedFromInventory(now, PersonaLunar, "cake", true)
	if err != nil {
		t.Fatal(err)
	}
	if out.SatietyAfter != 75 || out.MoodDelta != 10 || out.Overstuffed || out.Remaining != 0 {
		t.Fatalf("玩家投喂结果不符: %+v", out)
	}
	if snap := Snapshot(now); snap.SatietyOf(PersonaLunar) != 75 || snap.MoodOf(PersonaLunar) != 60 {
		t.Fatalf("投喂后状态不符: %+v", snap)
	}
	// 吃撑：饱食度高于阈值时心情值下降。
	if _, err := Buy(now, "子幽", "cake", 1); err != nil {
		t.Fatal(err)
	}
	AdjustSatiety(PersonaLunar, 95-75)  // 95
	AdjustMood(PersonaLunar, 70-60, "") // 70
	out, err = FeedFromInventory(now, PersonaLunar, "cake", true)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Overstuffed || out.SatietyAfter != SatietyMax || out.MoodDelta >= 0 {
		t.Fatalf("吃撑应扣心情且饱食封顶: %+v", out)
	}
	if snap := Snapshot(now); snap.MoodOf(PersonaLunar) != out.MoodAfter {
		t.Fatalf("吃撑后心情未持久化: %+v", snap)
	}
}

func TestSelfEatMoodRangeAndOverfull(t *testing.T) {
	resetForTest(t)
	now := time.Date(2027, 1, 5, 9, 0, 0, 0, time.Local)
	seed := func(satiety, mood int) {
		snap := Snapshot(now)
		AdjustSatiety(PersonaLunar, satiety-snap.SatietyOf(PersonaLunar))
		AdjustMood(PersonaLunar, mood-snap.MoodOf(PersonaLunar), "")
	}
	// 舒适区间：4000 饱食度，自行吃蛋糕增加心情。
	seed(40, 50)
	if _, err := Buy(now, "子幽", "cake", 1); err != nil {
		t.Fatal(err)
	}
	out, ok := EatAnyFromInventory(now, PersonaLunar, false)
	if !ok || out.MoodDelta != 10 || out.SatietyAfter != 75 {
		t.Fatalf("舒适区间自行进食应加心情: %+v ok=%v", out, ok)
	}
	// 太饿（<30）：自行吃不加心情。
	seed(20, 50)
	if _, err := Buy(now, "子幽", "drink", 1); err != nil {
		t.Fatal(err)
	}
	out, ok = EatAnyFromInventory(now, PersonaLunar, false)
	if !ok || out.MoodDelta != 0 || out.SatietyAfter != 32 {
		t.Fatalf("太饿时自行进食不应加心情: %+v ok=%v", out, ok)
	}
	// 偏饱（>79）：自行吃不加心情；若因此吃撑则扣心情。
	seed(85, 50)
	if _, err := Buy(now, "子幽", "drink", 1); err != nil {
		t.Fatal(err)
	}
	out, ok = EatAnyFromInventory(now, PersonaLunar, false)
	if !ok || out.MoodDelta != -OverfullMoodPenalty || out.SatietyAfter != 97 {
		t.Fatalf("偏饱时自行进食不应加心情且吃撑应扣心情: %+v ok=%v", out, ok)
	}
	if !out.Overstuffed {
		t.Fatalf("饱食度超过吃撑阈值应判定吃撑: %+v", out)
	}
	// 吃撑惩罚：即使是玩家投喂，净心情也可能下降。
	seed(88, 60)
	if _, err := Buy(now, "子幽", "burger", 1); err != nil {
		t.Fatal(err)
	}
	out, err := FeedFromInventory(now, PersonaLunar, "burger", true)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Overstuffed || out.MoodDelta != 6-OverfullMoodPenalty {
		t.Fatalf("吃撑惩罚计算不符: %+v", out)
	}
}

func TestSelfBuyAndEat(t *testing.T) {
	resetForTest(t)
	now := time.Date(2027, 1, 6, 12, 0, 0, 0, time.Local)
	snap := Snapshot(now)
	AdjustSatiety(PersonaLunar, 40-snap.SatietyOf(PersonaLunar))
	AdjustMood(PersonaLunar, 50-snap.MoodOf(PersonaLunar), "")
	coinsBefore := Snapshot(now).Coins
	out, ok := SelfBuyAndEat(now)
	if !ok || !out.Bought {
		t.Fatal("余额充足时月华应自行购买成功")
	}
	if out.Buy.Food.Kind != "burger" {
		t.Fatalf("应优先选择饱食度最高的汉堡，实际 %s", out.Buy.Food.Kind)
	}
	if out.Buy.TotalPrice != 10 || out.Buy.CoinsAfter != coinsBefore-10 {
		t.Fatalf("自行购买扣款不符: %+v", out.Buy)
	}
	if out.Feed.SatietyBefore != 40 || out.Feed.SatietyAfter != 85 || out.Feed.MoodDelta != 6 || out.Feed.Overstuffed {
		t.Fatalf("自行进食效果不符: %+v", out.Feed)
	}
	snap = Snapshot(now)
	if snap.Coins != coinsBefore-10 || snap.InventoryCount("burger") != 0 {
		t.Fatalf("自行购买后应扣币且不残留库存: %+v", snap)
	}
	if len(snap.Records) == 0 || snap.Records[0].Buyer != LunarName || snap.Records[0].Kind != "burger" {
		t.Fatalf("自行购买记录应记在月华名下: %+v", snap.Records)
	}
	// 余额不足时不能购买。
	AddCoins(-CoinsMax, "test")
	if _, ok := SelfBuyAndEat(now); ok {
		t.Fatal("余额不足时不应购买成功")
	}
}

func TestMealsReachRuntimeGuidance(t *testing.T) {
	resetForTest(t)
	now := time.Date(2027, 1, 5, 12, 30, 0, 0, time.Local)

	// 1) 玩家投喂：产出带来源与时间的进食结果，并进入运行时引导。
	if _, err := Buy(now, "子幽", "cake", 1); err != nil {
		t.Fatal(err)
	}
	snap := Snapshot(now)
	AdjustSatiety(PersonaLunar, 40-snap.SatietyOf(PersonaLunar))
	AdjustMood(PersonaLunar, 50-snap.MoodOf(PersonaLunar), "")
	out, err := FeedFromInventory(now, PersonaLunar, "cake", true)
	if err != nil {
		t.Fatal(err)
	}
	if out.Source != MealSourcePlayerFeed || out.At != now.UnixMilli() {
		t.Fatalf("玩家投喂结果应带来源和时间: %+v", out)
	}
	text := RuntimeGuidance(PersonaLunar, "子幽", "", now)
	for _, want := range []string{"最近进食", "今天 12:30", "用户投喂了「蛋糕」", "饱食度 40→75", "心情+10"} {
		if !strings.Contains(text, want) {
			t.Fatalf("运行时引导缺少玩家投喂信息 %q:\n%s", want, text)
		}
	}

	// 2) 月华自己从库存取食：记为库存来源，后续回合仍知道自己吃了面条。
	t1 := now.Add(5 * time.Minute)
	if _, err := Buy(t1, "子幽", "noodles", 1); err != nil {
		t.Fatal(err)
	}
	AdjustSatiety(PersonaLunar, 35-Snapshot(t1).SatietyOf(PersonaLunar))
	stockOut, ok := EatAnyFromInventory(t1, PersonaLunar, false)
	if !ok || stockOut.Source != MealSourceInventory {
		t.Fatalf("自行取食结果应标记库存来源: %+v ok=%v", stockOut, ok)
	}

	// 3) 月华自己在小卖铺购买并吃掉：记为自购来源。
	t2 := t1.Add(5 * time.Minute)
	buyOut, ok := SelfBuyAndEat(t2)
	if !ok || buyOut.Feed.Source != MealSourceSelfBuy || buyOut.Feed.Food.Label == "" {
		t.Fatalf("自行购买进食结果应标记自购来源: %+v ok=%v", buyOut, ok)
	}
	text = RuntimeGuidance(PersonaLunar, "子幽", "", t2)
	for _, want := range []string{
		"自己从库存拿了「面条」吃",
		"自己在小卖铺买了「" + buyOut.Feed.Food.Label + "」吃",
		"用户投喂了「蛋糕」",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("运行时引导缺少进食记录 %q:\n%s", want, text)
		}
	}
	// 最新记录应排在最前，且只出现本人记录。
	first := strings.Index(text, "自己在小卖铺买了")
	mid := strings.Index(text, "自己从库存拿了")
	last := strings.Index(text, "用户投喂了")
	if first < 0 || mid < 0 || last < 0 || !(first < mid && mid < last) {
		t.Fatalf("进食记录应按最新在前排列: first=%d mid=%d last=%d\n%s", first, mid, last, text)
	}
	if crystalText := RuntimeGuidance(PersonaCrystal, LunarName, "", t2); strings.Contains(crystalText, "「蛋糕」") ||
		strings.Contains(crystalText, "「面条」") || strings.Contains(crystalText, "小卖铺买了") {
		t.Fatalf("琉璃的运行时引导不应包含月华的进食记录:\n%s", crystalText)
	}
}

func TestMoveCostAndHungryMoodDrain(t *testing.T) {
	resetForTest(t)
	now := time.Date(2027, 1, 7, 12, 0, 0, 0, time.Local)
	snap := Snapshot(now)
	AdjustSatiety(PersonaLunar, 45-snap.SatietyOf(PersonaLunar))
	if delta := ApplyMoveCost(now, PersonaLunar); delta != -MoveSatietyCost {
		t.Fatalf("移动应扣除 %d 饱食度，实际 %d", MoveSatietyCost, delta)
	}
	if sat := Snapshot(now).SatietyOf(PersonaLunar); sat != 45-MoveSatietyCost {
		t.Fatalf("移动后饱食度不符: %d", sat)
	}
	// 饱食度 44 < 50，自由移动中按 2 点/分钟下降。
	AdjustMood(PersonaLunar, 60-Snapshot(now).MoodOf(PersonaLunar), "")
	Tick(now, true, 30*time.Second)
	if mood := Snapshot(now).MoodOf(PersonaLunar); mood != 59 {
		t.Fatalf("自由移动 30 秒应下降 1 点心情，实际 %d", mood)
	}
	// 非自由移动不下降。
	Tick(now, false, 5*time.Minute)
	if mood := Snapshot(now).MoodOf(PersonaLunar); mood != 59 {
		t.Fatalf("非自由移动不应下降心情，实际 %d", mood)
	}
	// 持续 5 分钟自由移动下降 10 点。
	Tick(now, true, 5*time.Minute)
	if mood := Snapshot(now).MoodOf(PersonaLunar); mood != 49 {
		t.Fatalf("自由移动 5 分钟应再降 10 点，实际 %d", mood)
	}
	// 细碎节拍同样按累计速率精确结算（10 × 30 秒 = 10 点）。
	for i := 0; i < 10; i++ {
		Tick(now, true, 30*time.Second)
	}
	if mood := Snapshot(now).MoodOf(PersonaLunar); mood != 39 {
		t.Fatalf("累计 5 分钟应再降 10 点，实际 %d", mood)
	}
	// 饱食度升回 50 及以上后不再下降。
	AdjustSatiety(PersonaLunar, HungryThreshold-Snapshot(now).SatietyOf(PersonaLunar))
	before := Snapshot(now).MoodOf(PersonaLunar)
	Tick(now, true, 2*time.Minute)
	if mood := Snapshot(now).MoodOf(PersonaLunar); mood != before {
		t.Fatalf("饱食度达到阈值后不应继续下降，实际 %d", mood)
	}
	// 移动扣减下限为 0。
	AdjustSatiety(PersonaLunar, -SatietyMax)
	if delta := ApplyMoveCost(now, PersonaLunar); delta != 0 {
		t.Fatalf("饱食度已为 0 时移动不应变为负数，实际 %d", delta)
	}
}

func TestPersistenceReload(t *testing.T) {
	resetForTest(t)
	now := time.Date(2027, 1, 9, 10, 0, 0, 0, time.Local)
	if _, err := Buy(now, "子幽", "fruit_tea", 2); err != nil {
		t.Fatal(err)
	}
	SetShopPos(321, 654)
	before := Snapshot(now)
	// 模拟重新装载：清空内存标记后再次访问会从磁盘读取。
	mu.Lock()
	loaded = false
	loadedDir = ""
	state = State{}
	mu.Unlock()
	after := Snapshot(now)
	if after.Coins != before.Coins || after.InventoryCount("fruit_tea") != 2 || len(after.Records) != 1 {
		t.Fatalf("重新装载后状态不一致: before=%+v after=%+v", before, after)
	}
	if x, y, ok := ShopPos(); !ok || x != 321 || y != 654 {
		t.Fatalf("小卖铺位置未持久化: %d,%d ok=%v", x, y, ok)
	}
}

func TestFineCadenceMoodDrainRate(t *testing.T) {
	for _, tc := range []struct {
		name string
		dt   time.Duration
	}{
		{"16ms", 16 * time.Millisecond},
		{"33ms", 33 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetForTest(t)
			now := time.Date(2027, 1, 11, 12, 0, 0, 0, time.Local)
			snap := Snapshot(now)
			AdjustSatiety(PersonaLunar, 40-snap.SatietyOf(PersonaLunar))
			AdjustMood(PersonaLunar, 60-snap.MoodOf(PersonaLunar), "")
			// 按 2 点/分钟持续 61 秒（略过 2 点的整数结算边界）应稳定下降 2 点。
			elapsed := time.Duration(0)
			for elapsed < 61*time.Second {
				Tick(now, true, tc.dt)
				elapsed += tc.dt
			}
			if mood := Snapshot(now).MoodOf(PersonaLunar); mood != 58 {
				t.Fatalf("细碎节拍下 61 秒应下降 2 点心情，实际 %d", mood)
			}
			// 非自由移动时即使饿着也不掉心情，但余量清零后重新开始累计。
			AdjustMood(PersonaLunar, 60-Snapshot(now).MoodOf(PersonaLunar), "")
			Tick(now, false, 30*time.Second)
			if mood := Snapshot(now).MoodOf(PersonaLunar); mood != 60 {
				t.Fatalf("非自由移动不应掉心情，实际 %d", mood)
			}
			// 饱食度恰好 50（50%）不触发流失，低于 50 才流失。
			AdjustSatiety(PersonaLunar, HungryThreshold-Snapshot(now).SatietyOf(PersonaLunar))
			Tick(now, true, time.Minute)
			if mood := Snapshot(now).MoodOf(PersonaLunar); mood != 60 {
				t.Fatalf("饱食度达到 50%% 时不应掉心情，实际 %d", mood)
			}
			AdjustSatiety(PersonaLunar, -1)
			Tick(now, true, time.Minute)
			if mood := Snapshot(now).MoodOf(PersonaLunar); mood != 58 {
				t.Fatalf("饱食度低于 50%% 后一分钟应下降 2 点，实际 %d", mood)
			}
		})
	}
}

func TestFeedNotifiesEmotionHook(t *testing.T) {
	resetForTest(t)
	now := time.Date(2027, 1, 12, 9, 0, 0, 0, time.Local)
	type call struct {
		persona string
		label   string
	}
	var calls []call
	SetEmotionHook(func(persona, label string, strength float64) {
		if strength <= 0 || strength > 1 {
			t.Errorf("情绪联动强度应在 (0,1] 内，实际 %v", strength)
		}
		calls = append(calls, call{persona: persona, label: label})
	})
	t.Cleanup(func() { SetEmotionHook(nil) })
	if _, err := Buy(now, "子幽", "cake", 1); err != nil {
		t.Fatal(err)
	}
	snap := Snapshot(now)
	AdjustSatiety(PersonaLunar, 40-snap.SatietyOf(PersonaLunar))
	AdjustMood(PersonaLunar, 50-snap.MoodOf(PersonaLunar), "")
	if _, err := FeedFromInventory(now, PersonaLunar, "cake", true); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0].persona != PersonaLunar || calls[0].label != "开心" {
		t.Fatalf("投喂加心情应联动正向情绪钩子: %+v", calls)
	}
	// 吃撑导致净心情下降 → 负向情绪联动。
	if _, err := Buy(now, "子幽", "burger", 1); err != nil {
		t.Fatal(err)
	}
	AdjustSatiety(PersonaLunar, 88-Snapshot(now).SatietyOf(PersonaLunar))
	if _, err := FeedFromInventory(now, PersonaLunar, "burger", true); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || calls[1].label != "失望" {
		t.Fatalf("吃撑掉心情应联动负向情绪钩子: %+v", calls)
	}
	// 自行进食在太饿区间不加心情，也不触发情绪钩子。
	AdjustSatiety(PersonaLunar, 20-Snapshot(now).SatietyOf(PersonaLunar))
	if _, err := Buy(now, "子幽", "drink", 1); err != nil {
		t.Fatal(err)
	}
	if _, ok := EatAnyFromInventory(now, PersonaLunar, false); !ok {
		t.Fatal("应吃掉库存饮料")
	}
	if len(calls) != 2 {
		t.Fatalf("无心情变化时不应触发情绪钩子: %+v", calls)
	}
}

func TestRuntimeGuidanceReflectsState(t *testing.T) {
	resetForTest(t)
	now := time.Date(2027, 1, 10, 10, 0, 0, 0, time.Local)
	snap := Snapshot(now)
	AddCoins(10-snap.Coins, "test")
	AdjustSatiety(PersonaLunar, 20-snap.SatietyOf(PersonaLunar))
	AdjustMood(PersonaLunar, 15-snap.MoodOf(PersonaLunar), "")
	text := RuntimeGuidance(PersonaLunar, "子幽", "讨厌", now)
	for _, want := range []string{"星月币：10", "见底", "心情值：15", "很低落", "饱食度：20", "很饿", "讨厌", "抵触"} {
		if !strings.Contains(text, want) {
			t.Fatalf("状态引导缺少 %q:\n%s", want, text)
		}
	}
	AddCoins(480, "test")
	mid := Snapshot(now)
	AdjustSatiety(PersonaLunar, 65-mid.SatietyOf(PersonaLunar))
	AdjustMood(PersonaLunar, 85-mid.MoodOf(PersonaLunar), "")
	text = RuntimeGuidance(PersonaLunar, "子幽", "很喜欢", now)
	for _, want := range []string{"星月币：490", "宽裕", "心情值：85", "雀跃", "饱食度：65", "不饿不撑", "很喜欢"} {
		if !strings.Contains(text, want) {
			t.Fatalf("状态引导缺少 %q:\n%s", want, text)
		}
	}
	// 人格之间的固定关系不套用人类态度标签。
	text = RuntimeGuidance(PersonaCrystal, LunarName, "", now)
	if !strings.Contains(text, "同住的熟悉搭档") {
		t.Fatalf("人格间关系引导缺失:\n%s", text)
	}
}

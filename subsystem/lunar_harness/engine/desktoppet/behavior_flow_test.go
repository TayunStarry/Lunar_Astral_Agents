package desktoppet

// behavior_flow_test.go 饥饿自主行为、小卖铺觅食、转向帧门控、三朝向与全链路回归测试。

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/petstate"
)

func TestIdleViewsTrimmedToThreeWithBlinkFrames(t *testing.T) {
	if len(idleViews) != 3 {
		t.Fatalf("idleViews 应为 3 个朝向，实际 %d", len(idleViews))
	}
	if len(idleActivities) != 0 {
		t.Fatalf("待机随机小动作池应清空，实际 %v", idleActivities)
	}
	if idleViewFront != 0 || idleViewLeft != 1 || idleViewRight != 2 {
		t.Fatalf("朝向索引应为 正面=0/左前=1/右前=2，实际 %d/%d/%d",
			idleViewFront, idleViewLeft, idleViewRight)
	}
	wantFrames := []string{"idle_S.webp", "idle_SW.webp", "idle_SE.webp"}
	wantBlinks := []string{"idle_S_blink.webp", "idle_SW_blink.webp", "idle_SE_blink.webp"}
	for i, view := range idleViews {
		if view.frame != wantFrames[i] || view.blink != wantBlinks[i] {
			t.Errorf("朝向 %d 应为 %s / %s，实际 %s / %s", i, wantFrames[i], wantBlinks[i], view.frame, view.blink)
		}
		for _, bad := range []string{"idle_W", "idle_E"} {
			if strings.Contains(view.frame, bad) || strings.Contains(view.blink, bad) {
				t.Errorf("弃用的 %s 仍出现在朝向配置: %+v", bad, view)
			}
		}
	}
}

func TestHungryWithStockGoesStraightToShop(t *testing.T) {
	cfg := quietConfig()
	brain, in := newTestBrain(cfg, 100, 100, nil)
	in.nowMS = 500
	in.shopValid = true
	in.shop = petPoint{x: 1200, y: 700}
	in.hasInventory = true
	in.satiety = petstate.HungryThreshold - 1
	in.walkReady = [8]bool{true, true, true, true, true, true, true, true}
	events := brain.Tick(in)
	if brain.Mode() != modeShopSeek {
		t.Fatalf("有库存且饥饿时应直接前往小卖铺，实际状态 %s", brain.Mode())
	}
	if brain.ShopPurpose() != shopPurposeEatStock {
		t.Fatalf("觅食目的应为吃库存，实际 %q", brain.ShopPurpose())
	}
	if countBrainEvents(events, eventMoveStarted) != 1 || countBrainEvents(events, eventModeChanged) != 1 {
		t.Fatalf("应直接发出移动开始与状态切换事件: %+v", events)
	}
	// 不需要等待下一次随机移动间隔（quietConfig 为 100 秒）。
	if in.nowMS >= brain.nextMoveAtMS {
		t.Fatalf("测试前提失效：当前时间应远早于随机移动时间")
	}
	// 到达小卖铺：回到 idle 并发出到达事件，携带目的。
	var arrived bool
	for now := int64(500); now < 60000 && brain.Mode() == modeShopSeek; now += 50 {
		in.nowMS = now
		for _, ev := range brain.Tick(in) {
			if ev.Type == eventShopArrived {
				arrived = true
				if ev.ShopPurpose != shopPurposeEatStock {
					t.Errorf("到达事件目的应为吃库存，实际 %q", ev.ShopPurpose)
				}
			}
		}
	}
	if !arrived {
		t.Fatal("应发出到达小卖铺事件")
	}
	if brain.Mode() != modeIdle {
		t.Fatalf("到达后应回到 idle，实际 %s", brain.Mode())
	}
	// 站位应位于小卖铺附近且在工作区内。
	if brain.Position().x < 0 || brain.Position().y < 0 {
		t.Fatalf("到达位置越界: %+v", brain.Position())
	}
}

func TestHungrySelfBuyChanceAndFallback(t *testing.T) {
	setup := func(t *testing.T, selfBuy float64, canBuy, hasStock bool, satiety int, rng petRNG) (*petBrain, petBrainInput) {
		t.Helper()
		cfg := quietConfig()
		cfg.moveIntervalMinMS = 200
		cfg.moveIntervalMaxMS = 200
		cfg.randomPointChance = 1
		cfg.selfBuyChance = selfBuy
		brain, in := newTestBrain(cfg, 300, 400, rng)
		in.nowMS = 300
		in.shopValid = true
		in.shop = petPoint{x: 1400, y: 800}
		in.canBuyFood = canBuy
		in.hasInventory = hasStock
		in.satiety = satiety
		return brain, in
	}

	// 概率必中且余额足够 → 自行前往小卖铺购买。
	brain, in := setup(t, 1.0, true, false, petstate.HungryThreshold-1, fixedRNG{0.0})
	events := brain.Tick(in)
	if brain.Mode() != modeShopSeek || brain.ShopPurpose() != shopPurposeSelfBuy {
		t.Fatalf("饥饿且可负担时应概率触发自行购买，实际 %s purpose=%q", brain.Mode(), brain.ShopPurpose())
	}
	if countBrainEvents(events, eventMoveStarted) != 1 {
		t.Fatalf("应发出移动开始事件")
	}
	var arrived bool
	for now := int64(300); now < 60000 && brain.Mode() == modeShopSeek; now += 50 {
		in.nowMS = now
		for _, ev := range brain.Tick(in) {
			if ev.Type == eventShopArrived {
				arrived = true
				if ev.ShopPurpose != shopPurposeSelfBuy {
					t.Errorf("到达事件目的应为自行购买，实际 %q", ev.ShopPurpose)
				}
			}
		}
	}
	if !arrived || brain.Mode() != modeIdle {
		t.Fatalf("自行购买觅食应到达小卖铺并回 idle: arrived=%v mode=%s", arrived, brain.Mode())
	}

	// 概率必中但余额不足 → 回落到普通自由移动/追踪。
	brain, in = setup(t, 1.0, false, false, petstate.HungryThreshold-1, fixedRNG{0.0})
	brain.Tick(in)
	if brain.Mode() != modeFreeMove {
		t.Fatalf("余额不足时不应前往小卖铺购买，实际 %s", brain.Mode())
	}

	// 概率为 0 → 普通自由移动。
	brain, in = setup(t, 0.0, true, false, petstate.HungryThreshold-1, fixedRNG{0.0})
	brain.Tick(in)
	if brain.Mode() != modeFreeMove {
		t.Fatalf("自行购买概率为 0 时应执行普通移动，实际 %s", brain.Mode())
	}

	// 不饿（饱食度达到阈值）即使有库存、概率必中也不触发觅食。
	brain, in = setup(t, 1.0, true, true, petstate.HungryThreshold, fixedRNG{0.0})
	brain.Tick(in)
	if brain.Mode() != modeFreeMove {
		t.Fatalf("饱食度达到阈值时不应触发饥饿觅食，实际 %s", brain.Mode())
	}
}

func TestMouseFollowPausesOnUnreadyDirectionFrame(t *testing.T) {
	cfg := quietConfig()
	cfg.moveIntervalMinMS = 200
	cfg.moveIntervalMaxMS = 200
	cfg.randomPointChance = 0
	cfg.petMarginPX = 0
	cfg.followStopMinPX = 30
	cfg.followStopMaxPX = 30
	cfg.followSpeedPx = 100
	cfg.followMinMS = 60000
	cfg.followMaxMS = 60000
	brain, in := newTestBrain(cfg, 100, 100, fixedRNG{0.0})
	in.cursor = petPoint{x: 1000, y: 100}
	in.cursorValid = true
	// 东向（索引 6）行走帧尚未解码。
	in.walkReady = [8]bool{true, true, true, true, true, true, false, true}
	in.nowMS = 300
	events := brain.Tick(in)
	if brain.Mode() != modeMouseFollow {
		t.Fatalf("应进入鼠标追踪，实际 %s", brain.Mode())
	}
	if !brain.MovePaused() || brain.PendingWalkDir() != 6 {
		t.Fatalf("目标方向帧未就绪时应暂停并等待东向(6): paused=%v pending=%d", brain.MovePaused(), brain.PendingWalkDir())
	}
	if countBrainEvents(events, eventMoveDirChanged) != 1 {
		t.Fatalf("应发出一次方向待加载事件")
	}
	if ev, _ := findBrainEvent(events, eventMoveDirChanged); !ev.Pending || ev.Dir != 6 {
		t.Fatalf("方向事件应标记 Pending 且方向为 6: %+v", ev)
	}
	start := brain.Position()
	in.nowMS = 400
	brain.Tick(in)
	if brain.Position() != start {
		t.Fatalf("等待帧加载期间位置不应变化: %+v → %+v", start, brain.Position())
	}

	// 东向帧加载完成：恢复移动并按实际时间推进。
	in.walkReady[6] = true
	in.nowMS = 500
	events = brain.Tick(in)
	if brain.MovePaused() {
		t.Fatal("帧加载完成后应恢复移动")
	}
	if ev, ok := findBrainEvent(events, eventMoveDirChanged); !ok || ev.Pending || ev.Dir != 6 {
		t.Fatalf("恢复时应发出方向就绪事件: %+v ok=%v", ev, ok)
	}
	moved := brain.Position()
	if moved.x <= start.x {
		t.Fatalf("恢复后应向东移动: start=%+v moved=%+v", start, moved)
	}

	// 移动途中光标跳到下方，目标方向改变且新方向帧未就绪：暂停、原地等待。
	in.cursor = petPoint{x: moved.x + 50, y: 1500}
	in.walkReady = [8]bool{}
	beforeTurn := brain.Position()
	in.nowMS = 600
	events = brain.Tick(in)
	if !brain.MovePaused() {
		t.Fatalf("转向目标帧未就绪时应暂停移动")
	}
	dirEv, ok := findBrainEvent(events, eventMoveDirChanged)
	if !ok || !dirEv.Pending || dirEv.Dir == 6 {
		t.Fatalf("转向应发出新方向的 Pending 事件: %+v ok=%v", dirEv, ok)
	}
	pending := brain.PendingWalkDir()
	in.nowMS = 700
	brain.Tick(in)
	if brain.Position() != beforeTurn {
		t.Fatalf("转向等待期间不应继续移动: before=%+v after=%+v", beforeTurn, brain.Position())
	}
	// 新方向帧加载完成：恢复并继续向新方向移动。
	in.walkReady[pending] = true
	in.nowMS = 800
	events = brain.Tick(in)
	if brain.MovePaused() {
		t.Fatalf("新方向帧加载完成后应恢复移动")
	}
	after := brain.Position()
	if after == beforeTurn {
		t.Fatalf("恢复后应继续移动: %+v", after)
	}
	if after.y <= beforeTurn.y {
		t.Fatalf("恢复后应朝下方的新目标移动: before=%+v after=%+v", beforeTurn, after)
	}
	if ev, ok := findBrainEvent(events, eventMoveDirChanged); !ok || ev.Pending || ev.Dir != pending {
		t.Fatalf("恢复时应发出方向就绪事件: %+v ok=%v", ev, ok)
	}
}

func TestLinearMoveStartsPausedUntilDirectionReady(t *testing.T) {
	cfg := quietConfig()
	brain, in := newTestBrain(cfg, 100, 100, nil)
	in.nowMS = 1000
	in.walkReady = [8]bool{}
	target := petPoint{x: 1000, y: 100}
	brain.startLinearMove(&in, modeFreeMove, target, 100, 0)
	if brain.Mode() != modeFreeMove || !brain.MovePaused() || brain.PendingWalkDir() != 6 {
		t.Fatalf("起步方向帧未就绪时应暂停: mode=%s paused=%v pending=%d", brain.Mode(), brain.MovePaused(), brain.PendingWalkDir())
	}
	// 暂停期间时间流逝不应消耗移动进度。
	in.nowMS = 3000
	brain.Tick(in)
	if brain.Position() != (petPoint{x: 100, y: 100}) {
		t.Fatalf("暂停期间位置不应变化: %+v", brain.Position())
	}
	in.walkReady[6] = true
	in.nowMS = 3500
	brain.Tick(in)
	if brain.MovePaused() {
		t.Fatal("帧就绪后应恢复移动")
	}
	// 暂停的 2000ms 已补回移动时钟：恢复时进度仍为 0。
	if got := brain.Position(); got.x != 100 {
		t.Fatalf("恢复瞬间应仍在起点，实际 x=%.1f", got.x)
	}
	in.nowMS = 8500 // 恢复后 5000ms，行程 9000ms → 进度 5/9
	brain.Tick(in)
	pos := brain.Position()
	if pos.x < 600 || pos.x > 640 {
		t.Fatalf("恢复后 5 秒应行进约 500px（x≈600），实际 %+v", pos)
	}
}

func TestHungerNoMoneyPromptUsesStateAndUserName(t *testing.T) {
	old := userDisplayName
	userDisplayName = func() string { return "小幽" }
	t.Cleanup(func() { userDisplayName = old })
	snap := petstate.Status{
		Coins:   0,
		Satiety: map[string]int{petstate.PersonaLunar: 12},
	}
	prompt := hungerNoMoneyPrompt(snap)
	for _, want := range []string{"饥饿提醒", "小幽", "12/100", "用完", "0", "月华自己的口吻", "不要复述"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("饥饿与星月币提醒缺少 %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "琉璃") || strings.Contains(prompt, "[用户:") {
		t.Fatalf("饥饿提醒不应借琉璃名义或伪装成用户消息:\n%s", prompt)
	}

	// 余额不为 0 但仍买不起最便宜食物时，要讲清楚是钱不够买吃的。
	snap.Coins = petstate.MinFoodPrice() - 1
	prompt = hungerNoMoneyPrompt(snap)
	if !strings.Contains(prompt, "买不起") || !strings.Contains(prompt, "最便宜的食物") {
		t.Fatalf("余额不足时应说明买不起最便宜的食物:\n%s", prompt)
	}
}

func TestHungerBrokeNoticeConditionAndRedarm(t *testing.T) {
	lunar := func(satiety, coins int, stock bool) petstate.Status {
		status := petstate.Status{
			Coins:   coins,
			Satiety: map[string]int{petstate.PersonaLunar: satiety},
		}
		if stock {
			status.Inventory = []petstate.InventoryItem{{Kind: "drink", Count: 1}}
		}
		return status
	}
	// 满足条件：很饿 + 买不起任何食物 + 没有库存。
	if !hungerBrokeNoticeNeeded(lunar(petstate.StarvingThreshold-1, 0, false)) {
		t.Fatal("饥饿且星月币用完、没有库存时应触发提醒")
	}
	if !hungerBrokeNoticeNeeded(lunar(petstate.StarvingThreshold-1, petstate.MinFoodPrice()-1, false)) {
		t.Fatal("余额不足最便宜食物时也应视为没钱买吃的")
	}
	// 任一条件不满足都不应打扰：还有钱、还没到阈值、或小卖铺有现成食物。
	if hungerBrokeNoticeNeeded(lunar(petstate.StarvingThreshold-1, petstate.MinFoodPrice(), false)) {
		t.Fatal("余额够买最便宜食物时不应触发没钱提醒")
	}
	if hungerBrokeNoticeNeeded(lunar(petstate.StarvingThreshold, 0, false)) {
		t.Fatal("饱食度到达阈值时不应触发提醒")
	}
	if hungerBrokeNoticeNeeded(lunar(petstate.StarvingThreshold-1, 0, true)) {
		t.Fatal("有现成库存时应由月华自己去吃，不应触发没钱提醒")
	}

	// 同一次持续状态只通知一轮；条件解除后当天可以再次触发，不再按自然日限制。
	var notifier hungerBrokeNotifier
	if !notifier.TryClaim(1000) {
		t.Fatal("首次应允许通知")
	}
	if notifier.TryClaim(2000) {
		t.Fatal("条件持续期间不应重复通知")
	}
	notifier.Release(2000)
	if notifier.TryClaim(2000 + hungerBrokeRetryDelayMS - 1) {
		t.Fatal("发送失败后的冷却期内不应立即重试")
	}
	if !notifier.TryClaim(2000 + hungerBrokeRetryDelayMS) {
		t.Fatal("冷却期结束后应允许重试")
	}
	notifier.Reset()
	if !notifier.TryClaim(2000 + hungerBrokeRetryDelayMS + 1) {
		t.Fatal("条件解除复位后，当天再次陷入应可再次通知")
	}
}

func TestFullChainSimulationWithoutResidualState(t *testing.T) {
	cfg := quietConfig()
	cfg.moveIntervalMinMS = 200
	cfg.moveIntervalMaxMS = 200
	cfg.randomPointChance = 1
	cfg.walkSpeedPx = 2000
	brain, in := newTestBrain(cfg, 300, 400, nil)

	// 1) 固定停留 → 随机自由移动 → 完成回到 idle。
	in.nowMS = 300
	events := brain.Tick(in)
	if brain.Mode() != modeFreeMove || countBrainEvents(events, eventMoveStarted) != 1 {
		t.Fatalf("阶段1：应进入自由移动，实际 %s", brain.Mode())
	}
	for now := int64(300); now < 30000 && brain.Mode() == modeFreeMove; now += 20 {
		in.nowMS = now
		brain.Tick(in)
	}
	if brain.Mode() != modeIdle {
		t.Fatalf("阶段1：自由移动应回到 idle，实际 %s", brain.Mode())
	}

	// 2) 饥饿且小卖铺有库存 → 立即自主前往小卖铺 → 到达事件。
	in.satiety = petstate.StarvingThreshold - 5
	in.shopValid = true
	in.shop = petPoint{x: 1500, y: 900}
	in.hasInventory = true
	in.canBuyFood = true
	in.nowMS += 20
	events = brain.Tick(in)
	if brain.Mode() != modeShopSeek || brain.ShopPurpose() != shopPurposeEatStock {
		t.Fatalf("阶段2：应直接去小卖铺吃库存，实际 %s purpose=%q", brain.Mode(), brain.ShopPurpose())
	}
	arrived := false
	for now := in.nowMS; now < in.nowMS+30000 && brain.Mode() == modeShopSeek; now += 20 {
		in.nowMS = now
		for _, ev := range brain.Tick(in) {
			if ev.Type == eventShopArrived {
				arrived = true
			}
		}
	}
	if !arrived || brain.Mode() != modeIdle {
		t.Fatalf("阶段2：应到达小卖铺并回 idle，实际 arrived=%v mode=%s", arrived, brain.Mode())
	}
	// 到达后窗口层会把库存吃掉：模拟状态变化，恢复饱食并消耗库存。
	in.satiety = 75
	in.hasInventory = false

	// 3) 拖拽最高优先级：任何状态都可被拖拽打断，松手回到 idle。
	in.nowMS += 100
	in.dragging = true
	events = brain.Tick(in)
	if brain.Mode() != modeDragging || countBrainEvents(events, eventDragStarted) != 1 {
		t.Fatalf("阶段3：应进入拖拽，实际 %s", brain.Mode())
	}
	in.nowMS += 100
	in.dragging = false
	events = brain.Tick(in)
	if brain.Mode() != modeIdle || countBrainEvents(events, eventDragEnded) != 1 {
		t.Fatalf("阶段3：松手应回 idle 并发出拖拽结束事件，实际 %s", brain.Mode())
	}

	// 4) 拖拽优先于展示；展示期间松手后进入展示，展示结束回 idle。
	in.nowMS += 100
	in.externalDisplayActive = true
	in.dragging = true
	brain.Tick(in)
	if brain.Mode() != modeDragging {
		t.Fatalf("阶段4：拖拽应优先于展示，实际 %s", brain.Mode())
	}
	in.dragging = false
	in.nowMS += 100
	brain.Tick(in)
	if brain.Mode() != modeStateDisplay {
		t.Fatalf("阶段4：松手后仍有展示层应进入展示，实际 %s", brain.Mode())
	}
	in.nowMS += 100
	in.externalDisplayActive = false
	events = brain.Tick(in)
	if brain.Mode() != modeIdle || countBrainEvents(events, eventStateDisplayFinished) != 1 {
		t.Fatalf("阶段4：展示结束应回 idle，实际 %s", brain.Mode())
	}

	if brain.keycapSequence != 0 || brain.moveDurationMS != 0 || brain.MovePaused() {
		t.Fatalf("全流程结束后不应残留键帽序号/移动计时/暂停标记: seq=%d dur=%d paused=%v",
			brain.keycapSequence, brain.moveDurationMS, brain.MovePaused())
	}
	if brain.shopPurpose != "" && brain.Mode() != modeIdle {
		t.Fatalf("非觅食状态不应保留活动觅食目的")
	}
}

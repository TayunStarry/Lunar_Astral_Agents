package desktoppet

import (
	"bytes"
	"image/png"
	"io/fs"
	"math"
	"strings"
	"testing"
	"time"

	"LunarSubsystem/AssetsEmbed"
)

func loadTestKeymap(t *testing.T) *keycapKeymap {
	t.Helper()
	data, err := fs.ReadFile(assets_embed.FrontendFS(), keycapAssetDir+"/keymap.json")
	if err != nil {
		t.Fatalf("读取 keymap 失败: %v", err)
	}
	km, err := parseKeycapKeymap(data)
	if err != nil {
		t.Fatalf("解析 keymap 失败: %v", err)
	}
	return km
}

func TestKeycapKeymapLabels(t *testing.T) {
	km := loadTestKeymap(t)
	cases := []struct {
		vk, mods  uint32
		wantLabel string
		wantPlate string
	}{
		{0x41, 0, "A", "narrow"},
		{0x35, 0, "5", "narrow"},
		{0x0D, 0, "Enter", "wide"},
		{0x20, 0, "Space", "wide"},
		{0x26, 0, "↑", "narrow"},
		{0x74, 0, "F5", "narrow"},
		{0x7B, 0, "F12", "narrow"},
		{0xA0, 0, "Shift", "wide"},
		{0xA2, 0, "Ctrl", "wide"},
		{0x5B, 0, "Win", "wide"},
	}
	for _, c := range cases {
		label, plate, ok := keycapLabelForVK(km, c.vk, c.mods)
		if !ok || label != c.wantLabel || plate != c.wantPlate {
			t.Errorf("vk=%#x mods=%d => (%q,%q,%v)，期望 (%q,%q,true)",
				c.vk, c.mods, label, plate, ok, c.wantLabel, c.wantPlate)
		}
	}
	// 组合键：Ctrl+C 自动选择 wide 牌型；修饰键自身不叠加前缀
	label, plate, ok := keycapLabelForVK(km, 0x43, 1)
	if !ok || label != "Ctrl+C" || plate != "" {
		t.Errorf("Ctrl+C 标签错误: %q %q %v", label, plate, ok)
	}
	if autoPlateForLabel(label) != "wide" {
		t.Errorf("Ctrl+C 应自动选 wide 牌型")
	}
	label, plate, ok = keycapLabelForVK(km, 0x41, 4)
	if !ok || label != "Shift+A" || autoPlateForLabel(label) != "wide" {
		t.Errorf("Shift+A 标签错误: %q %q %v", label, plate, ok)
	}
	// 修饰键自身即使带修饰位也只显示基础标签
	label, plate, ok = keycapLabelForVK(km, 0xA2, 5)
	if !ok || label != "Ctrl" || plate != "wide" {
		t.Errorf("修饰键自身标签错误: %q %q %v", label, plate, ok)
	}
	// 未映射按键
	if _, _, ok := keycapLabelForVK(km, 0xFF, 0); ok {
		t.Errorf("未映射按键不应返回标签")
	}
}

func TestKeycapDisplayQueueSwitchAndClear(t *testing.T) {
	display := newKeycapDisplay()
	// 首个按键立即显示
	if !display.Push(0x41, 0, 1000) {
		t.Fatalf("首个按键应立即生效")
	}
	entry, changed, visible := display.Tick(1500)
	if !visible || changed || entry.vk != 0x41 {
		t.Fatalf("2 秒内应保持显示第一个按键，实际 entry=%+v changed=%v visible=%v", entry, changed, visible)
	}
	// 连续打字：后续按键进入队列，不立即切换、不闪烁
	for i, vk := range []uint32{0x42, 0x43, 0x44} {
		if display.Push(vk, 0, int64(1600+i*100)) {
			t.Errorf("2 秒停留期内新按键不应立即替换当前显示")
		}
	}
	if display.PendingCount() != 3 {
		t.Fatalf("应有 3 个待切换按键，实际 %d", display.PendingCount())
	}
	if entry, changed, _ := display.Tick(2999); changed || entry.vk != 0x41 {
		t.Errorf("未满 2 秒不应切换，实际 %+v changed=%v", entry, changed)
	}
	// 满 2 秒切换一次，一次只显示一个按键
	entry, changed, visible = display.Tick(3000)
	if !visible || !changed || entry.vk != 0x42 {
		t.Fatalf("满 2 秒应切换到下一个按键 0x42，实际 %+v changed=%v", entry, changed)
	}
	if entry, changed, _ := display.Tick(4500); changed || entry.vk != 0x42 {
		t.Errorf("切换后 2 秒内应稳定显示 0x42")
	}
	if entry, changed, _ := display.Tick(5000); !changed || entry.vk != 0x43 {
		t.Errorf("再满 2 秒应切换到 0x43，实际 %+v changed=%v", entry, changed)
	}
	// 队列耗尽后保持当前按键，直到状态结束被清理
	if entry, changed, _ := display.Tick(6500); changed || entry.vk != 0x43 {
		t.Errorf("切换后 2 秒内应稳定显示 0x43")
	}
	if entry, changed, _ := display.Tick(7000); !changed || entry.vk != 0x44 {
		t.Errorf("再满 2 秒应切换到 0x44，实际 %+v changed=%v", entry, changed)
	}
	// 队列耗尽后保持当前按键，直到状态结束被清理
	if entry, changed, visible := display.Tick(10000); !visible || changed || entry.vk != 0x44 {
		t.Errorf("队列耗尽后应停留在最后切换的按键，实际 %+v", entry)
	}
	display.Clear()
	if display.Visible() || display.PendingCount() != 0 {
		t.Errorf("Clear 后不应残留当前按键或队列")
	}
	if _, _, visible := display.Tick(9000); visible {
		t.Errorf("清空后不应再展示按键")
	}
}

func TestPanelSizeMappingAndThumb(t *testing.T) {
	trackX, trackEnd, _ := panelTrackGeometry()
	if got := panelSizeForX(int(trackX) - 50); got != minPetSize {
		t.Errorf("左端外应夹到最小尺寸，实际 %d", got)
	}
	if got := panelSizeForX(int(trackEnd) + 50); got != maxPetSize {
		t.Errorf("右端外应夹到最大尺寸，实际 %d", got)
	}
	mid := panelSizeForX(int((trackX + trackEnd) / 2))
	wantMid := (minPetSize + maxPetSize) / 2
	if absInt(mid-wantMid) > 2 {
		t.Errorf("中点映射 %d，期望约 %d", mid, wantMid)
	}
	if got := keycapThumbForPet(96); got != 96 {
		t.Errorf("键帽作为本体外观时应与本体同尺寸 96，实际 %d", got)
	}
	if keycapThumbForPet(400) != 400 {
		t.Errorf("大尺寸键帽应与本体一致 400，实际 %d", keycapThumbForPet(400))
	}
	if thumb := keycapThumbForPet(168); thumb != 168 {
		t.Errorf("默认尺寸键帽应与本体一致 168，实际 %d", thumb)
	}
}

func TestEffectsTriggerUpdateAndRender(t *testing.T) {
	effects := newPetEffectSystem()
	effects.trigger(petEffectClick, 1000, 160)
	if !effects.active() {
		t.Fatalf("点击后应生成粒子")
	}
	buf := make([]byte, 160*160*4)
	effects.renderPremul(buf, 160, 1016)
	nonZero := false
	for _, b := range buf {
		if b != 0 {
			nonZero = true
			break
		}
	}
	if !nonZero {
		t.Errorf("粒子渲染未写入像素")
	}
	if effects.update(3000) {
		t.Errorf("粒子过期后应清空")
	}
	if effects.active() {
		t.Errorf("更新后不应仍有活动粒子")
	}
	// 各类动效都能正常生成且不越界
	for _, kind := range []petEffectKind{petEffectReminder, petEffectSpeak, petEffectDrop, petEffectReply} {
		effects.trigger(kind, 4000, 200)
		small := make([]byte, 200*200*4)
		effects.renderPremul(small, 200, 4060)
	}
}

// ==== 纯逻辑行为测试辅助 ====

// fixedRNG 固定返回同一随机数的随机源（用于精确命中某条概率分支）。
type fixedRNG struct {
	value float64
}

func (r fixedRNG) Float64() float64     { return r.value }
func (r fixedRNG) Intn(n int) int       { return 0 }
func (r fixedRNG) Int63n(n int64) int64 { return 0 }

func brainTestInput(nowMS int64, petX, petY, petSize int, cursorX, cursorY float64, day int32) petBrainInput {
	return petBrainInput{
		nowMS:       nowMS,
		workArea:    petWorkArea{left: 0, top: 0, right: 2400, bottom: 1400},
		pet:         petRect{x: float64(petX), y: float64(petY), w: float64(petSize), h: float64(petSize)},
		cursor:      petPoint{x: cursorX, y: cursorY},
		cursorValid: true,
		dayIndex:    day,
	}
}

func countBrainEvents(events []petBrainEvent, eventType petBrainEventType) int {
	count := 0
	for _, event := range events {
		if event.Type == eventType {
			count++
		}
	}
	return count
}

func findBrainEvent(events []petBrainEvent, eventType petBrainEventType) (petBrainEvent, bool) {
	for _, event := range events {
		if event.Type == eventType {
			return event, true
		}
	}
	return petBrainEvent{}, false
}

// quietConfig 关闭随机行为与物品生成的基准配置（测试按需覆盖）。
func quietConfig() petConfig {
	cfg := defaultPetConfig()
	cfg.seed = 42
	cfg.lookAroundPerMinute = 0
	cfg.lookAroundCooldownMinMS = 0
	cfg.lookAroundCooldownMaxMS = 0
	cfg.keyEchoPerMinute = 0
	cfg.keyEchoCooldownMinMS = 0
	cfg.keyEchoCooldownMaxMS = 0
	cfg.itemSpawnChance = 0
	cfg.moveIntervalMinMS = 100000
	cfg.moveIntervalMaxMS = 100000
	cfg.randomPointChance = 1
	cfg.rollIntervalMS = 1000
	return cfg
}

// newTestBrain 创建并完成首拍初始化的行为大脑，返回首个空闲输入。
func newTestBrain(cfg petConfig, petX, petY int, rng petRNG) (*petBrain, petBrainInput) {
	if rng == nil {
		rng = newPetRNG(cfg.seed)
	}
	brain := newPetBrain(cfg, rng)
	in := brainTestInput(0, petX, petY, 100, 900, 500, 1)
	brain.Tick(in)
	brain.TakeEvents()
	return brain, in
}

// ==== 状态机与互斥 ====

func TestStateTransitionTable(t *testing.T) {
	cases := []struct {
		from, to petMode
		want     bool
	}{
		{modeNone, modeIdle, true},
		{modeNone, modeDragging, true},
		{modeIdle, modeLookAround, true},
		{modeIdle, modeKeyEcho, true},
		{modeIdle, modeFreeMove, true},
		{modeIdle, modeMouseFollow, true},
		{modeIdle, modeItemSeek, true},
		{modeIdle, modeIdle, false},
		// 行为之间不直接互切
		{modeLookAround, modeKeyEcho, false},
		{modeLookAround, modeFreeMove, false},
		{modeFreeMove, modeMouseFollow, false},
		{modeMouseFollow, modeItemSeek, false},
		// 行为可以回到 idle
		{modeLookAround, modeIdle, true},
		{modeKeyEcho, modeIdle, true},
		{modeFreeMove, modeIdle, true},
		// 任何状态可被拖拽 / 展示独占打断
		{modeFreeMove, modeDragging, true},
		{modeKeyEcho, modeDragging, true},
		{modeMouseFollow, modeStateDisplay, true},
		{modeDragging, modeStateDisplay, true},
		{modeStateDisplay, modeDragging, true},
		// 拖拽与展示只能回到 idle
		{modeDragging, modeFreeMove, false},
		{modeDragging, modeKeyEcho, false},
		{modeStateDisplay, modeFreeMove, false},
		{modeStateDisplay, modeLookAround, false},
		{modeStateDisplay, modeIdle, true},
		{modeDragging, modeIdle, true},
	}
	for _, c := range cases {
		if got := allowedTransitions(c.from, c.to); got != c.want {
			t.Errorf("allowedTransitions(%s→%s)=%v，期望 %v", c.from, c.to, got, c.want)
		}
	}
}

func TestKeyEchoLeavesNoResidualState(t *testing.T) {
	cfg := quietConfig()
	cfg.keyEchoPerMinute = 60000 // 每次 roll 必中
	cfg.keyEchoWindowMinMS = 300
	cfg.keyEchoWindowMaxMS = 300
	cfg.keyEchoCooldownMinMS = 0
	cfg.keyEchoCooldownMaxMS = 0
	brain, in := newTestBrain(cfg, 100, 100, nil)
	brain.rng = fixedRNG{0.0}

	in.nowMS = 1000
	events := brain.Tick(in)
	if brain.Mode() != modeKeyEcho {
		t.Fatalf("固定停留掷点命中后应进入按键展示，实际 %s", brain.Mode())
	}
	if countBrainEvents(events, eventKeyEchoStarted) != 1 {
		t.Fatalf("应发出按键展示开始事件")
	}
	if ev, ok := brain.OnKeyDown(1050, 0x41, 0); !ok || ev.sequence != 1 {
		t.Fatalf("窗口内首次按键应通过且序号为 1")
	}
	if _, ok := brain.OnKeyDown(1050+keycapKeyThrottleMS/2, 0x42, 0); ok {
		t.Errorf("节流窗口内按键应被忽略")
	}

	in.nowMS = 1300
	events = brain.Tick(in)
	if brain.Mode() != modeIdle {
		t.Fatalf("窗口结束后应回到 idle，实际 %s", brain.Mode())
	}
	if countBrainEvents(events, eventKeyEchoFinished) != 1 {
		t.Errorf("离开按键展示应发出一次结束事件")
	}
	if brain.keycapSequence != 0 || brain.lastKeyMS != -1 {
		t.Errorf("按键展示结束后序号/节流时间应清理，实际 seq=%d last=%d", brain.keycapSequence, brain.lastKeyMS)
	}
	if _, ok := brain.OnKeyDown(1400, 0x41, 0); ok {
		t.Errorf("窗口外按键不应再通过（无残留状态）")
	}
}

func TestLookAroundViewAndCleanup(t *testing.T) {
	cfg := quietConfig()
	cfg.lookAroundPerMinute = 60000
	cfg.lookAroundMinMS = 2400
	cfg.lookAroundMaxMS = 2400
	cfg.lookAroundStepMS = 1200
	brain, in := newTestBrain(cfg, 100, 100, nil)
	brain.rng = fixedRNG{0.0}
	startView := brain.viewIdx

	in.nowMS = 1000
	events := brain.Tick(in)
	if brain.Mode() != modeLookAround {
		t.Fatalf("应进入环视，实际 %s", brain.Mode())
	}
	if countBrainEvents(events, eventLookAroundStarted) != 1 || countBrainEvents(events, eventIdleViewChanged) != 1 {
		t.Fatalf("环视开始应发出开始与朝向变化事件")
	}
	if brain.viewIdx == startView {
		t.Errorf("环视开始时应随机切换到一个不同的朝向")
	}
	in.nowMS = 2200
	if events = brain.Tick(in); countBrainEvents(events, eventIdleViewChanged) != 1 {
		t.Errorf("环视中应按间隔切换朝向")
	}
	in.nowMS = 3400
	events = brain.Tick(in)
	if brain.Mode() != modeIdle {
		t.Fatalf("环视到期应回到 idle，实际 %s", brain.Mode())
	}
	if countBrainEvents(events, eventLookAroundFinished) != 1 {
		t.Errorf("离开环视应发出结束事件")
	}
	if brain.lookNextStepMS != 0 {
		t.Errorf("环视结束后朝向步进计时应清零")
	}
}

func TestLookAroundCooldownSuppressesRapidRetrigger(t *testing.T) {
	cfg := quietConfig()
	cfg.lookAroundPerMinute = 60000 // 冷却结束后每次掷点必中
	cfg.lookAroundMinMS = 1000
	cfg.lookAroundMaxMS = 1000
	cfg.lookAroundStepMS = 500
	cfg.lookAroundCooldownMinMS = 15000
	cfg.lookAroundCooldownMaxMS = 15000
	brain, in := newTestBrain(cfg, 100, 100, fixedRNG{0.0})

	starts := 0
	firstEnd := int64(-1)
	for now := int64(100); now <= 30000; now += 100 {
		in.nowMS = now
		for _, ev := range brain.Tick(in) {
			if ev.Type == eventLookAroundStarted {
				starts++
			}
			if ev.Type == eventLookAroundFinished && firstEnd < 0 {
				firstEnd = now
			}
		}
	}
	if starts < 2 {
		t.Fatalf("冷却结束后应能再次环视，实际 %d 次", starts)
	}
	if firstEnd < 0 {
		t.Fatalf("首次环视应正常结束")
	}
	// 首次环视结束后的冷却期内不得再次开始；冷却后最多约每 2 秒一次（1s 冷却 + 1s 掷点周期）
	if starts > 10 {
		t.Errorf("冷却 + 掷点节流下 30 秒内最多约 8 次环视，实际 %d 次", starts)
	}
}

func TestDefaultRhythmIsCalm(t *testing.T) {
	cfg := defaultPetConfig()
	if cfg.lookAroundPerMinute > 1.0 {
		t.Errorf("默认环视基础频率过高：%.2f 次/分钟", cfg.lookAroundPerMinute)
	}
	if cfg.lookAroundCooldownMinMS < 10000 || cfg.lookAroundCooldownMaxMS <= cfg.lookAroundCooldownMinMS {
		t.Errorf("环视应配置足够冷却防止连续触发：%d-%d ms", cfg.lookAroundCooldownMinMS, cfg.lookAroundCooldownMaxMS)
	}
	if cfg.lookAroundMaxMS > 4000 {
		t.Errorf("单次环视不宜过长：%d ms", cfg.lookAroundMaxMS)
	}
	if cfg.keyEchoCooldownMinMS < 180000 || cfg.keyEchoWindowMaxMS > 12000 {
		t.Errorf("按键展示应保持低打扰：cooldown=%d window=%d", cfg.keyEchoCooldownMinMS, cfg.keyEchoWindowMaxMS)
	}
	if cfg.idleActivityDurationMinMS >= cfg.idleActivityIntervalMinMS {
		t.Errorf("待机小动作展示时长应远短于掷点间隔：duration=%d interval=%d",
			cfg.idleActivityDurationMinMS, cfg.idleActivityIntervalMinMS)
	}
	if cfg.idleActivityDurationMaxMS > 5000 {
		t.Errorf("待机小动作只应短暂停留，实际上限 %d ms", cfg.idleActivityDurationMaxMS)
	}
}

// ==== 固定停留：两个独立概率 ====

func TestFixedPositionIndependentTriggerProbabilities(t *testing.T) {
	// 只看环视：环视必中、按键为 0 → 进入环视
	cfgLook := quietConfig()
	cfgLook.lookAroundPerMinute = 60000
	brain, in := newTestBrain(cfgLook, 100, 100, fixedRNG{0.0})
	in.nowMS = 1000
	brain.Tick(in)
	if brain.Mode() != modeLookAround {
		t.Fatalf("look 概率必中、key 为 0 时应进入环视，实际 %s", brain.Mode())
	}

	// 只看按键：按键必中、环视为 0 → 进入按键展示
	cfgKey := quietConfig()
	cfgKey.keyEchoPerMinute = 60000
	cfgKey.keyEchoWindowMinMS = 300
	cfgKey.keyEchoWindowMaxMS = 300
	brain, in = newTestBrain(cfgKey, 100, 100, fixedRNG{0.0})
	in.nowMS = 1000
	brain.Tick(in)
	if brain.Mode() != modeKeyEcho {
		t.Fatalf("key 概率必中、look 为 0 时应进入按键展示，实际 %s", brain.Mode())
	}

	// 两者均为 0 → 始终固定停留
	cfgQuiet := quietConfig()
	brain, in = newTestBrain(cfgQuiet, 100, 100, fixedRNG{0.0})
	for now := int64(1000); now <= 5000; now += 1000 {
		in.nowMS = now
		brain.Tick(in)
	}
	if brain.Mode() != modeIdle {
		t.Fatalf("两个概率均为 0 时应一直保持固定停留，实际 %s", brain.Mode())
	}

	// 统计校验：两个行为各自独立掷点，命中率分别贴近各自设定概率
	cfgStat := quietConfig()
	cfgStat.lookAroundPerMinute = 6 // 每次 roll 0.1
	cfgStat.keyEchoPerMinute = 3    // 每次 roll 0.05
	statBrain := newPetBrain(cfgStat, newPetRNG(20261219))
	const rolls = 20000
	lookHits, keyHits, bothHits := 0, 0, 0
	for i := 0; i < rolls; i++ {
		look := statBrain.rollHits(cfgStat.lookAroundPerMinute)
		key := statBrain.rollHits(cfgStat.keyEchoPerMinute)
		if look {
			lookHits++
		}
		if key {
			keyHits++
		}
		if look && key {
			bothHits++
		}
	}
	lookRate := float64(lookHits) / rolls
	keyRate := float64(keyHits) / rolls
	if math.Abs(lookRate-0.1) > 0.012 {
		t.Errorf("环视命中率 %.4f 偏离设定 0.1", lookRate)
	}
	if math.Abs(keyRate-0.05) > 0.01 {
		t.Errorf("按键命中率 %.4f 偏离设定 0.05", keyRate)
	}
	expectedBoth := rolls * 0.1 * 0.05
	if math.Abs(float64(bothHits)-expectedBoth) > 25 {
		t.Errorf("双命中次数 %d 偏离独立乘积期望 %.1f", bothHits, expectedBoth)
	}
}

func TestSameTickDoubleHitPrefersKeyAndDefersLook(t *testing.T) {
	cfg := quietConfig()
	cfg.lookAroundPerMinute = 60000
	cfg.keyEchoPerMinute = 60000
	cfg.keyEchoWindowMinMS = 300
	cfg.keyEchoWindowMaxMS = 300
	cfg.keyEchoCooldownMinMS = 0
	cfg.keyEchoCooldownMaxMS = 0
	cfg.lookAroundMinMS = 1200
	cfg.lookAroundMaxMS = 1200
	brain, in := newTestBrain(cfg, 100, 100, fixedRNG{0.0})

	in.nowMS = 1000
	brain.Tick(in)
	if brain.Mode() != modeKeyEcho {
		t.Fatalf("同拍双命中应优先按键展示，实际 %s", brain.Mode())
	}
	in.nowMS = 1300
	brain.Tick(in)
	if brain.Mode() != modeIdle {
		t.Fatalf("按键展示到期应回到 idle，实际 %s", brain.Mode())
	}
	in.nowMS = 1330
	brain.Tick(in)
	if brain.Mode() != modeLookAround {
		t.Fatalf("被顺延的环视应在按键展示结束后的下一拍触发，实际 %s", brain.Mode())
	}
}

func TestKeyEchoCooldownDailyCapAndDayReset(t *testing.T) {
	cfg := quietConfig()
	cfg.keyEchoPerMinute = 60000
	cfg.keyEchoWindowMinMS = 300
	cfg.keyEchoWindowMaxMS = 300
	cfg.keyEchoCooldownMinMS = 2000
	cfg.keyEchoCooldownMaxMS = 2000
	cfg.keyEchoDailyCap = 2
	brain, in := newTestBrain(cfg, 100, 100, nil)
	brain.rng = fixedRNG{0.0}

	started := 0
	firstEnd := int64(-1)
	for now := int64(100); now <= 25000; now += 100 {
		in.nowMS = now
		for _, ev := range brain.Tick(in) {
			if ev.Type == eventKeyEchoStarted {
				started++
			}
			if ev.Type == eventKeyEchoFinished && firstEnd < 0 {
				firstEnd = now
			}
		}
	}
	if started != 2 {
		t.Errorf("每日上限 2 次，实际打开 %d 次", started)
	}
	if firstEnd < 0 {
		t.Fatalf("按键展示应正常结束")
	}
	// 同一天内冷却与上限均被遵守（第二次也不早于首次结束+冷却）
	// 跨天后重置每日计数
	in.dayIndex = 2
	in.nowMS = 25100
	for now := int64(25100); now <= 30000; now += 100 {
		in.nowMS = now
		for _, ev := range brain.Tick(in) {
			if ev.Type == eventKeyEchoStarted {
				started++
			}
		}
	}
	if started <= 2 {
		t.Errorf("跨天后每日上限应重置，实际累计 %d 次", started)
	}
}

// ==== 移动二选一概率 ====

func TestMoveChoiceRandomPointOrMouseFollow(t *testing.T) {
	// randomPointChance=1 → 自由移动到工作区随机可见点
	cfgRandom := quietConfig()
	cfgRandom.moveIntervalMinMS = 200
	cfgRandom.moveIntervalMaxMS = 200
	cfgRandom.randomPointChance = 1
	brain, in := newTestBrain(cfgRandom, 600, 500, nil)
	in.nowMS = 300
	events := brain.Tick(in)
	if brain.Mode() != modeFreeMove {
		t.Fatalf("randomPointChance=1 应进入自由移动，实际 %s", brain.Mode())
	}
	if countBrainEvents(events, eventMoveStarted) != 1 || countBrainEvents(events, eventMouseFollowStarted) != 0 {
		t.Errorf("自由移动应只发出移动开始事件")
	}
	target := brain.moveTo
	if target.x < cfgRandom.moveMarginPX || target.x > 2400-cfgRandom.moveMarginPX-100 {
		t.Errorf("随机目标 x=%.1f 超出可视工作区", target.x)
	}
	if target.y < cfgRandom.moveMarginPX || target.y > 1400-cfgRandom.moveMarginPX-100 {
		t.Errorf("随机目标 y=%.1f 超出可视工作区", target.y)
	}
	// 推进到结束
	for now := int64(300); now < 60000 && brain.Mode() == modeFreeMove; now += 50 {
		in.nowMS = now
		brain.Tick(in)
	}
	if brain.Mode() != modeIdle {
		t.Fatalf("自由移动完成后应回到 idle，实际 %s", brain.Mode())
	}
	if brain.Position().x != target.x || brain.Position().y != target.y {
		t.Errorf("自由移动结束位置应等于目标点，实际 (%.1f,%.1f) 期望 (%.1f,%.1f)",
			brain.Position().x, brain.Position().y, target.x, target.y)
	}

	// randomPointChance=0 + 光标有效 → 鼠标追踪
	cfgFollow := quietConfig()
	cfgFollow.moveIntervalMinMS = 200
	cfgFollow.moveIntervalMaxMS = 200
	cfgFollow.randomPointChance = 0
	cfgFollow.petMarginPX = 0
	cfgFollow.followStopMinPX = 60
	cfgFollow.followStopMaxPX = 60
	cfgFollow.followSpeedPx = 600
	cfgFollow.followMinMS = 8000
	cfgFollow.followMaxMS = 8000
	followBrain, fIn := newTestBrain(cfgFollow, 100, 100, nil)
	fIn.cursor = petPoint{x: 1000, y: 500}
	fIn.nowMS = 300
	events = followBrain.Tick(fIn)
	if followBrain.Mode() != modeMouseFollow {
		t.Fatalf("randomPointChance=0 应进入鼠标追踪，实际 %s", followBrain.Mode())
	}
	if countBrainEvents(events, eventMouseFollowStarted) != 1 {
		t.Errorf("应发出鼠标追踪开始事件")
	}
	finished := false
	for now := int64(316); now <= 8300; now += 16 {
		fIn.nowMS = now
		evs := followBrain.Tick(fIn)
		if followBrain.Mode() != modeMouseFollow {
			if countBrainEvents(evs, eventMouseFollowFinished) != 1 {
				t.Errorf("追踪结束应发出一次结束事件")
			}
			finished = true
			break
		}
	}
	if !finished {
		t.Fatalf("鼠标追踪应在追到光标或超时后结束")
	}
	centerX := followBrain.Position().x + 50
	centerY := followBrain.Position().y + 50
	if dist := math.Hypot(centerX-1000, centerY-500); dist > 80 {
		t.Errorf("追踪结束时桌宠中心应停在光标附近，实际距离 %.1f", dist)
	}

	// cursor 无效时回退到随机可视坐标点
	cfgFallback := quietConfig()
	cfgFallback.moveIntervalMinMS = 200
	cfgFallback.moveIntervalMaxMS = 200
	cfgFallback.randomPointChance = 0
	fbBrain, fbIn := newTestBrain(cfgFallback, 300, 300, nil)
	fbIn.cursorValid = false
	fbIn.nowMS = 300
	fbBrain.Tick(fbIn)
	if fbBrain.Mode() != modeFreeMove {
		t.Fatalf("光标无效时应回退随机可视坐标点移动，实际 %s", fbBrain.Mode())
	}
}

func TestExternalDisplayCancelsMoveAndResumesIdle(t *testing.T) {
	cfg := quietConfig()
	cfg.moveIntervalMinMS = 200
	cfg.moveIntervalMaxMS = 200
	cfg.randomPointChance = 1
	brain, in := newTestBrain(cfg, 600, 500, nil)
	in.nowMS = 300
	brain.Tick(in)
	if brain.Mode() != modeFreeMove {
		t.Fatalf("应已进入自由移动")
	}
	in.nowMS = 400
	in.externalDisplayActive = true
	events := brain.Tick(in)
	if brain.Mode() != modeStateDisplay {
		t.Fatalf("展示层出现时应独占进入状态展示，实际 %s", brain.Mode())
	}
	if countBrainEvents(events, eventMoveFinished) != 1 || countBrainEvents(events, eventStateDisplayStarted) != 1 {
		t.Errorf("被打断的移动应发出结束事件且展示应发出开始事件")
	}
	if brain.moveDurationMS != 0 {
		t.Errorf("移动被打断后应清理移动计时")
	}
	in.externalDisplayActive = false
	in.nowMS = 500
	events = brain.Tick(in)
	if brain.Mode() != modeIdle {
		t.Fatalf("展示结束后应回到 idle，实际 %s", brain.Mode())
	}
	if countBrainEvents(events, eventStateDisplayFinished) != 1 {
		t.Errorf("离开展示应发出结束事件")
	}
}

// ==== 点击互动 ====

func TestClickProbabilityProgressionAndCooldown(t *testing.T) {
	cfg := defaultPetConfig()
	tracker := newClickTracker(cfg, fixedRNG{0.0})
	base := tracker.chanceFor(1, cfg.clickStreakWindowMS+1)
	if math.Abs(base-cfg.clickBaseChance) > 1e-9 {
		t.Fatalf("单次点击概率应等于基础概率 %.2f，实际 %.2f", cfg.clickBaseChance, base)
	}
	c2 := tracker.chanceFor(2, 900)
	c2Fast := tracker.chanceFor(2, 100)
	c3Fast := tracker.chanceFor(3, 100)
	if c2 <= base {
		t.Errorf("连续点击第 2 次概率 %.3f 应高于基础概率 %.3f", c2, base)
	}
	if c2Fast <= c2 {
		t.Errorf("点击间隔更短时概率应更高：%.3f vs %.3f", c2Fast, c2)
	}
	if c3Fast <= c2Fast {
		t.Errorf("累计点击次数更多时概率应更高：%.3f vs %.3f", c3Fast, c2Fast)
	}
	if capped := tracker.chanceFor(100, 0); math.Abs(capped-cfg.clickMaxChance) > 1e-9 {
		t.Errorf("递进概率应封顶 %.2f，实际 %.2f", cfg.clickMaxChance, capped)
	}

	// 单击触发：内容是以琉璃身份写给月华的拟人化互动提示
	outcome := tracker.OnClick(1000)
	if !outcome.Send {
		t.Fatalf("单击应触发互动提示")
	}
	if !strings.HasPrefix(outcome.Content, "琉璃：") || !strings.Contains(outcome.Content, "月华") {
		t.Fatalf("互动提示应为琉璃身份写给月华，实际 %q", outcome.Content)
	}
	if strings.Contains(outcome.Content, "@月华") || strings.Contains(outcome.Content, "毫秒") || strings.Contains(outcome.Content, "「") {
		t.Errorf("互动提示不应是按钮点击式汇报或带状态标签/毫秒，实际 %q", outcome.Content)
	}
	if !strings.Contains(outcome.Content, "摸了摸月华的头") {
		t.Errorf("固定随机源下应命中「摸头」描述，实际 %q", outcome.Content)
	}
	if outcome.displayLabel() != "摸摸头" || outcome.Action.label != "摸摸头" {
		t.Errorf("桌宠展示标签应与发给月华的动作一致，实际 %q / %q", outcome.displayLabel(), outcome.Action.label)
	}
	for _, action := range petInteractions {
		if strings.TrimSpace(action.label) == "" || strings.TrimSpace(action.single) == "" || strings.TrimSpace(action.multi) == "" {
			t.Errorf("互动动作缺少标签或文案: %+v", action)
		}
	}
	// 冷却期内连续点击不重复发送
	if second := tracker.OnClick(1200); second.Send {
		t.Errorf("冷却期内不应再次发送")
	}
	if third := tracker.OnClick(1400); third.Streak != 3 {
		t.Errorf("连续点击次数应累计为 3，实际 %d", third.Streak)
	}
	// 冷却结束后且已超出连续点击窗口 → 重新计数发送
	if fourth := tracker.OnClick(3800); !fourth.Send || fourth.Streak != 1 {
		t.Fatalf("冷却结束后应可再次发送，实际 %+v", fourth)
	}

	// 关闭冷却以验证连续点击文案（递进概率提升）
	cfgText := defaultPetConfig()
	cfgText.clickSendCooldownMS = 0
	textTracker := newClickTracker(cfgText, fixedRNG{0.0})
	first := textTracker.OnClick(1000)
	if !first.Send {
		t.Fatalf("首次点击应发送")
	}
	second := textTracker.OnClick(1200)
	if !second.Send || second.Streak != 2 || second.IntervalMS != 200 {
		t.Fatalf("连续点击判定错误: %+v", second)
	}
	if second.Chance <= first.Chance {
		t.Errorf("连续点击概率应递进提升：%.3f vs %.3f", first.Chance, second.Chance)
	}
	if !strings.HasPrefix(second.Content, "琉璃：") || !strings.Contains(second.Content, "月华") {
		t.Errorf("连续互动也应为琉璃身份写给月华，实际 %q", second.Content)
	}
	if strings.Contains(second.Content, "毫秒") || strings.Contains(second.Content, "下啦") || strings.Contains(second.Content, "@月华") {
		t.Errorf("连续互动文案应自然拟人，不出现毫秒或计数汇报: %q", second.Content)
	}
	if !strings.Contains(second.Content, "又摸了摸月华的头") {
		t.Errorf("连续互动应使用对应的连续动作描述，实际 %q", second.Content)
	}
}

// ==== 物品生成、投喂与自动追踪 ====

func TestIdleActivitiesExcludeEatingAndDrinking(t *testing.T) {
	if len(idleActivities) == 0 {
		t.Fatalf("待机小动作池不应为空")
	}
	for _, frame := range idleActivities {
		if isRemovedEatingActivity(frame) {
			t.Errorf("随机动作池仍包含吃喝动作: %s", frame)
		}
	}
	for _, removed := range []string{
		"idle_event/cake.webp", "idle_event/burger.webp", "idle_event/drink.webp",
		"idle_event/watermelon.webp", "idle_event/fruit_tea.webp", "idle_event/noodles.webp",
	} {
		if !isRemovedEatingActivity(removed) {
			t.Errorf("%s 应被标记为已移除的吃喝动作", removed)
		}
		for _, frame := range idleActivities {
			if frame == removed {
				t.Errorf("吃喝动作 %s 不应出现在随机动作池", frame)
			}
		}
	}
}

func TestItemSpawnAtRandomReasonablePositionWhenMoving(t *testing.T) {
	cfg := quietConfig()
	cfg.itemSpawnChance = 1
	cfg.moveIntervalMinMS = 200
	cfg.moveIntervalMaxMS = 200
	cfg.randomPointChance = 1
	brain, in := newTestBrain(cfg, 500, 500, nil)
	in.nowMS = 300
	events := brain.Tick(in)
	if brain.Mode() != modeFreeMove {
		t.Fatalf("应进入自由移动，实际 %s", brain.Mode())
	}
	if countBrainEvents(events, eventItemSpawned) != 1 {
		t.Fatalf("itemSpawnChance=1 时移动应生成一件物品")
	}
	item, ok := brain.GroundItem()
	if !ok {
		t.Fatalf("生成后应存在地面物品")
	}
	// 随机合理位置：物品完整留在工作区内，且与桌宠移动前位置保持距离，不是原地留下
	if item.X < cfg.petMarginPX+4+20 || item.X > 2400-cfg.petMarginPX-4-20 ||
		item.Y < cfg.petMarginPX+4+20 || item.Y > 1400-cfg.petMarginPX-4-20 {
		t.Errorf("物品应生成在屏幕可视工作区内的合理位置，实际 (%.1f,%.1f)", item.X, item.Y)
	}
	// 桌宠移动前中心点 (550,550)
	if dist := math.Hypot(item.X-550, item.Y-550); dist < cfg.itemSpawnMinDistanceFactor*100 {
		t.Errorf("物品应远离桌宠当前位置（至少 %.0fpx），实际距离 %.1fpx，位置 (%.1f,%.1f)",
			cfg.itemSpawnMinDistanceFactor*100, dist, item.X, item.Y)
	}
	spec, found := itemSpecFor(item.Kind)
	if !found {
		t.Fatalf("生成的物品种类 %s 不在物品目录中", item.Kind)
	}
	if item.Frame != spec.Frame || item.Label != spec.Label || item.Image != spec.Image {
		t.Errorf("物品字段应与目录一致: %+v", item)
	}
	if item.Image == "" || !strings.HasPrefix(item.Image, itemAssetDir+"/") || item.Image == item.Frame {
		t.Errorf("留在原地的应是独立食物贴图而非人物帧，实际 image=%q frame=%q", item.Image, item.Frame)
	}
	for _, spec := range itemCatalog {
		data, err := fs.ReadFile(assets_embed.FrontendFS(), spec.Image)
		if err != nil {
			t.Errorf("物品 %s 的贴图 %s 不可读取: %v", spec.Kind, spec.Image, err)
			continue
		}
		if _, err := png.DecodeConfig(bytes.NewReader(data)); err != nil {
			t.Errorf("物品 %s 的贴图 %s 不是合法 PNG: %v", spec.Kind, spec.Image, err)
		}
	}
	ev, _ := findBrainEvent(events, eventItemSpawned)
	if ev.Item.ID != item.ID {
		t.Errorf("物品生成事件应携带同一物品")
	}
}

func TestItemAutoSeekEatsWithoutMoodAndUserDeliveryAddsMood(t *testing.T) {
	// --- 自动追踪：不吃到心情事件，只展示状态图 ---
	cfg := quietConfig()
	cfg.itemSpawnChance = 1
	cfg.moveIntervalMinMS = 200
	cfg.moveIntervalMaxMS = 200
	cfg.randomPointChance = 1
	cfg.walkSpeedPx = 2000
	brain, in := newTestBrain(cfg, 500, 500, nil)
	in.nowMS = 300
	events := brain.Tick(in)
	if brain.Mode() != modeFreeMove || countBrainEvents(events, eventItemSpawned) != 1 {
		t.Fatalf("首次移动应生成物品并开始自由移动")
	}
	item, _ := brain.GroundItem()
	// 等待自由移动结束
	for now := int64(300); now < 60000 && brain.Mode() != modeIdle; now += 20 {
		in.nowMS = now
		brain.Tick(in)
	}
	if brain.Mode() != modeIdle {
		t.Fatalf("首次移动应已结束，实际 %s", brain.Mode())
	}
	// 下一次移动触发：存在未投喂物品 → 直接进入物品追踪
	in.nowMS = brain.nextMoveAtMS
	events = brain.Tick(in)
	if brain.Mode() != modeItemSeek {
		t.Fatalf("存在未投喂物品时下一次移动应进入物品追踪，实际 %s", brain.Mode())
	}
	if countBrainEvents(events, eventMoveStarted) != 1 || countBrainEvents(events, eventItemSpawned) != 0 {
		t.Errorf("物品追踪不应再次生成新物品")
	}
	// 追踪到物品位置
	var eatEvents []petBrainEvent
	for now := in.nowMS; now < in.nowMS+60000; now += 20 {
		in.nowMS = now
		eatEvents = append(eatEvents, brain.Tick(in)...)
		if brain.Mode() == modeStateDisplay {
			break
		}
	}
	if brain.Mode() != modeStateDisplay {
		t.Fatalf("到达物品位置后应进入状态展示，实际 %s", brain.Mode())
	}
	if countBrainEvents(eatEvents, eventItemEaten) != 1 {
		t.Errorf("应发出一次自动吃掉事件")
	}
	if countBrainEvents(eatEvents, eventItemDelivered) != 0 {
		t.Errorf("自动追踪吃掉不应产生用户投喂事件（不增加心情值）")
	}
	feedback, ok := findBrainEvent(eatEvents, eventDisplayFeedback)
	if !ok || feedback.Frame != item.Frame || !strings.Contains(feedback.Label, "吃掉") {
		t.Errorf("应展示与物品匹配的状态图与文案，实际 %+v", feedback)
	}
	if _, exists := brain.GroundItem(); exists {
		t.Errorf("吃掉后地面物品应消失")
	}
	centerX := brain.Position().x + 50
	centerY := brain.Position().y + 50
	if math.Abs(centerX-item.X) > 0.5 || math.Abs(centerY-item.Y) > 0.5 {
		t.Errorf("应到达物品位置，实际中心 (%.1f,%.1f) 物品 (%.1f,%.1f)", centerX, centerY, item.X, item.Y)
	}
	// 展示到期回到 idle
	in.nowMS += cfg.itemEatDisplayMS + 1
	brain.Tick(in)
	if brain.Mode() != modeIdle {
		t.Errorf("展示到期后应回到 idle，实际 %s", brain.Mode())
	}

	// --- 用户拖拽投喂：立即展示匹配状态图并产生投喂事件（窗口层据此增加心情值） ---
	cfg2 := quietConfig()
	cfg2.itemSpawnChance = 1
	cfg2.moveIntervalMinMS = 200
	cfg2.moveIntervalMaxMS = 200
	cfg2.randomPointChance = 1
	brain2, in2 := newTestBrain(cfg2, 400, 400, nil)
	in2.nowMS = 300
	events = brain2.Tick(in2)
	item2, ok := brain2.GroundItem()
	if !ok {
		t.Fatalf("应已生成物品")
	}
	// 用户拖动物品到新位置
	brain2.MoveGroundItem(820, 640)
	if moved, _ := brain2.GroundItem(); moved.X != 820 || moved.Y != 640 {
		t.Errorf("拖拽物品应更新物品位置，实际 (%.1f,%.1f)", moved.X, moved.Y)
	}
	delivered, ok := brain2.DeliverGroundItemByUser(1500)
	if !ok || delivered.ID != item2.ID {
		t.Fatalf("用户投喂应成功返回对应物品")
	}
	events = append(events, brain2.TakeEvents()...)
	if countBrainEvents(events, eventItemDelivered) != 1 {
		t.Errorf("用户投喂应发出一次投喂事件")
	}
	feedback, ok = findBrainEvent(events, eventDisplayFeedback)
	if !ok || feedback.Frame != item2.Frame || !strings.Contains(feedback.Label, "吃到") {
		t.Errorf("用户投喂应展示匹配状态图并标注「吃到」，实际 %+v", feedback)
	}
	if brain2.Mode() != modeStateDisplay {
		t.Errorf("用户投喂后应立即进入状态展示，实际 %s", brain2.Mode())
	}
	if _, exists := brain2.GroundItem(); exists {
		t.Errorf("投喂后地面物品应被移除")
	}
	if _, ok := brain2.DeliverGroundItemByUser(1600); ok {
		t.Errorf("没有地面物品时投喂不应继续成功")
	}
	// 心情值只在投喂时增加
	mood := newMoodState(60)
	mood.Add(cfg2.moodGainPerFood)
	if mood.Value() != 60+cfg2.moodGainPerFood {
		t.Errorf("投喂后心情值应增加 %d，实际 %d", cfg2.moodGainPerFood, mood.Value())
	}
}

// ==== 展示层优先级与过期 ====

func TestDisplayLayerPriorityAndExpiry(t *testing.T) {
	display := newDisplayController()
	display.Set(displayLayer{Kind: displayLayerAgent, Priority: displayPriorityAgent, Frame: "agent", Label: "思考中", UntilMS: 1000})
	display.Set(displayLayer{Kind: displayLayerReminder, Priority: displayPriorityReminder, Frame: "reminder", Label: "琉璃提醒", UntilMS: 900})
	display.Set(displayLayer{Kind: displayLayerFeedback, Priority: displayPriorityFeedback, Frame: "food", Label: "吃到蛋糕", UntilMS: 800})
	if !display.Active(500) {
		t.Fatalf("存在活动层时 Active 应为 true")
	}
	if layer, ok := display.ActiveFrame(500); !ok || layer.Frame != "food" {
		t.Errorf("500ms 应优先展示最高优先级的反馈帧，实际 %+v", layer)
	}
	if layer, ok := display.ActiveLabel(500); !ok || layer.Label != "吃到蛋糕" {
		t.Errorf("500ms 应展示最高优先级文字")
	}
	display.ClearExpired(800)
	if layer, ok := display.ActiveFrame(800); !ok || layer.Frame != "reminder" {
		t.Errorf("反馈过期后应轮到提醒层，实际 %+v", layer)
	}
	display.ClearExpired(900)
	if layer, ok := display.ActiveFrame(900); !ok || layer.Frame != "agent" {
		t.Errorf("提醒过期后应轮到智能体状态层，实际 %+v", layer)
	}
	display.ClearExpired(1000)
	if display.Active(1000) {
		t.Errorf("全部过期后不应再有活动展示层")
	}
	// 同优先级后写入者优先
	display.Set(displayLayer{Kind: displayLayerVoice, Priority: displayPriorityVoice, Frame: "voice-a"})
	display.Set(displayLayer{Kind: "voice_b", Priority: displayPriorityVoice, Frame: "voice-b"})
	if layer, _ := display.ActiveFrame(2000); layer.Frame != "voice-b" {
		t.Errorf("同优先级应展示后写入的层，实际 %s", layer.Frame)
	}
	display.Reset()
	if display.Active(2000) {
		t.Errorf("Reset 后不应有残留展示层")
	}
}

// ==== 时间提醒（纯逻辑） ====

func TestReminderSlotBoundariesAndLateNightOwnership(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cases := []struct {
		when    time.Time
		wantOK  bool
		wantID  string
		wantDay string
	}{
		{time.Date(2026, 12, 19, 6, 0, 0, 0, loc), true, "breakfast", "2026-12-19"},
		{time.Date(2026, 12, 19, 7, 9, 0, 0, loc), true, "breakfast", "2026-12-19"},
		{time.Date(2026, 12, 19, 7, 10, 0, 0, loc), false, "", ""},
		{time.Date(2026, 12, 19, 12, 0, 0, 0, loc), true, "lunch", "2026-12-19"},
		{time.Date(2026, 12, 19, 13, 19, 0, 0, loc), true, "lunch", "2026-12-19"},
		{time.Date(2026, 12, 19, 13, 20, 0, 0, loc), false, "", ""},
		{time.Date(2026, 12, 19, 18, 0, 0, 0, loc), true, "dinner", "2026-12-19"},
		{time.Date(2026, 12, 19, 19, 24, 0, 0, loc), true, "dinner", "2026-12-19"},
		{time.Date(2026, 12, 19, 23, 0, 0, 0, loc), true, "latenight", "2026-12-19"},
		{time.Date(2026, 12, 20, 0, 30, 0, 0, loc), true, "latenight", "2026-12-19"},
		{time.Date(2026, 12, 20, 1, 29, 0, 0, loc), true, "latenight", "2026-12-19"},
		{time.Date(2026, 12, 20, 1, 30, 0, 0, loc), false, "", ""},
		{time.Date(2026, 12, 20, 3, 0, 0, 0, loc), false, "", ""},
	}
	for _, c := range cases {
		slot, dayKey, ok := reminderSlotAt(c.when)
		if ok != c.wantOK {
			t.Errorf("%s 命中结果 %v，期望 %v", c.when.Format("15:04"), ok, c.wantOK)
			continue
		}
		if ok && (slot.ID != c.wantID || dayKey != c.wantDay) {
			t.Errorf("%s => (%s,%s)，期望 (%s,%s)", c.when.Format("15:04"), slot.ID, dayKey, c.wantID, c.wantDay)
		}
	}
}

func TestReminderSchedulerRules(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	oldBridge := currentReminderBridge()
	defer SetReminderBridge(oldBridge)

	allow := true
	claims := 0
	var claimArgs []string
	SetReminderBridge(ReminderBridge{
		ClaimSlot: func(now time.Time, dayKey, slotID string) bool {
			claims++
			claimArgs = append(claimArgs, dayKey+"|"+slotID)
			return allow
		},
	})
	cfg := defaultPetConfig()

	// 用户不在电脑前：不触发，也不占用槽位
	scheduler := newReminderScheduler(cfg)
	lunch := time.Date(2026, 12, 19, 12, 30, 0, 0, loc)
	if prompt := scheduler.Tick(lunch, 10*time.Minute, false); prompt != nil {
		t.Fatalf("用户离开电脑超过阈值时不应触发提醒")
	}
	if claims != 0 {
		t.Fatalf("不在电脑前不应询问生活系统占用槽位，实际调用 %d 次", claims)
	}
	// 忙碌：跳过
	if prompt := scheduler.Tick(lunch, 5*time.Second, true); prompt != nil {
		t.Fatalf("busy 时不应触发提醒")
	}
	// 用户仍在操作电脑：触发成功的午餐提醒
	prompt := scheduler.Tick(lunch, 20*time.Second, false)
	if prompt == nil {
		t.Fatalf("午餐时段且用户在场应触发提醒")
	}
	if claims != 1 {
		t.Errorf("应询问生活系统一次，实际 %d", claims)
	}
	if prompt.Kind != reminderLunch || prompt.SlotID != "lunch" {
		t.Errorf("提醒类别错误: %+v", prompt)
	}
	if !strings.HasPrefix(prompt.AgentPrompt, "琉璃：") {
		t.Errorf("提醒内容应以琉璃身份写给月华: %q", prompt.AgentPrompt)
	}
	if !strings.Contains(prompt.AgentPrompt, "月华") || !strings.Contains(prompt.AgentPrompt, "午餐时间") || !strings.Contains(prompt.AgentPrompt, "午饭") {
		t.Errorf("提醒内容应提示月华在午餐时段做出关心反应: %q", prompt.AgentPrompt)
	}
	// 同一槽位当天只触发一次
	if again := scheduler.Tick(lunch.Add(2*time.Minute), 5*time.Second, false); again != nil {
		t.Errorf("同一餐点槽位当天不应重复触发")
	}
	if claims != 1 {
		t.Errorf("已触发槽位不应再次询问生活系统，实际 %d 次", claims)
	}

	// 生活系统已在同槽位计划事件（ClaimSlot=false）：放弃且不再重试
	allow = false
	claims = 0
	conflict := newReminderScheduler(cfg)
	dinner := time.Date(2026, 12, 19, 18, 30, 0, 0, loc)
	if prompt := conflict.Tick(dinner, 5*time.Second, false); prompt != nil {
		t.Fatalf("ClaimSlot 返回 false 时应放弃本次提醒")
	}
	if claims != 1 {
		t.Errorf("应只询问一次生活系统，实际 %d", claims)
	}
	if prompt := conflict.Tick(dinner.Add(time.Minute), 5*time.Second, false); prompt != nil {
		t.Fatalf("放弃后本时段不应再次触发")
	}
	if claims != 1 {
		t.Errorf("ClaimSlot=false 后不应重试，实际 %d 次", claims)
	}

	// 深夜跨零点归属同一天：23:30 触发后，次日 00:30 不再重复
	allow = true
	claims = 0
	claimArgs = nil
	night := newReminderScheduler(cfg)
	late := time.Date(2026, 12, 19, 23, 30, 0, 0, loc)
	first := night.Tick(late, 5*time.Second, false)
	if first == nil || first.Kind != reminderLateNight {
		t.Fatalf("23:30 应触发深夜提醒，实际 %+v", first)
	}
	if second := night.Tick(time.Date(2026, 12, 20, 0, 30, 0, 0, loc), 5*time.Second, false); second != nil {
		t.Errorf("跨零点后同一晚深夜提醒不应重复触发")
	}
	if claims != 1 {
		t.Errorf("跨零点重复判定应复用同一槽位，实际调用 %d 次", claims)
	}
	if len(claimArgs) == 0 || claimArgs[0] != "2026-12-19|latenight" {
		t.Errorf("深夜提醒应归属开始那天，实际 %v", claimArgs)
	}
	// 次日早餐可以正常再次触发（不会因前一晚的已触发记录被挡住）
	if nextDay := night.Tick(time.Date(2026, 12, 20, 6, 30, 0, 0, loc), 5*time.Second, false); nextDay == nil || nextDay.Kind != reminderBreakfast {
		t.Errorf("次日早餐应正常触发，实际 %+v", nextDay)
	}
}

// ==== 全链路模拟 ====

func TestFullChainSimulationWithoutResidualState(t *testing.T) {
	cfg := quietConfig()
	cfg.itemSpawnChance = 1
	cfg.moveIntervalMinMS = 200
	cfg.moveIntervalMaxMS = 200
	cfg.randomPointChance = 1
	cfg.walkSpeedPx = 2000
	cfg.itemEatDisplayMS = 3600
	brain, in := newTestBrain(cfg, 300, 400, nil)

	// 1) 固定停留 → 移动触发（二选一：随机点）→ 屏幕随机合理位置生成物品
	in.nowMS = 300
	events := brain.Tick(in)
	if brain.Mode() != modeFreeMove || countBrainEvents(events, eventItemSpawned) != 1 {
		t.Fatalf("阶段1：应进入自由移动并生成物品")
	}
	for now := int64(300); now < 30000 && brain.Mode() == modeFreeMove; now += 20 {
		in.nowMS = now
		brain.Tick(in)
	}
	if brain.Mode() != modeIdle {
		t.Fatalf("阶段1：移动应回到 idle，实际 %s", brain.Mode())
	}

	// 2) 下一次移动 → 自动追踪未投喂物品 → 到达后展示状态图（无投喂事件）
	in.nowMS = brain.nextMoveAtMS
	events = brain.Tick(in)
	if brain.Mode() != modeItemSeek {
		t.Fatalf("阶段2：应追踪未投喂物品，实际 %s", brain.Mode())
	}
	var eatEvents []petBrainEvent
	for now := in.nowMS; now < in.nowMS+30000; now += 20 {
		in.nowMS = now
		eatEvents = append(eatEvents, brain.Tick(in)...)
		if brain.Mode() == modeStateDisplay {
			break
		}
	}
	if brain.Mode() != modeStateDisplay || countBrainEvents(eatEvents, eventItemEaten) != 1 {
		t.Fatalf("阶段2：应到达物品并进入展示，实际 %s", brain.Mode())
	}
	if countBrainEvents(eatEvents, eventItemDelivered) != 0 {
		t.Errorf("阶段2：自动吃掉不应产生投喂事件")
	}
	// 3) 展示到期自动回 idle
	in.nowMS += cfg.itemEatDisplayMS + 20
	events = brain.Tick(in)
	if brain.Mode() != modeIdle || countBrainEvents(events, eventStateDisplayFinished) != 1 {
		t.Fatalf("阶段3：展示到期应回 idle 并发出结束事件，实际 %s", brain.Mode())
	}

	// 4) 拖拽最高优先级：任何状态都可被拖拽打断，松手回到 idle 且无残留
	in.nowMS += 100
	in.dragging = true
	events = brain.Tick(in)
	if brain.Mode() != modeDragging || countBrainEvents(events, eventDragStarted) != 1 {
		t.Fatalf("阶段4：应进入拖拽，实际 %s", brain.Mode())
	}
	in.nowMS += 100
	in.dragging = false
	events = brain.Tick(in)
	if brain.Mode() != modeIdle || countBrainEvents(events, eventDragEnded) != 1 {
		t.Fatalf("阶段4：松手应回 idle 并发出拖拽结束事件，实际 %s", brain.Mode())
	}

	// 5) 拖拽期间即使展示出现也让位；展示期间拖拽可以打断展示
	in.nowMS += 100
	in.externalDisplayActive = true
	in.dragging = true
	brain.Tick(in)
	if brain.Mode() != modeDragging {
		t.Fatalf("阶段5：拖拽应优先于展示，实际 %s", brain.Mode())
	}
	in.dragging = false
	in.nowMS += 100
	brain.Tick(in)
	if brain.Mode() != modeStateDisplay {
		t.Fatalf("阶段5：松手后仍有展示层应进入展示，实际 %s", brain.Mode())
	}
	in.nowMS += 100
	in.externalDisplayActive = false
	events = brain.Tick(in)
	if brain.Mode() != modeIdle || countBrainEvents(events, eventStateDisplayFinished) != 1 {
		t.Fatalf("阶段5：展示结束应回 idle 并清理展示状态，实际 %s", brain.Mode())
	}
	if brain.groundItem != nil {
		t.Errorf("全流程结束后不应残留地面物品")
	}
	if brain.keycapSequence != 0 || brain.moveDurationMS != 0 {
		t.Errorf("全流程结束后不应残留键帽序号或移动计时")
	}
}

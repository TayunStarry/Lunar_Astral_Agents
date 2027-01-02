package desktoppet

import (
	"io/fs"
	"math"
	"strings"
	"testing"
	"time"

	"LunarSubsystem/AssetsEmbed"
)

func loadTestKeymap(t *testing.T) *keycapKeymap {
	t.Helper()
	data, err := fs.ReadFile(assets_embed.DesktoppetFS(), keycapKeymapFile)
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

func TestKeycapKeymapUsesAtlasWebPBases(t *testing.T) {
	km := loadTestKeymap(t)
	fsys := assets_embed.DesktoppetFS()
	for _, plate := range []string{"wide", "narrow"} {
		base := km.bases[plate]
		if !strings.HasPrefix(base, "atlas/") || !strings.HasSuffix(base, ".webp") {
			t.Fatalf("%s 底图应指向 atlas 下的 WebP，实际 %q", plate, base)
		}
		if _, err := fs.Stat(fsys, base); err != nil {
			t.Fatalf("%s 底图 %s 不可用: %v", plate, base, err)
		}
	}
	wide := km.plates["wide"]
	narrow := km.plates["narrow"]
	if wide.cx < 280 || wide.angle >= 0 {
		t.Errorf("新版 wide 牌面应位于右侧且上倾，实际 cx=%.1f angle=%.2f", wide.cx, wide.angle)
	}
	if narrow.cx > 256 || narrow.angle <= 0 {
		t.Errorf("新版 narrow 牌面应位于偏左且下倾，实际 cx=%.1f angle=%.2f", narrow.cx, narrow.angle)
	}
	// 旧 PNG 底图不得再留在桌宠资源根目录中。
	for _, name := range []string{"keycap_wide.png", "keycap_narrow.png", "keycap_wide-new.png", "keycap_narrow-new.png"} {
		if _, err := fs.Stat(fsys, name); err == nil {
			t.Errorf("桌宠资源根目录中不应残留旧底图 %s", name)
		}
	}
	if _, err := fs.Stat(fsys, "keycap"); err == nil {
		t.Error("桌宠资源中不应保留已移除的 keycap/ 子目录")
	}
}

func TestKeycapDisplaySingleKeyAndClear(t *testing.T) {
	display := newKeycapDisplay()
	if display.Visible() {
		t.Fatalf("初始不应展示按键")
	}
	if _, ok := display.Current(); ok {
		t.Fatalf("初始不应有当前按键")
	}
	entry := keycapEntry{vk: 0x41, modifiers: 4, atMS: 1000}
	display.Show(entry)
	if !display.Visible() {
		t.Fatalf("Show 后应处于展示状态")
	}
	got, ok := display.Current()
	if !ok || got != entry {
		t.Fatalf("当前按键=%+v ok=%v，期望 %+v", got, ok, entry)
	}
	display.Clear()
	if display.Visible() {
		t.Errorf("Clear 后不应残留展示状态")
	}
	if _, ok := display.Current(); ok {
		t.Errorf("Clear 后不应残留当前按键")
	}
}

func TestPanelSizeMappingAndThumb(t *testing.T) {
	trackX, trackEnd, _ := settingsSliderGeometry()
	if got := settingsSizeForX(int(trackX) - 50); got != minPetSize {
		t.Errorf("左端外应夹到最小尺寸，实际 %d", got)
	}
	if got := settingsSizeForX(int(trackEnd) + 50); got != maxPetSize {
		t.Errorf("右端外应夹到最大尺寸，实际 %d", got)
	}
	mid := settingsSizeForX(int((trackX + trackEnd) / 2))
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
	for _, kind := range []petEffectKind{petEffectReminder, petEffectSpeak, petEffectDrop, petEffectReply, petEffectMood} {
		effects.trigger(kind, 4000, 200)
		small := make([]byte, 200*200*4)
		effects.renderPremul(small, 200, 4060)
	}
}

func TestHeartParticleCoverageIsNotFilledSquare(t *testing.T) {
	const partSize = 6.0
	if got := heartCoverage(0, 0, partSize); got < 0.95 {
		t.Errorf("心形中心应被填满，实际覆盖率 %.2f", got)
	}
	// 方形包围盒四角与顶部中央凹口必须落在心形外，不能再渲染成实心方块。
	for _, pt := range [][2]float64{{5.8, 5.8}, {-5.8, 5.8}, {5.8, -5.8}, {-5.8, -5.8}, {0, -5.0}} {
		if got := heartCoverage(pt[0], pt[1], partSize); got > 0.05 {
			t.Errorf("心形外点 (%+v) 不应有覆盖率，实际 %.2f", pt, got)
		}
	}
	// 两个顶部圆瓣应保留覆盖率。
	if got := heartCoverage(2.2, -2.8, partSize); got <= 0.5 {
		t.Errorf("心形顶部圆瓣应有覆盖率，实际 %.2f", got)
	}
}

func TestDropEffectSpawnsAtFeet(t *testing.T) {
	const petPx = 168
	effects := newPetEffectSystem()
	effects.trigger(petEffectDrop, 1000, petPx)
	if len(effects.particles) == 0 {
		t.Fatal("落地应生成尘雾粒子")
	}
	footLimit := float64(petPx) * 0.9
	for _, p := range effects.particles {
		if p.shape != 0 {
			t.Errorf("落地尘雾应为圆粒子，实际 shape=%d", p.shape)
		}
		if p.y <= footLimit || p.y >= float64(petPx) {
			t.Errorf("尘雾应生成在脚底附近（y 在 %.1f-%.1f），实际 y=%.1f", footLimit, float64(petPx), p.y)
		}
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

func brainTestInput(nowMS int64, petX, petY, petSize int, cursorX, cursorY float64) petBrainInput {
	return petBrainInput{
		nowMS:       nowMS,
		workArea:    petWorkArea{left: 0, top: 0, right: 2400, bottom: 1400},
		pet:         petRect{x: float64(petX), y: float64(petY), w: float64(petSize), h: float64(petSize)},
		cursor:      petPoint{x: cursorX, y: cursorY},
		cursorValid: true,
		walkReady:   [8]bool{true, true, true, true, true, true, true, true},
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
	cfg.keyEchoChance = 0
	cfg.moveIntervalMinMS = 100000
	cfg.moveIntervalMaxMS = 100000
	cfg.randomPointChance = 1
	return cfg
}

// newTestBrain 创建并完成首拍初始化的行为大脑，返回首个空闲输入。
func newTestBrain(cfg petConfig, petX, petY int, rng petRNG) (*petBrain, petBrainInput) {
	if rng == nil {
		rng = newPetRNG(cfg.seed)
	}
	brain := newPetBrain(cfg, rng)
	in := brainTestInput(0, petX, petY, 100, 900, 500)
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
		{modeIdle, modeKeyEcho, true},
		{modeIdle, modeFreeMove, true},
		{modeIdle, modeMouseFollow, true},
		{modeIdle, modeShopSeek, true},
		{modeIdle, modeIdle, false},
		// 行为之间不直接互切
		{modeKeyEcho, modeFreeMove, false},
		{modeFreeMove, modeMouseFollow, false},
		{modeMouseFollow, modeShopSeek, false},
		// 行为可以回到 idle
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
		{modeStateDisplay, modeKeyEcho, false},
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
	cfg.keyEchoChance = 1.0
	cfg.keyEchoDisplayMS = 300
	cfg.keyEchoCooldownMS = 5000
	brain, in := newTestBrain(cfg, 100, 100, fixedRNG{0.0})

	// 待机时间流逝本身不应自动触发按键展示。
	in.nowMS = 1000
	events := brain.Tick(in)
	if brain.Mode() != modeIdle || countBrainEvents(events, eventKeyEchoStarted) != 0 {
		t.Fatalf("待机掷拍不应自动进入按键展示，实际 mode=%s", brain.Mode())
	}

	ev, ok := brain.OnKeyDown(1000, 0x41, 0)
	if !ok || ev.sequence != 1 || ev.vk != 0x41 {
		t.Fatalf("待机按键命中后应返回当前按键事件，实际 ev=%+v ok=%v", ev, ok)
	}
	if brain.Mode() != modeKeyEcho || brain.ModeUntilMS() != 1300 {
		t.Fatalf("命中后应进入 300ms 按键展示，实际 mode=%s until=%d", brain.Mode(), brain.ModeUntilMS())
	}
	if countBrainEvents(brain.TakeEvents(), eventKeyEchoStarted) != 1 {
		t.Errorf("应发出一次按键展示开始事件")
	}
	if _, ok := brain.OnKeyDown(1050, 0x42, 0); ok {
		t.Errorf("展示期间不应再接受新按键")
	}

	in.nowMS = 1299
	brain.Tick(in)
	if brain.Mode() != modeKeyEcho {
		t.Fatalf("未到展示截止时间应保持按键展示，实际 %s", brain.Mode())
	}

	in.nowMS = 1300
	events = brain.Tick(in)
	if brain.Mode() != modeIdle {
		t.Fatalf("展示结束后应回到 idle，实际 %s", brain.Mode())
	}
	if countBrainEvents(events, eventKeyEchoFinished) != 1 {
		t.Errorf("离开按键展示应发出一次结束事件")
	}
	if brain.keycapSequence != 0 || brain.lastKeyMS != -1 {
		t.Errorf("按键展示结束后序号/节流时间应清理，实际 seq=%d last=%d", brain.keycapSequence, brain.lastKeyMS)
	}
	if _, ok := brain.OnKeyDown(1400, 0x41, 0); ok {
		t.Errorf("冷却未结束时按键不应通过")
	}
}

func TestCursorFacingQuadrantMapping(t *testing.T) {
	pet := petRect{x: 100, y: 100, w: 100, h: 100} // 中心 (150, 150)
	cases := []struct {
		name   string
		cursor petPoint
		want   int
	}{
		{"正上方→正面", petPoint{150, 20}, idleViewFront},
		{"正下方→正面", petPoint{150, 280}, idleViewFront},
		{"正左方→左前", petPoint{20, 150}, idleViewLeft},
		{"正右方→右前", petPoint{280, 150}, idleViewRight},
		{"左上靠近水平→左前", petPoint{20, 130}, idleViewLeft},
		{"右上靠近水平→右前", petPoint{280, 130}, idleViewRight},
		{"左上靠近垂直→正面", petPoint{100, 20}, idleViewFront},
		{"右下靠近垂直→正面", petPoint{200, 280}, idleViewFront},
		{"恰好对角线平局→正面", petPoint{40, 40}, idleViewFront},
		{"中心点→正面", petPoint{150, 150}, idleViewFront},
	}
	for _, c := range cases {
		if got := cursorFacingView(c.cursor, pet); got != c.want {
			t.Errorf("%s: cursorFacingView(%+v) = %d，期望 %d", c.name, c.cursor, got, c.want)
		}
	}
}

func TestCursorFacingIntervalThrottleAndEvents(t *testing.T) {
	cfg := quietConfig()
	cfg.cursorFacingIntervalMS = 120
	brain, in := newTestBrain(cfg, 100, 100, nil)
	if brain.Mode() != modeIdle {
		t.Fatalf("初始化后应处于 idle，实际 %s", brain.Mode())
	}

	in.cursorValid = true
	in.cursor = petPoint{50, 150} // 左侧
	in.nowMS = 100
	events := brain.Tick(in)
	if brain.Mode() != modeIdle {
		t.Fatalf("朝向更新不应切换顶层状态，实际 %s", brain.Mode())
	}
	if brain.ViewIdx() != idleViewLeft {
		t.Fatalf("鼠标在左侧时应朝向左前，实际 %d", brain.ViewIdx())
	}
	if countBrainEvents(events, eventIdleViewChanged) != 1 {
		t.Fatalf("朝向变化应发出一次事件，实际 %d", countBrainEvents(events, eventIdleViewChanged))
	}

	// 未到采样间隔：鼠标移到右侧也不立即切换。
	in.cursor = petPoint{260, 150}
	in.nowMS = 180
	events = brain.Tick(in)
	if brain.ViewIdx() != idleViewLeft || countBrainEvents(events, eventIdleViewChanged) != 0 {
		t.Fatalf("采样间隔内不应切换朝向: view=%d events=%d", brain.ViewIdx(), countBrainEvents(events, eventIdleViewChanged))
	}
	// 到达下一次采样时刻：切到右前。
	in.nowMS = 220
	events = brain.Tick(in)
	if brain.ViewIdx() != idleViewRight || countBrainEvents(events, eventIdleViewChanged) != 1 {
		t.Fatalf("到达采样间隔应切到右前: view=%d events=%d", brain.ViewIdx(), countBrainEvents(events, eventIdleViewChanged))
	}

	// 光标失效时保持当前朝向。
	in.cursorValid = false
	in.cursor = petPoint{50, 150}
	in.nowMS = 400
	events = brain.Tick(in)
	if brain.ViewIdx() != idleViewRight || countBrainEvents(events, eventIdleViewChanged) != 0 {
		t.Fatalf("光标失效时不应改变朝向: view=%d events=%d", brain.ViewIdx(), countBrainEvents(events, eventIdleViewChanged))
	}

	// 光标恢复后，上/下区都映射为正面；相同朝向不重复发事件。
	in.cursorValid = true
	in.cursor = petPoint{150, 20}
	in.nowMS = 600
	events = brain.Tick(in)
	if brain.ViewIdx() != idleViewFront || countBrainEvents(events, eventIdleViewChanged) != 1 {
		t.Fatalf("鼠标在正上方应切到正面: view=%d events=%d", brain.ViewIdx(), countBrainEvents(events, eventIdleViewChanged))
	}
	in.cursor = petPoint{150, 280}
	in.nowMS = 800
	events = brain.Tick(in)
	if brain.ViewIdx() != idleViewFront || countBrainEvents(events, eventIdleViewChanged) != 0 {
		t.Fatalf("正下方仍为正面且不应重复发事件: view=%d events=%d", brain.ViewIdx(), countBrainEvents(events, eventIdleViewChanged))
	}
}

func TestDefaultRhythmIsCalm(t *testing.T) {
	cfg := defaultPetConfig()
	if cfg.cursorFacingIntervalMS < 60 || cfg.cursorFacingIntervalMS > 250 {
		t.Errorf("待机朝向采样间隔应短而平稳：%d ms", cfg.cursorFacingIntervalMS)
	}
	if math.Abs(cfg.keyEchoChance-0.15) > 1e-9 || cfg.keyEchoDisplayMS != 2000 || cfg.keyEchoCooldownMS != 2000 {
		t.Errorf("按键展示默认应为 15%% / 展示 2s / 每 2s 最多一次，实际 chance=%.3f display=%d cooldown=%d",
			cfg.keyEchoChance, cfg.keyEchoDisplayMS, cfg.keyEchoCooldownMS)
	}
	if cfg.idleActivityDurationMinMS >= cfg.idleActivityIntervalMinMS {
		t.Errorf("待机小动作展示时长应远短于掷点间隔：duration=%d interval=%d",
			cfg.idleActivityDurationMinMS, cfg.idleActivityIntervalMinMS)
	}
	if cfg.idleActivityDurationMaxMS > 5000 {
		t.Errorf("待机小动作只应短暂停留，实际上限 %d ms", cfg.idleActivityDurationMaxMS)
	}
}

// ==== 待机按键展示：概率、时长与冷却 ====

func TestKeyEchoChanceOnlyInIdle(t *testing.T) {
	base := quietConfig()
	base.keyEchoChance = 0.15
	base.keyEchoDisplayMS = 2000
	base.keyEchoCooldownMS = 2000

	// 低于 15% 命中：进入按键展示并返回本次按键。
	hitBrain, in := newTestBrain(base, 100, 100, fixedRNG{0.1499})
	in.nowMS = 1000
	ev, ok := hitBrain.OnKeyDown(1000, 0x43, 1)
	if !ok || hitBrain.Mode() != modeKeyEcho || ev.vk != 0x43 || ev.modifiers != 1 {
		t.Fatalf("15%% 命中边界内应进入按键展示，实际 ok=%v mode=%s ev=%+v", ok, hitBrain.Mode(), ev)
	}
	if hitBrain.ModeUntilMS() != 3000 {
		t.Fatalf("默认应展示 2 秒，实际 until=%d", hitBrain.ModeUntilMS())
	}
	if _, ok := hitBrain.OnKeyDown(1500, 0x44, 0); ok {
		t.Errorf("非待机（按键展示中）不应再次触发")
	}

	// 恰好 15% 不命中：保持待机。
	missBrain, _ := newTestBrain(base, 100, 100, fixedRNG{0.15})
	if _, ok := missBrain.OnKeyDown(1000, 0x41, 0); ok || missBrain.Mode() != modeIdle {
		t.Fatalf("边界 0.15 不应命中，实际 mode=%s", missBrain.Mode())
	}

	// 概率为 0：关闭功能，任何按键都不触发。
	offCfg := quietConfig()
	offBrain, _ := newTestBrain(offCfg, 100, 100, fixedRNG{0.0})
	if _, ok := offBrain.OnKeyDown(1000, 0x41, 0); ok || offBrain.Mode() != modeIdle {
		t.Fatalf("概率为 0 时应保持待机，实际 mode=%s", offBrain.Mode())
	}

	// 非待机状态（拖拽中）不触发。
	trailCfg := base
	trailBrain, trailIn := newTestBrain(trailCfg, 100, 100, fixedRNG{0.0})
	trailIn.nowMS = 500
	trailIn.dragging = true
	trailBrain.Tick(trailIn)
	if trailBrain.Mode() != modeDragging {
		t.Fatalf("应处于拖拽状态，实际 %s", trailBrain.Mode())
	}
	if _, ok := trailBrain.OnKeyDown(600, 0x41, 0); ok {
		t.Errorf("拖拽中不应触发待机按键展示")
	}
}

func TestKeyEchoCooldownAtMostOncePerTwoSeconds(t *testing.T) {
	cfg := quietConfig()
	cfg.keyEchoChance = 1.0
	cfg.keyEchoDisplayMS = 300
	cfg.keyEchoCooldownMS = 2000
	brain, in := newTestBrain(cfg, 100, 100, fixedRNG{0.0})

	if _, ok := brain.OnKeyDown(1000, 0x41, 0); !ok {
		t.Fatalf("首次按键应命中")
	}
	if brain.Mode() != modeKeyEcho || brain.ModeUntilMS() != 1300 {
		t.Fatalf("首次命中应展示 300ms，实际 mode=%s until=%d", brain.Mode(), brain.ModeUntilMS())
	}
	// 展示结束回到待机，但 2 秒冷却尚未结束。
	in.nowMS = 1300
	events := brain.Tick(in)
	if brain.Mode() != modeIdle || countBrainEvents(events, eventKeyEchoFinished) != 1 {
		t.Fatalf("展示结束后应回待机并发出结束事件，实际 mode=%s", brain.Mode())
	}
	if _, ok := brain.OnKeyDown(2000, 0x42, 0); ok {
		t.Errorf("距上次触发不足 2 秒不应再次触发")
	}
	// 到达 2 秒间隔后可再次触发。
	if _, ok := brain.OnKeyDown(3000, 0x42, 0); !ok {
		t.Fatalf("满 2 秒后应允许再次触发")
	}
	if brain.Mode() != modeKeyEcho || brain.ModeUntilMS() != 3300 {
		t.Fatalf("第二次命中应重新展示 300ms，实际 mode=%s until=%d", brain.Mode(), brain.ModeUntilMS())
	}

	// 默认展示时长 2 秒时，在 2 秒边界回到待机并立即可再次触发（满足每 2 秒最多一次）。
	defCfg := quietConfig()
	defCfg.keyEchoChance = 1.0
	defCfg.keyEchoDisplayMS = 2000
	defCfg.keyEchoCooldownMS = 2000
	defBrain, defIn := newTestBrain(defCfg, 100, 100, fixedRNG{0.0})
	if _, ok := defBrain.OnKeyDown(1000, 0x41, 0); !ok {
		t.Fatalf("默认配置首次按键应命中")
	}
	defIn.nowMS = 2999
	defBrain.Tick(defIn)
	if defBrain.Mode() != modeKeyEcho {
		t.Fatalf("未满 2 秒不应恢复待机，实际 %s", defBrain.Mode())
	}
	defIn.nowMS = 3000
	defBrain.Tick(defIn)
	if defBrain.Mode() != modeIdle {
		t.Fatalf("满 2 秒应恢复待机，实际 %s", defBrain.Mode())
	}
	if _, ok := defBrain.OnKeyDown(3000, 0x42, 0); !ok {
		t.Fatalf("每 2 秒一次边界应允许再次触发")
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

func TestClickAlwaysPassesThroughWithRuntimePrompt(t *testing.T) {
	cfg := defaultPetConfig()
	tracker := newClickTracker(cfg, fixedRNG{0.0})

	// 单击触发：每次都透传，内容是月华直接回应用户的运行时上下文，而不是琉璃发言
	outcome := tracker.OnClick(1000)
	if strings.TrimSpace(outcome.Content) == "" {
		t.Fatalf("单击应透传互动提示")
	}
	if strings.Contains(outcome.Content, "琉璃") || strings.Contains(outcome.Content, "[用户:") {
		t.Fatalf("点击互动不应借琉璃名义发送，实际 %q", outcome.Content)
	}
	if !strings.Contains(outcome.Content, "桌面互动") || !strings.Contains(outcome.Content, "月华自己的口吻") {
		t.Fatalf("互动提示应是月华与用户的运行时上下文，实际 %q", outcome.Content)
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
		if action.moodGain < 1 || action.moodGain > 5 {
			t.Errorf("互动动作 %q 的心情增量应在 1-5 区间，实际 %d", action.label, action.moodGain)
		}
	}
	if outcome.MoodGain != outcome.Action.moodGain || outcome.MoodGain < 1 || outcome.MoodGain > 5 {
		t.Errorf("点击结果应携带 1-5 的动作心情增量，实际 %d", outcome.MoodGain)
	}
	// 随机抽样应覆盖不同亲近动作与 1-5 区间的全部额度。
	seenGain := map[int]bool{}
	seenLabel := map[string]bool{}
	sampleCfg := defaultPetConfig()
	sampleCfg.seed = 20270101
	sampleTracker := newClickTracker(sampleCfg, nil)
	for i := 0; i < 240; i++ {
		sample := sampleTracker.OnClick(int64(1000 + i*5000))
		if sample.MoodGain < 1 || sample.MoodGain > 5 {
			t.Fatalf("随机点击心情增量越界: %d", sample.MoodGain)
		}
		seenGain[sample.MoodGain] = true
		seenLabel[sample.displayLabel()] = true
	}
	for gain := 1; gain <= 5; gain++ {
		if !seenGain[gain] {
			t.Errorf("随机抽样未覆盖心情增量 +%d", gain)
		}
	}
	if len(seenLabel) < 4 {
		t.Errorf("随机抽样应覆盖多种触摸事件类型，实际只有 %d 种", len(seenLabel))
	}
	if got := touchFeedbackLabel("摸摸头", 3); got != "摸摸头 · 心情+3" {
		t.Errorf("触摸数值反馈文案错误: %q", got)
	}
	if got := touchFeedbackLabel("抱一下", 0); got != "抱一下 · 心情已满" {
		t.Errorf("心情已满反馈文案错误: %q", got)
	}
	if got := touchFeedbackLabel("", 2); got != "拍拍 · 心情+2" {
		t.Errorf("空动作名反馈文案错误: %q", got)
	}

	// 连续点击同样 100% 透传，仅动作措辞改为连续版本
	second := tracker.OnClick(1200)
	if strings.TrimSpace(second.Content) == "" || second.Streak != 2 || second.IntervalMS != 200 {
		t.Fatalf("连续点击应继续透传并累计次数: %+v", second)
	}
	if strings.Contains(second.Content, "琉璃") || strings.Contains(second.Content, "[用户:") {
		t.Errorf("连续互动也不应借琉璃名义发送，实际 %q", second.Content)
	}
	if strings.Contains(second.Content, "毫秒") || strings.Contains(second.Content, "下啦") || strings.Contains(second.Content, "@月华") {
		t.Errorf("连续互动文案应自然拟人，不出现毫秒或计数汇报: %q", second.Content)
	}
	if !strings.Contains(second.Content, "又摸了摸月华的头") {
		t.Errorf("连续互动应使用对应的连续动作描述，实际 %q", second.Content)
	}

	// 超出连续点击窗口后重新计数，仍照常透传
	fourth := tracker.OnClick(1200 + cfg.clickStreakWindowMS + 1)
	if strings.TrimSpace(fourth.Content) == "" || fourth.Streak != 1 {
		t.Fatalf("超窗后应重新计数并照常透传: %+v", fourth)
	}
}

// ==== 展示层优先级与过期 ====

func TestDisplayLayerPriorityAndExpiry(t *testing.T) {
	display := newDisplayController()
	display.Set(displayLayer{Kind: displayLayerAgent, Priority: displayPriorityAgent, Frame: "agent", Label: "思考中", UntilMS: 1000})
	display.Set(displayLayer{Kind: displayLayerReminder, Priority: displayPriorityReminder, Frame: "reminder", Label: "时间提醒", UntilMS: 900})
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
	cfg := defaultPetConfig()

	// 用户不在电脑前：不触发，也不占用槽位
	scheduler := newReminderScheduler(cfg)
	lunch := time.Date(2026, 12, 19, 12, 30, 0, 0, loc)
	if prompt := scheduler.Tick(lunch, 10*time.Minute, false); prompt != nil {
		t.Fatalf("用户离开电脑超过阈值时不应触发提醒")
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
	if prompt.Kind != reminderLunch || prompt.SlotID != "lunch" {
		t.Errorf("提醒类别错误: %+v", prompt)
	}
	if !strings.Contains(prompt.AgentPrompt, "时间提醒") || !strings.Contains(prompt.AgentPrompt, "午餐时间") || !strings.Contains(prompt.AgentPrompt, "还在电脑前") || !strings.Contains(prompt.AgentPrompt, "月华自己的口吻") {
		t.Errorf("提醒应是交给月华的运行时上下文并提示其直接对用户开口: %q", prompt.AgentPrompt)
	}
	if strings.Contains(prompt.AgentPrompt, "琉璃") || strings.Contains(prompt.AgentPrompt, "[用户:") {
		t.Errorf("提醒不应借琉璃名义发送，也不应伪装成用户消息: %q", prompt.AgentPrompt)
	}
	// 同一槽位当天只触发一次
	if again := scheduler.Tick(lunch.Add(2*time.Minute), 5*time.Second, false); again != nil {
		t.Errorf("同一餐点槽位当天不应重复触发")
	}

	// 深夜跨零点归属同一天：23:30 触发后，次日 00:30 不再重复
	night := newReminderScheduler(cfg)
	late := time.Date(2026, 12, 19, 23, 30, 0, 0, loc)
	first := night.Tick(late, 5*time.Second, false)
	if first == nil || first.Kind != reminderLateNight {
		t.Fatalf("23:30 应触发深夜提醒，实际 %+v", first)
	}
	if second := night.Tick(time.Date(2026, 12, 20, 0, 30, 0, 0, loc), 5*time.Second, false); second != nil {
		t.Errorf("跨零点后同一晚深夜提醒不应重复触发")
	}
	// 次日早餐可以正常再次触发（不会因前一晚的已触发记录被挡住）
	if nextDay := night.Tick(time.Date(2026, 12, 20, 6, 30, 0, 0, loc), 5*time.Second, false); nextDay == nil || nextDay.Kind != reminderBreakfast {
		t.Errorf("次日早餐应正常触发，实际 %+v", nextDay)
	}
}

func TestClipFrameIndex(t *testing.T) {
	clip := atlasClip{File: "a.webp", FrameMs: 100, Loop: true}
	cases := []struct {
		ms   int64
		want int
	}{
		{-5, 0}, {0, 0}, {99, 0}, {100, 1}, {250, 2}, {299, 2}, {300, 0}, {399, 0},
	}
	for _, c := range cases {
		if got := clipFrameIndex(clip, 3, c.ms); got != c.want {
			t.Fatalf("clipFrameIndex(%d) = %d, want %d", c.ms, got, c.want)
		}
	}
	once := atlasClip{File: "a.webp", FrameMs: 100, Loop: false}
	if got := clipFrameIndex(once, 2, 9999); got != 1 {
		t.Fatalf("non-loop should hold last frame, got %d", got)
	}
	if got := clipFrameIndex(atlasClip{File: "z.webp"}, 1, 0); got != 0 {
		t.Fatalf("default frameMs failed, got %d", got)
	}
	if got := clipFrameIndex(atlasClip{}, 0, 0); got != -1 {
		t.Fatalf("empty clip should return -1, got %d", got)
	}
	if got := walkFrameIndex(0, 42, 42, 34); got != 1 {
		t.Fatalf("walkFrameIndex dir override = %d, want 1", got)
	}
}

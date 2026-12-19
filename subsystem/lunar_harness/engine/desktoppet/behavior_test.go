package desktoppet

import (
	"io/fs"
	"math"
	"testing"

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

func TestKeycapOverlayLifecycle(t *testing.T) {
	overlay := newKeycapOverlay()
	frame := &keycapFrame{width: 1, height: 1, pixels: []byte{0, 0, 0, 255}}
	overlay.push(frame, 0x41, 0, 0)
	if len(overlay.items) != 1 || !overlay.visible() {
		t.Fatalf("push 后应有 1 张键帽")
	}
	if overlay.update(100) {
		t.Errorf("未淡出时不应要求重绘")
	}
	// 同一按键刷新而不是新增
	overlay.push(frame, 0x41, 0, 200)
	if len(overlay.items) != 1 {
		t.Errorf("同键应去重刷新，实际 %d 项", len(overlay.items))
	}
	// 超过上限 3 张时丢弃最旧
	overlay.push(frame, 0x42, 0, 220)
	overlay.push(frame, 0x43, 0, 240)
	overlay.push(frame, 0x44, 0, 260)
	if len(overlay.items) != keycapMaxVisible {
		t.Fatalf("最多显示 %d 张，实际 %d", keycapMaxVisible, len(overlay.items))
	}
	for _, item := range overlay.items {
		if item.vk == 0x41 {
			t.Errorf("最旧键帽未被淘汰")
		}
	}
	// 末尾 220ms 进入淡出并报告重绘
	if !overlay.update(200 + keycapDisplayMS - 100) {
		t.Errorf("淡出阶段应报告需要重绘")
	}
	if !overlay.update(200 + keycapDisplayMS) {
		t.Errorf("过期清理应报告需要重绘")
	}
	if !overlay.update(4000) {
		t.Errorf("全部过期清理应报告需要重绘")
	}
	if overlay.visible() {
		t.Errorf("过期后不应仍有键帽")
	}
	overlay.push(frame, 0x45, 0, 5000)
	overlay.clear()
	if overlay.visible() {
		t.Errorf("clear 后不应仍有键帽")
	}
}

func behaviorTestInput(nowMS int64, petX, petY, petSize int, cursorX, cursorY float64, day int32) petBehaviorInput {
	return petBehaviorInput{
		nowMS:       nowMS,
		workArea:    petWorkArea{left: 0, top: 0, right: 2400, bottom: 1400},
		pet:         petRect{x: float64(petX), y: float64(petY), w: float64(petSize), h: float64(petSize)},
		cursor:      petPoint{x: cursorX, y: cursorY},
		cursorValid: true,
		dayIndex:    day,
	}
}

func countBehaviorEvents(events []petBehaviorEvent, eventType petBehaviorEventType) int {
	count := 0
	for _, event := range events {
		if event.eventType == eventType {
			count++
		}
	}
	return count
}

func TestMouseFollowEndsWhenCaught(t *testing.T) {
	cfg := defaultPetBehaviorConfig()
	cfg.mouseFollowMinMS = 8000
	cfg.mouseFollowMaxMS = 8000
	cfg.followStopMinPX = 60
	cfg.followStopMaxPX = 60
	cfg.followSpeedPx = 600
	cfg.petMarginPX = 0
	cfg.seed = 7
	ctrl := newPetBehaviorController(cfg)

	input := behaviorTestInput(0, 100, 100, 100, 1000, 500, 1)
	ctrl.startMouseFollow(&input, 0)
	events := ctrl.TakeEvents()
	if countBehaviorEvents(events, eventMouseFollowStarted) != 1 {
		t.Fatalf("应产生开始追逐事件")
	}
	startX, startY := input.pet.x, input.pet.y
	finishedAt := int64(-1)
	for now := int64(16); now <= 8000; now += 16 {
		input.nowMS = now
		input.pet.x = ctrl.status.followDesired.x
		input.pet.y = ctrl.status.followDesired.y
		ctrl.Tick(input)
		if ctrl.status.active != behaviorMouseFollow {
			finishedAt = now
			break
		}
	}
	if finishedAt < 0 {
		t.Fatalf("追到光标后应结束追逐，实际仍在追逐")
	}
	if finishedAt >= 8000 {
		t.Errorf("应在超时前因追到而结束，实际 %dms", finishedAt)
	}
	if ctrl.status.active != behaviorIdle {
		t.Errorf("结束后状态应为 idle，实际 %v", ctrl.status.active)
	}
	if input.pet.x == startX && input.pet.y == startY {
		t.Errorf("追逐过程桌宠位置未变化")
	}
	if countBehaviorEvents(ctrl.TakeEvents(), eventMouseFollowFinished) != 1 {
		t.Errorf("应产生一次结束追逐事件")
	}
	finalCenterX := input.pet.x + input.pet.w/2
	finalCenterY := input.pet.y + input.pet.h/2
	if dist := math.Hypot(finalCenterX-1000, finalCenterY-500); dist > 80 {
		t.Errorf("结束时桌宠应已接近光标，实际距离 %.1f", dist)
	}
}

func TestMouseFollowEndsOnTimeout(t *testing.T) {
	cfg := defaultPetBehaviorConfig()
	cfg.mouseFollowMinMS = 300
	cfg.mouseFollowMaxMS = 300
	cfg.followStopMinPX = 60
	cfg.followStopMaxPX = 60
	cfg.followSpeedPx = 10
	cfg.petMarginPX = 0
	ctrl := newPetBehaviorController(cfg)
	input := behaviorTestInput(0, 0, 0, 100, 2000, 1200, 1)
	ctrl.startMouseFollow(&input, 0)
	ctrl.TakeEvents()
	finishedAt := int64(-1)
	for now := int64(20); now <= 1000; now += 20 {
		input.nowMS = now
		input.pet.x = ctrl.status.followDesired.x
		input.pet.y = ctrl.status.followDesired.y
		ctrl.Tick(input)
		if ctrl.status.active != behaviorMouseFollow {
			finishedAt = now
			break
		}
	}
	if finishedAt != 300 {
		t.Errorf("追踪时长超时应于 300ms 结束，实际 %dms", finishedAt)
	}
	if countBehaviorEvents(ctrl.TakeEvents(), eventMouseFollowFinished) != 1 {
		t.Errorf("超时也应产生一次结束事件")
	}
}

func TestMouseFollowInterruptedByUserOrDisabled(t *testing.T) {
	cfg := defaultPetBehaviorConfig()
	cfg.mouseFollowMinMS = 5000
	cfg.mouseFollowMaxMS = 5000
	ctrl := newPetBehaviorController(cfg)
	input := behaviorTestInput(0, 0, 0, 100, 800, 600, 1)
	ctrl.startMouseFollow(&input, 0)
	ctrl.TakeEvents()
	input.nowMS = 50
	input.userInterrupt = true
	ctrl.Tick(input)
	if ctrl.status.active != behaviorIdle {
		t.Errorf("用户交互应立即结束追逐")
	}
	if countBehaviorEvents(ctrl.TakeEvents(), eventMouseFollowFinished) != 1 {
		t.Errorf("打断应产生结束事件")
	}
}

func TestKeycapEchoWindowRollThrottleAndDailyCap(t *testing.T) {
	cfg := defaultPetBehaviorConfig()
	cfg.mouseFollowPerMinute = 0
	cfg.keycapEchoPerMinute = 60000 // 每次 roll 必中
	cfg.rollIntervalMS = 1000
	cfg.keycapWindowMinMS = 300
	cfg.keycapWindowMaxMS = 300
	cfg.keycapCooldownMinMS = 0
	cfg.keycapCooldownMaxMS = 0
	cfg.keycapDailyCap = 2
	ctrl := newPetBehaviorController(cfg)

	opened := 0
	closed := 0
	var activeStart int64 = -1
	input := behaviorTestInput(0, 0, 0, 100, 500, 500, 1)
	for now := int64(0); now <= 8000; now += 100 {
		input.nowMS = now
		ctrl.Tick(input)
		for _, ev := range ctrl.TakeEvents() {
			switch ev.eventType {
			case eventKeycapWindowOpened:
				opened++
				activeStart = now
			case eventKeycapWindowClosed:
				closed++
			}
		}
		if activeStart >= 0 && ctrl.status.active == behaviorKeycapEcho && now == activeStart {
			// 窗口内：首次 keydown 通过，80ms 内节流，超过后可再次通过
			if _, ok := ctrl.OnKeyDown(now, 0x41, 0); !ok {
				t.Errorf("窗口内首次按键应通过")
			}
			if _, ok := ctrl.OnKeyDown(now+50, 0x42, 0); ok {
				t.Errorf("80ms 节流内的按键应被忽略")
			}
			if ev, ok := ctrl.OnKeyDown(now+90, 0x42, 0); !ok || ev.vk != 0x42 {
				t.Errorf("节流结束后的按键应通过")
			}
		}
	}
	if opened != 2 {
		t.Errorf("每日上限 2 次，实际打开 %d 次", opened)
	}
	if closed != 2 {
		t.Errorf("每次窗口都应关闭，实际关闭 %d 次", closed)
	}
	// 窗口结束后按键应被忽略
	if _, ok := ctrl.OnKeyDown(9000, 0x41, 0); ok {
		t.Errorf("窗口外按键不应通过")
	}
	// 跨天后每日上限重置
	input.dayIndex = 2
	input.nowMS = 9000
	ctrl.Tick(input)
	for now := int64(9100); now <= 12000; now += 100 {
		input.nowMS = now
		ctrl.Tick(input)
	}
	for _, ev := range ctrl.TakeEvents() {
		if ev.eventType == eventKeycapWindowOpened {
			opened++
		}
	}
	if opened <= 2 {
		t.Errorf("跨天后应重置按键回显次数上限，实际累计 %d", opened)
	}
}

func TestPetBehaviorCoexistsWithStillAndDisabled(t *testing.T) {
	cfg := defaultPetBehaviorConfig()
	cfg.mouseFollowPerMinute = 60000
	cfg.keycapEchoPerMinute = 0
	cfg.rollIntervalMS = 500
	cfg.mouseFollowMinMS = 1000
	cfg.mouseFollowMaxMS = 1000
	ctrl := newPetBehaviorController(cfg)
	input := behaviorTestInput(0, 0, 0, 100, 400, 300, 1)
	input.disabled = true
	for now := int64(0); now <= 2000; now += 500 {
		input.nowMS = now
		ctrl.Tick(input)
	}
	if ctrl.status.active != behaviorIdle {
		t.Errorf("禁用期间不应触发随机行为")
	}
	input.disabled = false
	input.stillPhase = true
	for now := int64(2500); now <= 4500; now += 500 {
		input.nowMS = now
		ctrl.Tick(input)
	}
	if ctrl.status.active != behaviorIdle {
		t.Errorf("静置阶段不应触发追逐或按键回显")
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
	if keycapThumbForPet(96) != 56 {
		t.Errorf("小尺寸键帽应取下限 56，实际 %d", keycapThumbForPet(96))
	}
	if keycapThumbForPet(400) != 128 {
		t.Errorf("大尺寸键帽应取上限 128，实际 %d", keycapThumbForPet(400))
	}
	if thumb := keycapThumbForPet(168); thumb < 56 || thumb > 128 {
		t.Errorf("默认尺寸键帽缩略尺寸越界: %d", thumb)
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

package desktoppet

// brain_tick.go 大脑主循环、待机朝向、按键展示触发与待机移动判定。

import "LunarSubsystem/LunarHarness/engine/petstate"

// ==== 主循环 ====

// Tick 推进一拍行为。
func (b *petBrain) Tick(in petBrainInput) []petBrainEvent {
	b.events = nil
	nowMS := in.nowMS

	if b.sm.mode == modeNone {
		b.pos = petPoint{x: in.pet.x, y: in.pet.y}
		b.lastTickMS = nowMS
		// 初始直接进入固定停留（不经过事件迁移表之外的路径）。
		b.sm.mode = modeIdle
		b.emit(petBrainEvent{Type: eventModeChanged, AtMS: nowMS, ToMode: modeIdle, Mode: modeIdle})
		b.onEnterMode(modeIdle, nowMS)
		return b.TakeEvents()
	}

	dt := nowMS - b.lastTickMS
	if dt < 0 {
		dt = 0
	}
	b.dtMS = dt
	b.lastTickMS = nowMS

	if !b.sm.mode.isMovingMode() {
		// 非大脑推进移动的状态下，位置以窗口实际位置为准（拖拽 / 置中等）。
		if b.sm.mode != modeDragging {
			b.pos = petPoint{x: in.pet.x, y: in.pet.y}
		}
	}

	// 1) 拖拽拥有最高优先级：任何状态都可以被拖拽打断。
	if in.dragging {
		if b.sm.mode != modeDragging {
			b.pos = petPoint{x: in.pet.x, y: in.pet.y}
			b.enter(modeDragging, nowMS, 0)
		}
		b.pos = petPoint{x: in.pet.x, y: in.pet.y}
		return b.TakeEvents()
	}
	if b.sm.mode == modeDragging {
		b.pos = petPoint{x: in.pet.x, y: in.pet.y}
		b.enter(modeIdle, nowMS, 0)
	}

	// 2) 全局禁用 / 用户交互打断。
	if in.disabled {
		if b.sm.mode != modeIdle {
			b.enter(modeIdle, nowMS, 0)
		}
		return b.TakeEvents()
	}
	if in.userInterrupt {
		switch b.sm.mode {
		case modeKeyEcho, modeFreeMove, modeMouseFollow, modeShopSeek:
			b.pos = petPoint{x: in.pet.x, y: in.pet.y}
			b.enter(modeIdle, nowMS, 0)
		}
	}

	// 3) 外部状态展示（智能体状态 / 提醒 / 截图 / 语音）独占并取消其余行为。
	if in.externalDisplayActive {
		if b.sm.mode != modeStateDisplay {
			b.pos = petPoint{x: in.pet.x, y: in.pet.y}
			b.enter(modeStateDisplay, nowMS, 0)
		}
		return b.TakeEvents()
	}
	if b.sm.mode == modeStateDisplay {
		b.enter(modeIdle, nowMS, 0)
		return b.TakeEvents()
	}

	// 4) 各状态推进。
	switch b.sm.mode {
	case modeIdle:
		b.tickCursorFacing(&in)
		b.tickIdle(&in)
	case modeKeyEcho:
		if nowMS >= b.sm.untilMS {
			b.enter(modeIdle, nowMS, 0)
		}
	case modeFreeMove:
		b.tickLinearMove(&in)
	case modeShopSeek:
		b.tickLinearMove(&in)
	case modeMouseFollow:
		b.tickMouseFollow(&in)
	}
	return b.TakeEvents()
}

// ==== 固定停留：移动判定 ====

func (b *petBrain) tickIdle(in *petBrainInput) {
	// 已有买好的食物且肚子饿了：不等待下一次移动掷点，直接去小卖铺吃。
	if in.shopValid && in.hasInventory && in.satiety < petstate.HungryThreshold {
		b.startShopSeek(in, shopPurposeEatStock)
		return
	}
	if in.nowMS >= b.nextMoveAtMS {
		b.beginMove(in)
	}
}

// ==== 待机朝向：跟随鼠标相对位置 ====

// tickCursorFacing 在待机时按短间隔采样鼠标位置，更新正面 / 左前 / 右前朝向。
func (b *petBrain) tickCursorFacing(in *petBrainInput) {
	if !in.cursorValid {
		return
	}
	if b.nextFacingCheckMS > 0 && in.nowMS < b.nextFacingCheckMS {
		return
	}
	interval := b.cfg.cursorFacingIntervalMS
	if interval <= 0 {
		interval = 120
	}
	b.nextFacingCheckMS = in.nowMS + interval
	view := cursorFacingView(in.cursor, in.pet)
	if view == b.viewIdx {
		return
	}
	b.viewIdx = view
	b.emit(petBrainEvent{Type: eventIdleViewChanged, AtMS: in.nowMS, View: view})
}

// OnKeyDown 在待机朝向状态下处理一次用户按键：
// 满足节流与 2 秒冷却后按 keyEchoChance 概率命中，展示该按键 keyEchoDisplayMS。
func (b *petBrain) OnKeyDown(nowMS int64, vk, modifiers uint32) (petKeycapEvent, bool) {
	if b.sm.mode != modeIdle || b.cfg.keyEchoChance <= 0 {
		return petKeycapEvent{}, false
	}
	if b.lastKeyMS >= 0 && nowMS-b.lastKeyMS < keycapKeyThrottleMS {
		return petKeycapEvent{}, false
	}
	if nowMS < b.nextKeyAllowedMS {
		return petKeycapEvent{}, false
	}
	b.lastKeyMS = nowMS
	if b.rng.Float64() >= b.cfg.keyEchoChance {
		return petKeycapEvent{}, false
	}
	untilMS := nowMS + b.cfg.keyEchoDisplayMS
	if !b.enter(modeKeyEcho, nowMS, untilMS) {
		return petKeycapEvent{}, false
	}
	b.nextKeyAllowedMS = nowMS + b.cfg.keyEchoCooldownMS
	if b.nextKeyAllowedMS < untilMS {
		b.nextKeyAllowedMS = untilMS
	}
	b.keycapSequence++
	return petKeycapEvent{
		vk:        vk,
		modifiers: modifiers,
		sequence:  b.keycapSequence,
		atMS:      nowMS,
	}, true
}

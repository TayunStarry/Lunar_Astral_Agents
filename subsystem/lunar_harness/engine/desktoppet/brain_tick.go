package desktoppet

// brain_tick.go 大脑主循环、固定停留概率、环视与按键回显。

// ==== 主循环 ====

// Tick 推进一拍行为。
func (b *petBrain) Tick(in petBrainInput) []petBrainEvent {
	b.events = nil
	nowMS := in.nowMS

	if b.sm.mode == modeNone {
		b.pos = petPoint{x: in.pet.x, y: in.pet.y}
		b.lastTickMS = nowMS
		b.lastRollMS = nowMS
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

	if in.dayIndex != 0 && (!b.hasDay || in.dayIndex != b.dayIndex) {
		b.dayIndex = in.dayIndex
		b.hasDay = true
		b.keycapCountToday = 0
	}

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
		case modeLookAround, modeKeyEcho, modeFreeMove, modeMouseFollow, modeItemSeek:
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
		if b.selfFeedbackUntilMS > 0 && nowMS < b.selfFeedbackUntilMS {
			return b.TakeEvents()
		}
		b.enter(modeIdle, nowMS, 0)
		return b.TakeEvents()
	}

	// 4) 各状态推进。
	switch b.sm.mode {
	case modeIdle:
		b.tickIdle(&in)
	case modeLookAround:
		b.tickLookAround(&in)
	case modeKeyEcho:
		if nowMS >= b.sm.untilMS {
			b.enter(modeIdle, nowMS, 0)
		}
	case modeFreeMove:
		b.tickLinearMove(&in, false)
	case modeItemSeek:
		b.tickLinearMove(&in, true)
	case modeMouseFollow:
		b.tickMouseFollow(&in)
	}
	return b.TakeEvents()
}

// ==== 固定停留：独立概率 ====

func (b *petBrain) rollHits(perMinute float64) bool {
	if perMinute <= 0 {
		return false
	}
	p := perMinute * float64(b.cfg.rollIntervalMS) / 60000.0
	return b.rng.Float64() < p
}

func (b *petBrain) lookAroundEligible(nowMS int64) bool {
	return nowMS >= b.nextLookAllowedMS
}

func (b *petBrain) keyEchoEligible(nowMS int64) bool {
	// 每日上限为 0 表示不限制次数；频率由触发概率、冷却与窗口时长控制。
	if b.cfg.keyEchoDailyCap > 0 && b.keycapCountToday >= b.cfg.keyEchoDailyCap {
		return false
	}
	return nowMS >= b.nextKeyAllowedMS
}

func (b *petBrain) tickIdle(in *petBrainInput) {
	if in.nowMS >= b.nextMoveAtMS {
		b.pendingLook = false
		b.beginMove(in)
		return
	}
	// 上一拍因与按键展示撞车而顺延的环视。
	if b.pendingLook {
		b.pendingLook = false
		if b.lookAroundEligible(in.nowMS) && b.enter(modeLookAround, in.nowMS, in.nowMS+uniformMS(b.rng, b.cfg.lookAroundMinMS, b.cfg.lookAroundMaxMS)) {
			return
		}
	}
	if b.lastRollMS+b.cfg.rollIntervalMS > in.nowMS {
		return
	}
	// 每个掷点周期只判定一次；系统休眠 / 卡顿后不补掷堆积的周期，避免恢复瞬间连续触发。
	if in.nowMS-b.lastRollMS > 2*b.cfg.rollIntervalMS {
		b.lastRollMS = in.nowMS
	} else {
		b.lastRollMS += b.cfg.rollIntervalMS
	}
	// 两个行为各自独立掷点（两次独立随机数）。
	rollLook := b.rollHits(b.cfg.lookAroundPerMinute)
	rollKey := b.rollHits(b.cfg.keyEchoPerMinute)
	lookReady := rollLook && b.lookAroundEligible(in.nowMS)
	keyReady := rollKey && b.keyEchoEligible(in.nowMS)
	// 状态互斥：同一拍两者同时命中时优先更稀有的按键展示，环视顺延到按键展示结束后的下一拍。
	if keyReady {
		if lookReady {
			b.pendingLook = true
		}
		b.enter(modeKeyEcho, in.nowMS, in.nowMS+uniformMS(b.rng, b.cfg.keyEchoWindowMinMS, b.cfg.keyEchoWindowMaxMS))
		return
	}
	if lookReady {
		b.enter(modeLookAround, in.nowMS, in.nowMS+uniformMS(b.rng, b.cfg.lookAroundMinMS, b.cfg.lookAroundMaxMS))
	}
}

// ==== 随机朝向（环视周围） ====

func (b *petBrain) tickLookAround(in *petBrainInput) {
	if in.nowMS >= b.sm.untilMS {
		b.enter(modeIdle, in.nowMS, 0)
		return
	}
	for b.lookNextStepMS > 0 && b.lookNextStepMS <= in.nowMS && b.lookNextStepMS < b.sm.untilMS {
		b.lookNextStepMS += b.cfg.lookAroundStepMS
		b.viewIdx = b.pickIdleViewExcluding(b.viewIdx)
		b.emit(petBrainEvent{Type: eventIdleViewChanged, AtMS: in.nowMS, View: b.viewIdx})
	}
}

// OnKeyDown 仅在按键展示窗口内接受 keydown（80ms 节流，不缓存文本）。
func (b *petBrain) OnKeyDown(nowMS int64, vk, modifiers uint32) (petKeycapEvent, bool) {
	if b.sm.mode != modeKeyEcho || nowMS >= b.sm.untilMS {
		return petKeycapEvent{}, false
	}
	if b.lastKeyMS >= 0 && nowMS-b.lastKeyMS < keycapKeyThrottleMS {
		return petKeycapEvent{}, false
	}
	b.lastKeyMS = nowMS
	b.keycapSequence++
	return petKeycapEvent{
		vk:        vk,
		modifiers: modifiers,
		sequence:  b.keycapSequence,
		atMS:      nowMS,
	}, true
}

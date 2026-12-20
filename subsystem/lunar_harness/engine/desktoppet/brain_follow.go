package desktoppet

// brain_follow.go 鼠标追踪与物品投喂互动。

import (
	"math"
)

// ==== 鼠标追踪 ====

func (b *petBrain) followStopBand(pet petRect) (float64, float64) {
	if b.cfg.followStopMaxPX > 0 {
		return b.cfg.followStopMinPX, b.cfg.followStopMaxPX
	}
	minStop := math.Max(40, pet.w*0.31)
	maxStop := math.Max(minStop+12, pet.w*0.55)
	return minStop, maxStop
}

func (b *petBrain) startMouseFollow(in *petBrainInput) {
	b.followStopMin, b.followStopMax = b.followStopBand(in.pet)
	b.followTarget = b.pos
	b.computeFollowTarget(in)
	dir := directionIndex(b.followTarget.x-b.pos.x, b.followTarget.y-b.pos.y)
	b.moveDir = dir
	until := in.nowMS + uniformMS(b.rng, b.cfg.followMinMS, b.cfg.followMaxMS)
	if !b.enter(modeMouseFollow, in.nowMS, until) {
		return
	}
	frames := walkDirections[dir].frames
	b.emit(petBrainEvent{
		Type:    eventMouseFollowStarted,
		AtMS:    in.nowMS,
		Mode:    modeMouseFollow,
		Target:  b.followTarget,
		Frame:   frames[0],
		FrameMS: chaseFrameMS,
	})
}

// computeFollowTarget 计算追踪目标左上角：宠物中心停在光标外停止带处（工作区内裁剪）。
func (b *petBrain) computeFollowTarget(in *petBrainInput) {
	cx := b.pos.x + in.pet.w/2
	cy := b.pos.y + in.pet.h/2
	dx := cx - in.cursor.x
	dy := cy - in.cursor.y
	distance := math.Hypot(dx, dy)
	if distance < 1e-6 {
		dx = -0.7071067811865476
		dy = -0.7071067811865476
		distance = 1
	}
	minStop, maxStop := b.followStopBand(in.pet)
	stopRadius := distance
	if stopRadius < minStop {
		stopRadius = minStop
	}
	if stopRadius > maxStop {
		stopRadius = maxStop
	}
	ux := dx / distance
	uy := dy / distance
	desired := petPoint{
		x: in.cursor.x + ux*stopRadius - in.pet.w/2,
		y: in.cursor.y + uy*stopRadius - in.pet.h/2,
	}
	b.followTarget = clampTopLeft(desired, in.workArea, b.cfg.petMarginPX, in.pet.w, in.pet.h)
}

func (b *petBrain) tickMouseFollow(in *petBrainInput) {
	if !in.cursorValid || in.nowMS >= b.sm.untilMS {
		b.enter(modeIdle, in.nowMS, 0)
		return
	}
	b.computeFollowTarget(in)
	// 保存当前位置后重新瞄准目标（位置以大脑内部为准，避免外部矩形滞后）。
	dx := b.followTarget.x - b.pos.x
	dy := b.followTarget.y - b.pos.y
	distance := math.Hypot(dx, dy)
	if distance <= 2.0 {
		b.pos = b.followTarget
		b.enter(modeIdle, in.nowMS, 0)
		return
	}
	maxStep := b.cfg.followSpeedPx * float64(b.dtMS) / 1000.0
	if maxStep <= 0 {
		return
	}
	if maxStep >= distance {
		b.pos = b.followTarget
		b.enter(modeIdle, in.nowMS, 0)
		return
	}
	ratio := maxStep / distance
	b.pos = clampTopLeft(petPoint{x: b.pos.x + dx*ratio, y: b.pos.y + dy*ratio},
		in.workArea, b.cfg.petMarginPX, in.pet.w, in.pet.h)
	b.moveDir = directionIndex(dx, dy)
}

// ==== 物品互动 ====

// DeliverGroundItemByUser 用户把食物 / 饮料拖拽到桌宠身上：立即进入状态展示，
// 返回物品供窗口层增加心情值。
func (b *petBrain) DeliverGroundItemByUser(nowMS int64) (groundItem, bool) {
	if b.groundItem == nil {
		return groundItem{}, false
	}
	item := *b.groundItem
	b.groundItem = nil
	b.emit(petBrainEvent{Type: eventItemDelivered, AtMS: nowMS, Item: item})
	if b.sm.mode != modeStateDisplay {
		if b.sm.mode == modeDragging {
			// 极端情况下桌宠正被拖着时投喂：结束拖拽后再展示。
			b.enter(modeIdle, nowMS, 0)
		}
		b.enter(modeStateDisplay, nowMS, 0)
	}
	b.selfFeedbackUntilMS = nowMS + b.cfg.itemEatDisplayMS
	b.sm.untilMS = b.selfFeedbackUntilMS
	b.emit(petBrainEvent{
		Type:       eventDisplayFeedback,
		AtMS:       nowMS,
		Frame:      item.Frame,
		Label:      "吃到" + item.Label,
		DurationMS: b.cfg.itemEatDisplayMS,
		Item:       item,
	})
	return item, true
}

// Interrupt 强制结束当前可打断行为回到固定停留（菜单 / 设置面板 / 截屏等）。
func (b *petBrain) Interrupt(nowMS int64) {
	switch b.sm.mode {
	case modeLookAround, modeKeyEcho, modeFreeMove, modeMouseFollow, modeItemSeek:
		b.enter(modeIdle, nowMS, 0)
	}
}

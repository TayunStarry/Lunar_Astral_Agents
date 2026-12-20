package desktoppet

// brain_move.go 移动触发、线性移动、目标选择与地面物品生成。

import (
	"math"
)

// ==== 移动触发：二选一概率 ====

// beginMove 每次准备执行移动动作时的统一入口。
func (b *petBrain) beginMove(in *petBrainInput) {
	b.pendingLook = false
	// 未投喂的地面物品优先：下一次移动自动追踪该物品位置。
	if b.groundItem != nil {
		target := b.itemSeekTarget(*b.groundItem, in)
		b.startLinearMove(in, modeItemSeek, target, b.cfg.walkSpeedPx, 250)
		return
	}

	// 二选一概率判定：随机可视坐标点 / 鼠标追踪模式。
	roll := b.rng.Float64()
	useFollow := roll >= b.cfg.randomPointChance && in.cursorValid
	if useFollow {
		b.startMouseFollow(in)
	} else {
		target := b.pickRandomTarget(in)
		b.startLinearMove(in, modeFreeMove, target, b.cfg.walkSpeedPx, 300)
	}

	// 每次执行移动动作时，按概率在屏幕随机合理位置生成食物 / 饮料物品。
	if b.groundItem == nil && b.rng.Float64() < b.cfg.itemSpawnChance {
		b.spawnRandomItem(in)
	}
}

// clampTopLeft 把桌宠左上角约束在工作区内。
func clampTopLeft(pos petPoint, area petWorkArea, margin, w, h float64) petPoint {
	minX := area.left + margin
	maxX := area.right - margin - w
	minY := area.top + margin
	maxY := area.bottom - margin - h
	if maxX >= minX {
		if pos.x < minX {
			pos.x = minX
		}
		if pos.x > maxX {
			pos.x = maxX
		}
	} else {
		pos.x = minX
	}
	if maxY >= minY {
		if pos.y < minY {
			pos.y = minY
		}
		if pos.y > maxY {
			pos.y = maxY
		}
	} else {
		pos.y = minY
	}
	return pos
}

// pickRandomTarget 在屏幕可视工作区内随机取一个目标坐标点。
func (b *petBrain) pickRandomTarget(in *petBrainInput) petPoint {
	margin := b.cfg.moveMarginPX
	if margin < b.cfg.petMarginPX {
		margin = b.cfg.petMarginPX
	}
	w, h := in.pet.w, in.pet.h
	minX := in.workArea.left + margin
	maxX := in.workArea.right - margin - w
	if maxX < minX {
		maxX = minX
	}
	minY := in.workArea.top + margin
	maxY := in.workArea.bottom - margin - h
	if maxY < minY {
		maxY = minY
	}
	minDist := b.cfg.minMoveDistanceFactor * math.Max(w, h)
	var fallback petPoint
	found := false
	for attempt := 0; attempt < 8; attempt++ {
		candidate := petPoint{
			x: minX + b.rng.Float64()*(maxX-minX),
			y: minY + b.rng.Float64()*(maxY-minY),
		}
		if !found {
			fallback = candidate
			found = true
		}
		if math.Hypot(candidate.x-b.pos.x, candidate.y-b.pos.y) >= minDist {
			return candidate
		}
	}
	return fallback
}

// directionIndex 根据位移向量选择 8 方向行走帧索引。
func directionIndex(dx, dy float64) int {
	length := math.Hypot(dx, dy)
	if length <= 1e-9 {
		return 0
	}
	best := 0
	bestDot := -2.0
	for i, dir := range walkDirections {
		dot := (dx*dir.dx + dy*dir.dy) / length
		if dot > bestDot {
			bestDot = dot
			best = i
		}
	}
	return best
}

// startLinearMove 启动匀速直线移动（自由移动或追踪物品）。
func (b *petBrain) startLinearMove(in *petBrainInput, mode petMode, target petPoint, speedPx float64, minDurationMS int64) {
	from := b.pos
	dist := math.Hypot(target.x-from.x, target.y-from.y)
	duration := int64(dist / speedPx * 1000)
	if duration < minDurationMS {
		duration = minDurationMS
	}
	if dist <= 0.5 {
		duration = 1
	}
	b.moveFrom = from
	b.moveTo = target
	b.moveStartMS = in.nowMS
	b.moveDurationMS = duration
	b.moveDir = directionIndex(target.x-from.x, target.y-from.y)
	if !b.enter(mode, in.nowMS, in.nowMS+duration) {
		return
	}
	frames := walkDirections[b.moveDir].frames
	b.emit(petBrainEvent{
		Type:       eventMoveStarted,
		AtMS:       in.nowMS,
		Mode:       mode,
		FromPoint:  from,
		Target:     target,
		DurationMS: duration,
		Frame:      frames[0],
		FrameMS:    walkFrameMS,
	})
}

func lerpPoint(from, to petPoint, progress float64) petPoint {
	if progress < 0 {
		progress = 0
	}
	if progress > 1 {
		progress = 1
	}
	return petPoint{
		x: from.x + (to.x-from.x)*progress,
		y: from.y + (to.y-from.y)*progress,
	}
}

// tickLinearMove 推进自由移动 / 物品追踪。
func (b *petBrain) tickLinearMove(in *petBrainInput, seekItem bool) {
	if seekItem && b.groundItem == nil {
		// 物品已被用户拖走或投喂，追踪目标消失。
		b.enter(modeIdle, in.nowMS, 0)
		return
	}
	if b.moveDurationMS <= 0 {
		b.enter(modeIdle, in.nowMS, 0)
		return
	}
	elapsed := in.nowMS - b.moveStartMS
	if elapsed >= b.moveDurationMS {
		b.pos = b.moveTo
		if !seekItem {
			b.enter(modeIdle, in.nowMS, 0)
			return
		}
		// 到达物品位置：展示匹配状态图但不增加心情值。
		item := *b.groundItem
		b.groundItem = nil
		b.pos = b.moveTo
		if b.enter(modeStateDisplay, in.nowMS, 0) {
			b.selfFeedbackUntilMS = in.nowMS + b.cfg.itemEatDisplayMS
			b.sm.untilMS = b.selfFeedbackUntilMS
			b.emit(petBrainEvent{Type: eventItemEaten, AtMS: in.nowMS, Mode: modeItemSeek, Item: item})
			b.emit(petBrainEvent{
				Type:       eventDisplayFeedback,
				AtMS:       in.nowMS,
				Frame:      item.Frame,
				Label:      "吃掉" + item.Label,
				DurationMS: b.cfg.itemEatDisplayMS,
				Item:       item,
			})
		}
		return
	}
	progress := float64(elapsed) / float64(b.moveDurationMS)
	b.pos = lerpPoint(b.moveFrom, b.moveTo, progress)
}

// itemSeekTarget 计算追踪物品时的目标左上角（桌宠中心停在物品位置）。
func (b *petBrain) itemSeekTarget(item groundItem, in *petBrainInput) petPoint {
	desired := petPoint{
		x: item.X - in.pet.w/2,
		y: item.Y - in.pet.h/2,
	}
	return clampTopLeft(desired, in.workArea, b.cfg.petMarginPX, in.pet.w, in.pet.h)
}

// spawnRandomItem 在屏幕工作区内的随机合理位置生成一件食物 / 饮料。
// 约束：物品整体留在可视工作区内，并与桌宠当前位置保持最小距离，
// 避免看起来像桌宠在原地「下蛋」或生成到屏幕边缘之外。
func (b *petBrain) spawnRandomItem(in *petBrainInput) {
	spec := pickRandomItem(b.rng)
	if spec.Kind == "" {
		return
	}
	margin := b.cfg.petMarginPX + 4
	itemHalf := in.pet.w * b.cfg.itemSizeFactor * 0.5
	if itemHalf < 20 {
		itemHalf = 20
	}
	minX := in.workArea.left + margin + itemHalf
	maxX := in.workArea.right - margin - itemHalf
	if maxX < minX {
		maxX = minX
	}
	minY := in.workArea.top + margin + itemHalf
	maxY := in.workArea.bottom - margin - itemHalf
	if maxY < minY {
		maxY = minY
	}
	petCX := b.pos.x + in.pet.w/2
	petCY := b.pos.y + in.pet.h/2
	minDist := b.cfg.itemSpawnMinDistanceFactor * math.Max(in.pet.w, in.pet.h)
	var cx, cy float64
	for attempt := 0; attempt < 8; attempt++ {
		cx = minX + b.rng.Float64()*(maxX-minX)
		cy = minY + b.rng.Float64()*(maxY-minY)
		if math.Hypot(cx-petCX, cy-petCY) >= minDist {
			break
		}
	}
	b.nextItemID++
	item := itemFromSpec(b.nextItemID, spec, cx, cy, in.nowMS)
	b.groundItem = &item
	b.emit(petBrainEvent{Type: eventItemSpawned, AtMS: in.nowMS, Item: item})
}

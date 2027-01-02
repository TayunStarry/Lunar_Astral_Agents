package desktoppet

// brain_move.go 移动触发、饥饿自主觅食、线性移动与目标选择。

import (
	"math"

	"LunarSubsystem/LunarHarness/engine/petstate"
)

// ==== 移动触发：饥饿优先 + 二选一概率 ====

// beginMove 每次准备执行移动动作时的统一入口。
func (b *petBrain) beginMove(in *petBrainInput) {
	// 饥饿自主行为优先于随机移动（仅在小卖铺可用时生效）。
	if in.shopValid && in.satiety < petstate.HungryThreshold {
		// 小卖铺里已有买好的食物：不提醒玩家，直接去吃。
		if in.hasInventory {
			b.startShopSeek(in, shopPurposeEatStock)
			return
		}
		// 余额足够时，按设定概率自行去小卖铺购买食物。
		if in.canBuyFood && b.rng.Float64() < b.cfg.selfBuyChance {
			b.startShopSeek(in, shopPurposeSelfBuy)
			return
		}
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
}

// startShopSeek 饿了自己走向小卖铺旁的站位。
func (b *petBrain) startShopSeek(in *petBrainInput, purpose string) {
	desired := petPoint{
		x: in.shop.x - in.pet.w/2,
		y: in.shop.y - in.pet.h/2,
	}
	target := clampTopLeft(desired, in.workArea, b.cfg.petMarginPX, in.pet.w, in.pet.h)
	b.shopPurpose = purpose
	b.startLinearMove(in, modeShopSeek, target, b.cfg.walkSpeedPx, b.cfg.shopSeekMinDurationMS)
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

// startLinearMove 启动匀速直线移动（自由移动或去小卖铺）。
//
// 行走动画加载门控：目标方向的动画帧未就绪时，先暂停移动流程并发出
// eventMoveDirChanged(Pending=true)，等待窗口层异步解码完成（walkReady 置位）
// 后再恢复移动，避免“已经变向但动作帧还没加载出来”的异常。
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
	b.moveDirEnteredMS = in.nowMS
	b.movePaused = false
	if !b.enter(mode, in.nowMS, in.nowMS+duration) {
		return
	}
	pending := false
	if !in.walkDirReady(b.moveDir) {
		b.movePaused = true
		b.pendingDir = b.moveDir
		b.pauseStartMS = in.nowMS
		pending = true
	}
	b.emit(petBrainEvent{
		Type:       eventMoveStarted,
		AtMS:       in.nowMS,
		Mode:       mode,
		FromPoint:  from,
		Target:     target,
		DurationMS: duration,
		Frame:      walkDirections[b.moveDir].file,
		FrameMS:    walkFrameMS,
		Dir:        b.moveDir,
		Pending:    pending,
	})
	if pending {
		b.emit(petBrainEvent{
			Type:    eventMoveDirChanged,
			AtMS:    in.nowMS,
			Mode:    mode,
			Dir:     b.moveDir,
			Pending: true,
		})
	}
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

// setMoveDir 更新当前行走方向；目标方向动画未就绪时暂停并返回 false。
func (b *petBrain) setMoveDir(in *petBrainInput, dir int) bool {
	if dir == b.moveDir {
		return true
	}
	b.moveDir = dir
	b.moveDirEnteredMS = in.nowMS
	if !in.walkDirReady(dir) {
		b.movePaused = true
		b.pendingDir = dir
		b.pauseStartMS = in.nowMS
		b.emit(petBrainEvent{Type: eventMoveDirChanged, AtMS: in.nowMS, Mode: b.sm.mode, Dir: dir, Pending: true})
		return false
	}
	b.emit(petBrainEvent{Type: eventMoveDirChanged, AtMS: in.nowMS, Mode: b.sm.mode, Dir: dir, Pending: false})
	return true
}

// resumeMoveIfReady 目标方向动画加载完成后恢复被暂停的移动，并把暂停时长补回移动时钟。
func (b *petBrain) resumeMoveIfReady(in *petBrainInput) bool {
	if !b.movePaused {
		return true
	}
	if !in.walkDirReady(b.pendingDir) {
		return false
	}
	nowMS := in.nowMS
	pausedMS := nowMS - b.pauseStartMS
	if pausedMS < 0 {
		pausedMS = 0
	}
	b.moveStartMS += pausedMS
	b.sm.untilMS += pausedMS
	b.movePaused = false
	b.moveDir = b.pendingDir
	b.moveDirEnteredMS = nowMS
	b.emit(petBrainEvent{Type: eventMoveDirChanged, AtMS: nowMS, Mode: b.sm.mode, Dir: b.moveDir, Pending: false})
	return true
}

// tickLinearMove 推进自由移动 / 小卖铺觅食（带方向切换加载门控）。
func (b *petBrain) tickLinearMove(in *petBrainInput) {
	if b.sm.mode == modeShopSeek && !in.shopValid {
		// 小摊尚未就绪 / 不可达：取消本次觅食。
		b.enter(modeIdle, in.nowMS, 0)
		return
	}
	if b.moveDurationMS <= 0 {
		b.enter(modeIdle, in.nowMS, 0)
		return
	}
	if !b.resumeMoveIfReady(in) {
		return
	}
	// 方向变化时先切换方向；若目标方向帧未就绪则本拍暂停、不推进位置。
	dx := b.moveTo.x - b.pos.x
	dy := b.moveTo.y - b.pos.y
	if math.Hypot(dx, dy) > 0.5 {
		desired := directionIndex(dx, dy)
		if !b.setMoveDir(in, desired) {
			return
		}
	}
	elapsed := in.nowMS - b.moveStartMS
	if elapsed >= b.moveDurationMS {
		b.pos = b.moveTo
		if b.sm.mode == modeShopSeek {
			purpose := b.shopPurpose
			target := b.moveTo
			b.enter(modeIdle, in.nowMS, 0)
			b.emit(petBrainEvent{
				Type:        eventShopArrived,
				AtMS:        in.nowMS,
				FromMode:    modeShopSeek,
				Mode:        modeShopSeek,
				Target:      target,
				ShopPurpose: purpose,
			})
			return
		}
		b.enter(modeIdle, in.nowMS, 0)
		return
	}
	progress := float64(elapsed) / float64(b.moveDurationMS)
	b.pos = lerpPoint(b.moveFrom, b.moveTo, progress)
}

package desktoppet

// brain_follow.go 鼠标追踪与行为打断。
//
// 回退（方向切换）优化：鼠标追踪过程中方向频繁变化；当目标方向的行走动画
// 尚未解码完成时先暂停推进位置，待帧就绪后再继续，避免动作帧加载异常。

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
	b.moveDirEnteredMS = in.nowMS
	b.movePaused = false
	until := in.nowMS + uniformMS(b.rng, b.cfg.followMinMS, b.cfg.followMaxMS)
	if !b.enter(modeMouseFollow, in.nowMS, until) {
		return
	}
	pending := false
	if !in.walkDirReady(dir) {
		b.movePaused = true
		b.pendingDir = dir
		b.pauseStartMS = in.nowMS
		pending = true
	}
	b.emit(petBrainEvent{
		Type:    eventMouseFollowStarted,
		AtMS:    in.nowMS,
		Mode:    modeMouseFollow,
		Target:  b.followTarget,
		Frame:   walkDirections[dir].file,
		FrameMS: chaseFrameMS,
		Dir:     dir,
		Pending: pending,
	})
	if pending {
		b.emit(petBrainEvent{Type: eventMoveDirChanged, AtMS: in.nowMS, Mode: modeMouseFollow, Dir: dir, Pending: true})
	}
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
	dx := b.followTarget.x - b.pos.x
	dy := b.followTarget.y - b.pos.y
	distance := math.Hypot(dx, dy)
	if distance <= 2.0 {
		b.pos = b.followTarget
		b.enter(modeIdle, in.nowMS, 0)
		return
	}
	if b.movePaused {
		// 等帧期间光标可能移动：把待加载方向更新为最新朝向。
		desired := directionIndex(dx, dy)
		if desired != b.pendingDir {
			b.pendingDir = desired
			b.moveDir = desired
			b.emit(petBrainEvent{Type: eventMoveDirChanged, AtMS: in.nowMS, Mode: modeMouseFollow, Dir: desired, Pending: true})
		}
		if !b.resumeMoveIfReady(in) {
			return
		}
	}
	desired := directionIndex(dx, dy)
	if !b.setMoveDir(in, desired) {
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
}

// Interrupt 强制结束当前可打断行为回到固定停留（菜单 / 设置面板 / 截屏等）。
func (b *petBrain) Interrupt(nowMS int64) {
	switch b.sm.mode {
	case modeKeyEcho, modeFreeMove, modeMouseFollow, modeShopSeek:
		b.enter(modeIdle, nowMS, 0)
	}
}

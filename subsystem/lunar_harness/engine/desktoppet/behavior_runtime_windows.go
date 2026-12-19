//go:build windows

package desktoppet

// behavior_runtime_windows.go 随机行为与桌宠窗口的接线：追逐鼠标驱动、键帽窗口开关、
// 动效触发与动态节拍。

import (
	"math"
	"time"
	"unsafe"

	"LunarSubsystem/LunarHarness/engine/console/logger"
)

// tickBehavior 推进随机行为状态机并同步桌宠位置、贴图与键帽窗口。
func (p *petWindow) tickBehavior(nowMS int64, interrupt bool) {
	if p.behavior == nil {
		return
	}
	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	area := currentWorkArea()
	input := petBehaviorInput{
		nowMS: nowMS,
		workArea: petWorkArea{
			left: float64(area.left), top: float64(area.top),
			right: float64(area.right), bottom: float64(area.bottom),
		},
		pet: petRect{
			x: float64(p.x), y: float64(p.y),
			w: float64(p.size), h: float64(p.size),
		},
		cursor:        petPoint{x: float64(pt.x), y: float64(pt.y)},
		cursorValid:   true,
		stillPhase:    false,
		fullscreen:    false,
		disabled:      false,
		userInterrupt: interrupt,
		dayIndex:      currentDayIndex(),
	}
	p.behavior.Tick(input)
	for _, ev := range p.behavior.TakeEvents() {
		switch ev.eventType {
		case eventMouseFollowStarted:
			p.beginChase()
		case eventMouseFollowFinished:
			// 视觉收尾在下方状态检查中统一处理
		case eventKeycapWindowOpened:
			if err := installKeyboardHook(p.hwnd, wmPetKey); err != nil {
				logger.Warn("DesktopPet", "安装按键回显钩子失败: %v", err)
			}
		case eventKeycapWindowClosed:
			uninstallKeyboardHook()
			p.clearKeycapOverlay()
		}
	}
	status := p.behavior.status
	if status.active == behaviorMouseFollow {
		if !p.chasing {
			p.beginChase()
		}
		p.advanceChase(nowMS)
	} else if p.chasing {
		p.chaseDirIdx = -1
		p.chaseFrameIdx = 0
		p.chaseFrameAt = time.Time{}
		p.chasing = false
		if p.overrideFrame == "" {
			p.setIdleFrame()
		}
	}
}

// beginChase 进入追逐表现：打断待机小动作 / 行走 / 眨眼。
func (p *petWindow) beginChase() {
	p.chasing = true
	p.walking = false
	p.activityUntil = time.Time{}
	p.activityFrame = ""
	p.blinkUntil = time.Time{}
	p.chaseDirIdx = -1
	p.chaseFrameIdx = 0
	p.chaseFrameAt = time.Time{}
}

// advanceChase 朝跟随目标移动一步，并按移动方向切换 8 方向行走帧。
func (p *petWindow) advanceChase(nowMS int64) {
	desired := p.behavior.status.followDesired
	targetX := int(math.Round(desired.x))
	targetY := int(math.Round(desired.y))
	dx := targetX - p.x
	dy := targetY - p.y
	if dx == 0 && dy == 0 {
		return
	}
	length := math.Hypot(float64(dx), float64(dy))
	if length > 0 {
		dirIdx := 0
		bestDot := -2.0
		for i, d := range walkDirections {
			dot := (float64(dx)*d.dx + float64(dy)*d.dy) / length
			if dot > bestDot {
				bestDot = dot
				dirIdx = i
			}
		}
		if dirIdx != p.chaseDirIdx {
			p.chaseDirIdx = dirIdx
			p.chaseFrameIdx = 0
			p.chaseFrameAt = time.Now()
		}
		frames := walkDirections[dirIdx].frames
		if len(frames) > 0 {
			idx := int(nowMS-p.chaseFrameAt.UnixMilli()) / chaseFrameMS
			if idx < 0 {
				idx = 0
			}
			idx %= len(frames)
			p.chaseFrameIdx = idx
			p.setFrame(frames[idx])
		}
	}
	p.moveTo(targetX, targetY)
}

// CancelBehaviorForInterrupt 立即结束当前随机行为（打开面板 / 菜单 / 截屏 / 输入等）。
func (p *petWindow) CancelBehaviorForInterrupt() {
	if p.behavior == nil {
		return
	}
	wasChasing := p.chasing
	p.tickBehavior(nowMillis(), true)
	p.walking = false
	p.activityUntil = time.Time{}
	p.activityFrame = ""
	p.blinkUntil = time.Time{}
	if (wasChasing || p.chasing) && p.overrideFrame == "" {
		p.setIdleFrame()
	}
}

// handlePetEffect 处理窗口消息触发的交互动效。
func (p *petWindow) handlePetEffect(kind petEffectKind) {
	if p.effects == nil {
		return
	}
	p.effects.trigger(kind, nowMillis(), p.size)
}

// triggerEffect 在窗口线程触发交互动效（需在窗口线程调用）。
func (p *petWindow) triggerEffect(kind petEffectKind) {
	if p.effects == nil {
		return
	}
	nowMS := nowMillis()
	p.effects.trigger(kind, nowMS, p.size)
	p.redrawCurrentFrame(nowMS)
}

// ensureTickCadence 在追逐 / 键帽淡出 / 粒子动效期间切到 60fps，其余回落 30fps。
func (p *petWindow) ensureTickCadence(fast bool) {
	want := tickIntervalMS
	if fast {
		want = fastTickMS
	}
	if p.tickIntervalMS == want {
		return
	}
	p.tickIntervalMS = want
	if p.hwnd != 0 {
		procSetTimer.Call(p.hwnd, 1, uintptr(want), 0)
	}
}

// currentWorkArea 获取主屏工作区（避开任务栏）。
func currentWorkArea() winRect {
	var rect winRect
	ret, _, _ := procSystemParametersInfoW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&rect)), 0)
	if ret == 0 || rect.right <= rect.left || rect.bottom <= rect.top {
		rect.left = 0
		rect.top = 0
		rect.right = systemMetric(smCxScreen)
		rect.bottom = systemMetric(smCyScreen)
	}
	return rect
}

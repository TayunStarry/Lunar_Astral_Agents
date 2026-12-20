//go:build windows

package desktoppet

// window_tick_windows.go 窗口节拍、大脑事件应用、帧同步与动效触发。

import (
	"fmt"
	"math"
	"time"
	"unsafe"

	"LunarSubsystem/LunarHarness/engine/logger"
)

// ==== 节拍：外观帧 / 行为事件 / 动效 / 提醒 ====

// onTick 动画节拍：推进行为大脑、展示层、物品窗口、键帽与提醒判定，并同步外观帧。
func (p *petWindow) onTick() {
	now := time.Now()
	nowMS := now.UnixMilli()
	p.lastTick = now
	if p.brain == nil || p.display == nil {
		return
	}
	p.display.ClearExpired(nowMS)

	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	area := currentWorkArea()
	interrupt := p.inputVisible() || p.sizePanelVisible() || voiceRunning()
	input := petBrainInput{
		nowMS: nowMS,
		workArea: petWorkArea{
			left: float64(area.left), top: float64(area.top),
			right: float64(area.right), bottom: float64(area.bottom),
		},
		pet: petRect{
			x: float64(p.x), y: float64(p.y),
			w: float64(p.size), h: float64(p.size),
		},
		cursor:                petPoint{x: float64(pt.x), y: float64(pt.y)},
		cursorValid:           true,
		externalDisplayActive: p.display.Active(nowMS),
		dragging:              p.dragging && p.dragMoved,
		userInterrupt:         interrupt,
		dayIndex:              currentDayIndex(),
	}
	events := p.brain.Tick(input)
	p.applyBrainEvents(nowMS, events)

	// 位置同步：移动中以及到达目标的那一拍都把窗口对齐到大脑位置（拖拽中由鼠标驱动）。
	if p.brain.Mode() != modeDragging && (p.brain.Mode().isMovingMode() || p.display.Active(nowMS)) {
		pos := p.brain.Position()
		nx := int(math.Round(pos.x))
		ny := int(math.Round(pos.y))
		if nx != p.x || ny != p.y {
			p.moveTo(nx, ny)
		}
	}

	// 按键展示：推进队列（每 2 秒切换一个），外观切换统一在 syncFrame 中完成。
	if p.brain.Mode() == modeKeyEcho {
		p.tickKeycap(nowMS)
	}

	// 粒子动效更新；活动期间每拍重绘
	effectsActive := false
	if p.effects != nil {
		effectsActive = p.effects.update(nowMS)
	}
	defer func() {
		if p.effects != nil && (effectsActive || p.effectsWereActive) {
			p.redrawCurrentFrame(nowMS)
		}
		p.effectsWereActive = effectsActive
		fast := p.brain.Mode().isMovingMode() || effectsActive
		p.ensureTickCadence(fast)
	}()

	p.tickReminder(now, nowMS)
	p.refreshStatusLabel()
	p.syncFrame(nowMS)
}

// applyBrainEvents 把大脑事件映射到窗口层动作。
func (p *petWindow) applyBrainEvents(nowMS int64, events []petBrainEvent) {
	deliveredNote := ""
	for _, ev := range events {
		switch ev.Type {
		case eventModeChanged:
			if ev.FromMode == modeIdle || ev.ToMode == modeIdle {
				if p.animator != nil {
					p.animator.Reset(nowMS)
				}
			}
			if ev.ToMode == modeIdle {
				if p.display != nil {
					p.display.Clear(displayLayerFeedback)
				}
				if p.brain != nil {
					p.setFrame(idleViews[p.brain.ViewIdx()].frame)
				}
			}
		case eventIdleViewChanged:
			if p.brain != nil && p.brain.Mode() != modeStateDisplay {
				p.setFrame(idleViews[ev.View].frame)
			}
		case eventKeyEchoStarted:
			if err := installKeyboardHook(p.hwnd, wmPetKey); err != nil {
				logger.Warn("DesktopPet", "安装按键回显钩子失败: %v", err)
			}
		case eventKeyEchoFinished:
			uninstallKeyboardHook()
			p.clearKeycapOverlay()
		case eventMoveStarted:
			if ev.Frame != "" {
				p.setFrame(ev.Frame)
			}
		case eventItemSpawned:
			p.spawnItemWindow(ev.Item)
		case eventItemEaten:
			p.removeItemWindow(ev.Item.ID)
		case eventItemDelivered:
			p.removeItemWindow(ev.Item.ID)
			if p.mood != nil && p.brain != nil {
				p.mood.Add(p.brain.cfg.moodGainPerFood)
				deliveredNote = fmt.Sprintf(" · 心情+%d", p.brain.cfg.moodGainPerFood)
			}
			nudgeLunarMood("开心", 0.25)
			p.triggerEffect(petEffectReminder)
		case eventDisplayFeedback:
			label := ev.Label + deliveredNote
			deliveredNote = ""
			if p.display != nil {
				p.display.Set(displayLayer{
					Kind:     displayLayerFeedback,
					Priority: displayPriorityFeedback,
					Frame:    ev.Frame,
					Label:    label,
					UntilMS:  nowMS + ev.DurationMS,
				})
			}
			p.refreshStatusLabel()
			if ev.Frame != "" {
				p.setFrame(ev.Frame)
			}
		case eventDragStarted:
			p.setFrame(liftedFrame)
		case eventDragEnded:
			p.triggerEffect(petEffectDrop)
		case eventStateDisplayFinished:
			if p.display != nil {
				p.display.Clear(displayLayerFeedback)
			}
			p.refreshStatusLabel()
		}
	}
}

// syncFrame 根据状态展示层 / 大脑状态 / 待机动画选择当前外观帧。
func (p *petWindow) syncFrame(nowMS int64) {
	mode := p.brain.Mode()
	if mode == modeDragging {
		p.setFrame(liftedFrame)
		return
	}
	if layer, ok := p.display.ActiveFrame(nowMS); ok && layer.Frame != "" {
		p.setFrame(layer.Frame)
		return
	}
	switch mode {
	case modeFreeMove, modeMouseFollow, modeItemSeek:
		elapsed := nowMS - p.brain.ModeEnteredAtMS()
		frameMS := int64(walkFrameMS)
		if mode == modeMouseFollow {
			frameMS = chaseFrameMS
		}
		if frame := walkFrameAt(p.brain.WalkDir(), elapsed, frameMS); frame != "" {
			p.setFrame(frame)
		}
	case modeLookAround:
		p.setFrame(idleViews[p.brain.ViewIdx()].frame)
	case modeKeyEcho:
		// 按键展示是本体的一种外观状态：按键未到达前先保持待机朝向帧，
		// 有按键时本体图片直接切换为键帽图像（不叠加人物，不新建角色）。
		p.syncKeycapBody(nowMS)
		if !p.keycapShown {
			p.setFrame(idleViews[p.brain.ViewIdx()].frame)
		}
	case modeIdle:
		if p.animator != nil {
			state := p.animator.Tick(nowMS)
			view := idleViews[p.brain.ViewIdx()]
			switch {
			case state.ActivityFrame != "":
				p.setFrame(state.ActivityFrame)
			case state.Blink:
				p.setFrame(view.blink)
			default:
				p.setFrame(view.frame)
			}
		}
	case modeStateDisplay:
		// 仅文字展示（如语音状态）时保持当前帧
	}
}

// CancelBehaviorForInterrupt 立即结束当前随机行为（打开面板 / 菜单 / 截屏 / 输入等）。
func (p *petWindow) CancelBehaviorForInterrupt() {
	if p.brain == nil {
		return
	}
	nowMS := nowMillis()
	p.brain.Interrupt(nowMS)
	p.applyBrainEvents(nowMS, p.brain.TakeEvents())
	p.syncFrame(nowMS)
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

// ensureTickCadence 在移动 / 键帽淡出 / 粒子动效期间切到 60fps，其余回落 30fps。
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

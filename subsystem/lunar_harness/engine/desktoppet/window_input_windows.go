//go:build windows

package desktoppet

// window_input_windows.go 鼠标交互与点击处理（右键入口直接打开统一设置面板）。

import (
	"strings"
	"time"
	"unsafe"

	"LunarSubsystem/LunarHarness/engine/logger"
)

// ==== 鼠标交互 ====

func (p *petWindow) onMouseDown() {
	if p.settingsVisible() {
		p.hideSettingsPanel()
	}
	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	p.dragging = true
	p.dragMoved = false
	p.dragStartX = p.x
	p.dragStartY = p.y
	p.dragCursorX = int(pt.x)
	p.dragCursorY = int(pt.y)
	procSetCapture.Call(p.hwnd)
}

func (p *petWindow) onMouseMove() {
	if !p.dragging {
		return
	}
	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	dx := int(pt.x) - p.dragCursorX
	dy := int(pt.y) - p.dragCursorY
	if !p.dragMoved && (absInt(dx) > 4 || absInt(dy) > 4) {
		p.dragMoved = true
		p.showFrame(time.Now().UnixMilli(), liftedFrame)
	}
	if !p.dragMoved {
		return
	}
	p.moveTo(p.dragStartX+dx, p.dragStartY+dy)
}

func (p *petWindow) onMouseUp() {
	if !p.dragging {
		return
	}
	wasMoved := p.dragMoved
	p.dragging = false
	p.dragMoved = false
	procReleaseCapture.Call()
	if !wasMoved {
		p.lastClickAt = time.Now()
		p.handlePetClick()
		return
	}
	// 落地尘雾统一由下一拍行为大脑离开 modeDragging 的 eventDragEnded 触发一次，
	// 避免松手这里和事件回调各触发一次造成重复尘雾。
}

// handlePetClick 单击 / 「摸摸头」统一互动事件：
//   - 每次点击随机抽取一个具体亲近动作，桌宠本体显示对应互动标签与本次实际心情变化（摸摸头 · 心情+3）；
//   - 按动作类型对应增加 1-5 点小额心情值（受心情上限约束），并立即以触摸帧、爱心星屑与标签反馈；
//   - 每次都 100% 向月华透传一条运行时互动提示（说明用户隔着桌宠做了什么），
//     内容使用同一次抽取的动作；是否一轮只触发一次由 persona 层入队闸门保证；
//   - 提示不写前端记录、不广播，只让月华直接回应用户。
func (p *petWindow) handlePetClick() {
	if p.clicks == nil || p.brain == nil {
		return
	}
	nowMS := nowMillis()
	outcome := p.clicks.OnClick(nowMS)
	_, feedbackLabel := applyTouchMood(outcome)
	if p.display != nil {
		p.display.Set(displayLayer{
			Kind:     displayLayerFeedback,
			Priority: displayPriorityFeedback,
			Frame:    touchedFrame,
			Label:    feedbackLabel,
			UntilMS:  nowMS + actionOneShotMS,
		})
	}
	p.triggerEffect(petEffectMood)
	p.refreshStatusLabel()
	p.syncFrame(nowMS)

	if strings.TrimSpace(outcome.Content) == "" {
		return
	}
	content := outcome.Content
	go func() {
		if err := sendInteractionMessage(content); err != nil {
			logger.Warn("DesktopPet", "摸摸头互动消息发送失败: %v", err)
		}
	}()
}

// onDoubleClick 双击截取当前屏幕并发给月华（与安卓悬浮窗一致）。
func (p *petWindow) onDoubleClick() {
	if p.dragMoved {
		return
	}
	p.captureScreen()
}

// onRightClick 右键桌宠直接打开 / 收起统一设置面板（不再弹出系统原生右键菜单）。
func (p *petWindow) onRightClick() {
	p.showSettingsPanel()
}

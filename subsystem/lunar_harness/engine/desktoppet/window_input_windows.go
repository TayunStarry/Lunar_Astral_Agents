//go:build windows

package desktoppet

// window_input_windows.go 鼠标交互、点击处理与右键菜单。

import (
	"strings"
	"syscall"
	"time"
	"unsafe"

	"LunarSubsystem/LunarHarness/engine/logger"
)

// ==== 鼠标交互 ====

func (p *petWindow) onMouseDown() {
	if p.sizePanelVisible() {
		p.hideSizePanel()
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
		p.setFrame(liftedFrame)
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
	p.triggerEffect(petEffectDrop)
}

// handlePetClick 单击 / 「摸摸头」统一互动事件：
//   - 每次点击抽取一个具体亲近动作，桌宠本体显示与之对应的互动标签（摸摸头 / 捏捏脸 / 牵牵手 ...）；
//   - 每次都 100% 向月华透传一条运行时互动提示（说明用户隔着桌宠做了什么），
//     内容使用同一次抽取的动作；是否一轮只触发一次由 persona 层入队闸门保证；
//   - 提示不写前端记录、不广播，只让月华直接回应用户。
func (p *petWindow) handlePetClick() {
	if p.clicks == nil || p.brain == nil {
		return
	}
	nowMS := nowMillis()
	outcome := p.clicks.OnClick(nowMS)
	if p.display != nil {
		p.display.Set(displayLayer{
			Kind:     displayLayerFeedback,
			Priority: displayPriorityFeedback,
			Frame:    "idle_S/blink.webp",
			Label:    outcome.displayLabel(),
			UntilMS:  nowMS + 1600,
		})
	}
	p.triggerEffect(petEffectClick)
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

// showMenu 右键菜单：尺寸 / 文本对话 / 语音通话 / 截屏 / 打开聊天 / 关闭。
func (p *petWindow) showMenu() {
	p.CancelBehaviorForInterrupt()
	if p.sizePanelVisible() {
		p.hideSizePanel()
	}
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)
	appendMenu(menu, mfString, menuResize, "调整大小…")
	appendMenu(menu, mfSeparator, 0, "")
	textLabel := "文本对话"
	if p.inputVisible() {
		textLabel = "收起输入框"
	}
	appendMenu(menu, mfString, menuText, textLabel)
	voiceLabel := "语音通话"
	if voiceRunning() {
		voiceLabel = "结束语音通话"
	}
	appendMenu(menu, mfString, menuVoice, voiceLabel)
	appendMenu(menu, mfString, menuCapture, "截屏")
	appendMenu(menu, mfSeparator, 0, "")
	appendMenu(menu, mfString, menuChat, "打开聊天")
	appendMenu(menu, mfString, menuClose, "关闭悬浮窗")

	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(p.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(menu, tpmRightButton|tpmReturnCmd,
		uintptr(pt.x), uintptr(pt.y), 0, p.hwnd, 0)
	switch int(cmd) {
	case menuResize:
		p.showSizePanel()
	case menuText:
		p.toggleInput()
	case menuVoice:
		toggleVoice(p)
	case menuCapture:
		p.captureScreen()
	case menuChat:
		if p.onOpenChat != nil {
			go p.onOpenChat()
		}
	case menuClose:
		procDestroyWindow.Call(p.hwnd)
	}
}

func appendMenu(menu uintptr, flags uintptr, id uintptr, text string) {
	ptr, _ := syscall.UTF16PtrFromString(text)
	procAppendMenuW.Call(menu, flags, id, uintptr(unsafe.Pointer(ptr)))
}

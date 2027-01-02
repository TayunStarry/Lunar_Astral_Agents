//go:build windows

package desktoppet

// settings_window_windows.go 桌宠设置面板窗口：分层窗口生命周期、鼠标/键盘交互、
// 尺寸调节与快捷功能分发。视觉与布局见 settings_panel_windows.go / settings_layout.go。

import (
	"fmt"
	"syscall"
	"time"
	"unsafe"

	"LunarSubsystem/LunarHarness/engine/logger"
)

// ==== 窗口类与开关 ====

func registerSettingsClass() error {
	petMu.Lock()
	defer petMu.Unlock()
	if settingsClassAtom != 0 {
		return nil
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString(settingsClassName)
	settingsWndProcCallback = syscall.NewCallback(settingsWndProc)
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
	cls := wndClassEx{
		lpfnWndProc:   settingsWndProcCallback,
		hInstance:     hInstance,
		hCursor:       cursor,
		lpszClassName: className,
	}
	cls.cbSize = uint32(unsafe.Sizeof(cls))
	atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&cls)))
	if atom == 0 {
		return fmt.Errorf("注册设置面板窗口类失败: %v", callErr)
	}
	settingsClassAtom = atom
	return nil
}

// settingsVisible 设置面板当前是否可见。
func (p *petWindow) settingsVisible() bool {
	if p.settingsHwnd == 0 {
		return false
	}
	visible, _, _ := procIsWindowVisible.Call(p.settingsHwnd)
	return visible != 0
}

// touchSettingsActivity 记录面板最近一次有效操作时间，用于 30 秒无操作自动收起。
func (p *petWindow) touchSettingsActivity(nowMS int64) {
	p.settingsLastInteractMS = nowMS
}

func (p *petWindow) resetSettingsInteraction() {
	p.settingsDragging = false
	p.settingsPressed = false
	p.settingsPressedAction = ""
	p.settingsPressedValue = 0
	p.settingsSliderTracking = false
	p.settingsHoverAction = ""
	p.settingsHoverValue = 0
	p.settingsHoverSlider = false
}

// showSettingsPanel 打开桌宠设置面板；已打开时收起。
func (p *petWindow) showSettingsPanel() {
	if p.settingsVisible() {
		p.hideSettingsPanel()
		return
	}
	if err := registerSettingsClass(); err != nil {
		logger.Warn("DesktopPet", "打开设置面板失败: %v", err)
		return
	}
	if p.settingsHwnd == 0 {
		hInstance, _, _ := procGetModuleHandleW.Call(0)
		className, _ := syscall.UTF16PtrFromString(settingsClassName)
		title, _ := syscall.UTF16PtrFromString(settingsWindowTitle)
		hwnd, _, callErr := procCreateWindowExW.Call(
			uintptr(wsExTopmost|wsExToolWindow|wsExLayered),
			uintptr(unsafe.Pointer(className)),
			uintptr(unsafe.Pointer(title)),
			uintptr(wsPopup),
			0, 0, settingsPanelWidth, settingsPanelHeight, 0, 0, hInstance, 0,
		)
		if hwnd == 0 {
			logger.Warn("DesktopPet", "创建设置面板窗口失败: %v", callErr)
			return
		}
		p.settingsHwnd = hwnd
	}
	p.resetSettingsInteraction()
	p.settingsToast = ""
	p.settingsToastUntilMS = 0
	p.settingsSignature = ""
	p.CancelBehaviorForInterrupt()
	screenW := int(systemMetric(smCxScreen))
	screenH := int(systemMetric(smCyScreen))
	p.settingsX, p.settingsY = settingsPanelPosForPet(p.x, p.y, p.size, screenW, screenH)
	p.touchSettingsActivity(nowMillis())
	p.renderSettingsPanel()
	procShowWindow.Call(p.settingsHwnd, swShow)
	procSetForegroundWindow.Call(p.settingsHwnd)
	procSetFocus.Call(p.settingsHwnd)
}

// hideSettingsPanel 收起设置面板并保存当前尺寸。
func (p *petWindow) hideSettingsPanel() {
	hadCapture := p.settingsDragging || p.settingsPressed || p.settingsSliderTracking
	p.resetSettingsInteraction()
	p.settingsToast = ""
	p.settingsToastUntilMS = 0
	p.settingsLastInteractMS = 0
	p.settingsSignature = ""
	if hadCapture {
		procReleaseCapture.Call()
	}
	if p.settingsHwnd != 0 {
		procShowWindow.Call(p.settingsHwnd, swHide)
	}
	savePetSize(p.size)
}

// destroySettingsPanel 销毁设置面板窗口（随桌宠一起退出）。
func (p *petWindow) destroySettingsPanel() {
	p.resetSettingsInteraction()
	hwnd := p.settingsHwnd
	p.settingsHwnd = 0
	p.settingsToast = ""
	p.settingsToastUntilMS = 0
	p.settingsLastInteractMS = 0
	p.settingsSignature = ""
	if hwnd != 0 {
		procDestroyWindow.Call(hwnd)
	}
}

// syncSettingsPanel 面板可见时按状态变化按需重绘，并在 30 秒无操作后自动收起。
func (p *petWindow) syncSettingsPanel(nowMS int64) {
	if !p.settingsVisible() {
		return
	}
	interacting := p.settingsDragging || p.settingsPressed || p.settingsSliderTracking
	if interacting {
		p.touchSettingsActivity(nowMS)
	}
	if settingsShouldAutoCollapse(nowMS, p.settingsLastInteractMS, true, interacting) {
		p.hideSettingsPanel()
		return
	}
	toastExpired := p.settingsToast != "" && p.settingsToastUntilMS > 0 && nowMS >= p.settingsToastUntilMS
	if toastExpired {
		p.settingsToast = ""
		p.settingsToastUntilMS = 0
	}
	if toastExpired || p.settingsRenderSignature() != p.settingsSignature {
		p.renderSettingsPanel()
	}
}

func (p *petWindow) setSettingsToast(text string) {
	p.settingsToast = text
	p.settingsToastUntilMS = time.Now().UnixMilli() + settingsToastMS
}

// applySettingsSliderX 按鼠标横坐标实时调整桌宠尺寸。
func (p *petWindow) applySettingsSliderX(lx int) {
	sizeValue := settingsSizeForX(lx)
	if sizeValue != p.size {
		p.resize(sizeValue)
	}
	p.renderSettingsPanel()
}

// setSettingsSize 以固定尺寸调整桌宠并保存（预设 / 滚轮 / 键盘共用）。
func (p *petWindow) setSettingsSize(sizeValue int) {
	sizeValue = clampPetSize(sizeValue)
	if sizeValue != p.size {
		p.resize(sizeValue)
	}
	savePetSize(p.size)
	p.renderSettingsPanel()
}

// performSettingsAction 执行面板内的快捷操作。
func (p *petWindow) performSettingsAction(action string, value int) {
	p.touchSettingsActivity(nowMillis())
	switch action {
	case settingsActionPreset:
		sizeValue := clampPetSize(value)
		if sizeValue != p.size {
			p.resize(sizeValue)
		}
		savePetSize(p.size)
		p.setSettingsToast(fmt.Sprintf("桌宠大小已调整为 %d px", p.size))
		p.renderSettingsPanel()
	case settingsActionText:
		p.toggleInput()
		if p.inputVisible() {
			p.setSettingsToast("已展开文本对话输入框")
		} else {
			p.setSettingsToast("已收起文本对话输入框")
		}
		p.renderSettingsPanel()
	case settingsActionVoice:
		wasRunning := voiceRunning()
		toggleVoice(p)
		if wasRunning {
			p.setSettingsToast("已结束语音通话")
		} else {
			p.setSettingsToast("已开启语音通话")
		}
		p.renderSettingsPanel()
	case settingsActionCapture:
		p.hideSettingsPanel()
		p.captureScreen()
	case settingsActionChat:
		p.hideSettingsPanel()
		if p.onOpenChat != nil {
			go p.onOpenChat()
		}
	case settingsActionCloseWindow:
		// 投递关闭消息，避免在设置窗口过程中嵌套销毁自身。
		procPostMessageW.Call(p.hwnd, wmClose, 0, 0)
	}
}

// ==== 窗口过程 ====

func decodeClientX(lParam uintptr) int { return int(int16(lParam & 0xFFFF)) }
func decodeClientY(lParam uintptr) int { return int(int16((lParam >> 16) & 0xFFFF)) }

func (p *petWindow) settingsHoverAt(lx, ly int) (action string, value int, onSlider bool) {
	hit, ok := settingsHitTest(lx, ly)
	if !ok {
		return "", 0, false
	}
	if hit.action == settingsActionSlider {
		return "", 0, true
	}
	return hit.action, hit.value, false
}

// settingsWndProc 桌宠设置面板窗口过程（自绘分层窗口，鼠标 / 滚轮 / 键盘交互）。
func settingsWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	pet := lookupPet()
	if pet == nil || pet.settingsHwnd != hwnd {
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	}
	switch msg {
	case wmEraseBkgnd:
		return 1
	case wmSetCursor:
		cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
		procSetCursor.Call(cursor)
		return 1
	case wmLButtonDown:
		pet.touchSettingsActivity(nowMillis())
		lx, ly := decodeClientX(lParam), decodeClientY(lParam)
		if hit, ok := settingsHitTest(lx, ly); ok {
			if hit.action == settingsActionSlider {
				pet.settingsSliderTracking = true
				pet.settingsHoverSlider = true
				pet.settingsHoverAction = ""
				pet.settingsHoverValue = 0
				pet.settingsPressed = false
				pet.settingsPressedAction = ""
				pet.settingsPressedValue = 0
				procSetCapture.Call(hwnd)
				pet.applySettingsSliderX(lx)
				return 0
			}
			pet.settingsPressed = true
			pet.settingsPressedAction = hit.action
			pet.settingsPressedValue = hit.value
			pet.settingsHoverAction = hit.action
			pet.settingsHoverValue = hit.value
			pet.settingsHoverSlider = false
			procSetCapture.Call(hwnd)
			pet.renderSettingsPanel()
			return 0
		}
		// 空白区域按下 = 拖动设置面板。
		hoverChanged := pet.settingsHoverAction != "" || pet.settingsHoverValue != 0 || pet.settingsHoverSlider
		pet.settingsPressed = false
		pet.settingsPressedAction = ""
		pet.settingsPressedValue = 0
		pet.settingsHoverAction = ""
		pet.settingsHoverValue = 0
		pet.settingsHoverSlider = false
		if hoverChanged {
			pet.renderSettingsPanel()
		}
		var pt point
		procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
		pet.settingsDragging = true
		pet.settingsDragDX = int(pt.x) - pet.settingsX
		pet.settingsDragDY = int(pt.y) - pet.settingsY
		procSetCapture.Call(hwnd)
		return 0
	case wmMouseMove:
		pet.touchSettingsActivity(nowMillis())
		lx, ly := decodeClientX(lParam), decodeClientY(lParam)
		if pet.settingsDragging {
			var pt point
			procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			screenW := int(systemMetric(smCxScreen))
			screenH := int(systemMetric(smCyScreen))
			nx, ny := clampSettingsPosition(int(pt.x)-pet.settingsDragDX, int(pt.y)-pet.settingsDragDY, screenW, screenH)
			if nx != pet.settingsX || ny != pet.settingsY {
				pet.settingsX, pet.settingsY = nx, ny
				procSetWindowPos.Call(hwnd, 0, uintptr(nx), uintptr(ny), 0, 0,
					uintptr(0x0001|0x0004|0x0010)) // NOSIZE | NOZORDER | NOACTIVATE
			}
			return 0
		}
		if pet.settingsSliderTracking {
			pet.applySettingsSliderX(lx)
			return 0
		}
		hoverAction, hoverValue, onSlider := pet.settingsHoverAt(lx, ly)
		if hoverAction != pet.settingsHoverAction || hoverValue != pet.settingsHoverValue ||
			onSlider != pet.settingsHoverSlider {
			pet.settingsHoverAction = hoverAction
			pet.settingsHoverValue = hoverValue
			pet.settingsHoverSlider = onSlider
			pet.renderSettingsPanel()
		}
		return 0
	case wmLButtonUp:
		pet.touchSettingsActivity(nowMillis())
		lx, ly := decodeClientX(lParam), decodeClientY(lParam)
		if pet.settingsDragging {
			pet.settingsDragging = false
			procReleaseCapture.Call()
			return 0
		}
		if pet.settingsSliderTracking {
			pet.settingsSliderTracking = false
			procReleaseCapture.Call()
			pet.settingsHoverSlider = settingsPointInSlider(lx, ly)
			savePetSize(pet.size)
			pet.renderSettingsPanel()
			return 0
		}
		if pet.settingsPressed {
			action, value := pet.settingsPressedAction, pet.settingsPressedValue
			pet.settingsPressed = false
			pet.settingsPressedAction = ""
			pet.settingsPressedValue = 0
			procReleaseCapture.Call()
			if hit, ok := settingsHitTest(lx, ly); ok && hit.action == action && hit.value == value {
				pet.performSettingsAction(action, value)
				return 0
			}
			hoverAction, hoverValue, onSlider := pet.settingsHoverAt(lx, ly)
			pet.settingsHoverAction = hoverAction
			pet.settingsHoverValue = hoverValue
			pet.settingsHoverSlider = onSlider
			pet.renderSettingsPanel()
			return 0
		}
		return 0
	case wmMouseWheel:
		pet.touchSettingsActivity(nowMillis())
		delta := int16((wParam >> 16) & 0xFFFF)
		if delta == 0 {
			return 0
		}
		step := 8
		if delta < 0 {
			step = -8
		}
		pet.setSettingsSize(pet.size + step)
		return 0
	case wmKeyDown:
		pet.touchSettingsActivity(nowMillis())
		switch wParam {
		case vkEscape, vkReturn:
			pet.hideSettingsPanel()
			return 0
		case vkLeft:
			pet.setSettingsSize(pet.size - 4)
			return 0
		case vkRight:
			pet.setSettingsSize(pet.size + 4)
			return 0
		case vkHome:
			pet.setSettingsSize(minPetSize)
			return 0
		case vkEnd:
			pet.setSettingsSize(maxPetSize)
			return 0
		}
		return 0
	case wmCaptureChanged:
		if pet.settingsDragging || pet.settingsPressed || pet.settingsSliderTracking {
			pet.resetSettingsInteraction()
			if pet.settingsHwnd == hwnd && pet.settingsVisible() {
				pet.renderSettingsPanel()
			}
		}
		return 0
	case wmClose:
		pet.hideSettingsPanel()
		return 0
	case wmDestroy:
		if pet.settingsHwnd == hwnd {
			pet.settingsHwnd = 0
		}
		pet.resetSettingsInteraction()
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

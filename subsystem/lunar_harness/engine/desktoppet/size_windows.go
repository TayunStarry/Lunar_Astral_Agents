//go:build windows

package desktoppet

// size_windows.go 桌宠尺寸设置：记住上次选择 + 自绘分层圆角面板无极缩放。
//
// 面板与输入条、状态胶囊、键帽共用统一视觉语言：白色磨砂圆角卡片 + 强调蓝滑块 +
// 胶囊按钮；支持拖动、鼠标滚轮、方向键微调与 Esc 收起。
// 尺寸与其他用户偏好统一保存在 config/user.yaml 的 desktoppet 段。

import (
	"fmt"
	"math"
	"syscall"
	"unsafe"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/userconfig"
)

// loadSavedPetSize 读取上次保存的尺寸；缺失或越界时返回 0。
func loadSavedPetSize() int {
	size := userconfig.PetSize()
	if size < minPetSize || size > maxPetSize {
		return 0
	}
	return size
}

// savePetSize 保存当前尺寸；失败只记录日志，不影响悬浮窗运行。
func savePetSize(size int) {
	if err := userconfig.SetPetSize(clampPetSize(size)); err != nil {
		logger.Warn("DesktopPet", "保存悬浮窗尺寸失败: %v", err)
	}
}

// 尺寸面板内部布局（相对窗口左上角，逻辑像素）。
const (
	sizePanelCardRadius = 18.0
	sizePanelTitleY     = 27.0
	sizePanelSliderY    = 61.0
	sizePanelTrackH     = 6.0
	sizePanelThumbR     = 9.0
	sizePanelHintY      = 96.0
	sizePanelButtonX    = sizePanelWidth - sizePad - sizeButtonWidth
	sizePanelButtonY    = 80.0
)

// registerSizePanelClass 注册尺寸面板窗口类（回调只注册一次）。
func registerSizePanelClass() error {
	petMu.Lock()
	defer petMu.Unlock()
	if sizeClassAtom != 0 {
		return nil
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString(sizeClassName)
	sizeWndProcCallback = syscall.NewCallback(sizeWndProc)
	cls := wndClassEx{
		lpfnWndProc:   sizeWndProcCallback,
		hInstance:     hInstance,
		lpszClassName: className,
	}
	cls.cbSize = uint32(unsafe.Sizeof(cls))
	atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&cls)))
	if atom == 0 {
		return fmt.Errorf("注册尺寸面板窗口类失败: %v", callErr)
	}
	sizeClassAtom = atom
	return nil
}

// showSizePanel 打开尺寸滑块面板；已打开时收起。
func (p *petWindow) showSizePanel() {
	if p.sizeHwnd != 0 {
		visible, _, _ := procIsWindowVisible.Call(p.sizeHwnd)
		if visible != 0 {
			p.hideSizePanel()
			return
		}
	}
	if err := registerSizePanelClass(); err != nil {
		logger.Warn("DesktopPet", "打开尺寸面板失败: %v", err)
		return
	}
	if p.sizeHwnd == 0 {
		hInstance, _, _ := procGetModuleHandleW.Call(0)
		className, _ := syscall.UTF16PtrFromString(sizeClassName)
		title, _ := syscall.UTF16PtrFromString(sizeWindowTitle)
		hwnd, _, _ := procCreateWindowExW.Call(
			uintptr(wsExTopmost|wsExToolWindow|wsExLayered),
			uintptr(unsafe.Pointer(className)),
			uintptr(unsafe.Pointer(title)),
			uintptr(wsPopup),
			0, 0, sizePanelWidth, sizePanelHeight, 0, 0, hInstance, 0,
		)
		if hwnd == 0 {
			logger.Warn("DesktopPet", "创建尺寸面板窗口失败")
			return
		}
		p.sizeHwnd = hwnd
	}
	p.sizeTracking = false
	p.sizeDoneHover = false
	p.sizeDonePressed = false
	p.sizeHoverTrack = false
	p.CancelBehaviorForInterrupt()
	x, y := p.sizePanelPos()
	p.sizeX, p.sizeY = x, y
	p.renderSizePanel()
	procShowWindow.Call(p.sizeHwnd, swShow)
	procSetForegroundWindow.Call(p.sizeHwnd)
	procSetFocus.Call(p.sizeHwnd)
}

// hideSizePanel 收起面板并保存当前尺寸。
func (p *petWindow) hideSizePanel() {
	p.sizeTracking = false
	p.sizeDonePressed = false
	p.sizeDoneHover = false
	p.sizeHoverTrack = false
	if p.sizeHwnd != 0 {
		procReleaseCapture.Call()
		procShowWindow.Call(p.sizeHwnd, swHide)
	}
	savePetSize(p.size)
}

// sizePanelPos 面板默认放在人物上方，越界时回落到下方并限制在屏幕内。
func (p *petWindow) sizePanelPos() (int, int) {
	screenW := int(systemMetric(smCxScreen))
	screenH := int(systemMetric(smCyScreen))
	x := p.x + (p.size-sizePanelWidth)/2
	if x < 8 {
		x = 8
	}
	if x+sizePanelWidth > screenW-8 {
		x = screenW - sizePanelWidth - 8
	}
	y := p.y - sizePanelHeight - 10
	if y < 8 {
		y = p.y + p.size + 10
	}
	if y+sizePanelHeight > screenH-8 {
		y = screenH - sizePanelHeight - 8
	}
	if y < 8 {
		y = 8
	}
	return x, y
}

// sizePanelVisible 尺寸面板当前是否可见。
func (p *petWindow) sizePanelVisible() bool {
	if p.sizeHwnd == 0 {
		return false
	}
	visible, _, _ := procIsWindowVisible.Call(p.sizeHwnd)
	return visible != 0
}

// panelSliderRatio 当前桌宠尺寸在滑块区间中的比例。
func (p *petWindow) panelSliderRatio() float64 {
	return float64(clampPetSize(p.size)-minPetSize) / float64(maxPetSize-minPetSize)
}

// panelTrackGeometry 返回轨道起止 x 与中心 y。
func panelTrackGeometry() (float64, float64, float64) {
	return sizePad, float64(sizePanelWidth - sizePad), sizePanelSliderY
}

// panelHitDone 判断客户区坐标是否落在「完成」按钮内。
func panelHitDone(lx, ly int) bool {
	fx, fy := float64(lx), float64(ly)
	return fx >= sizePanelButtonX && fx <= sizePanelButtonX+sizeButtonWidth &&
		fy >= sizePanelButtonY && fy <= sizePanelButtonY+sizeButtonHeight
}

// panelHitTrack 判断客户区坐标是否落在滑块热区内。
func panelHitTrack(lx, ly int) bool {
	_, trackEnd, trackY := panelTrackGeometry()
	fx, fy := float64(lx), float64(ly)
	return fx >= sizePad-10 && fx <= trackEnd+10 && fy >= trackY-18 && fy <= trackY+18
}

// panelSizeForX 根据鼠标横坐标映射桌宠尺寸。
func panelSizeForX(lx int) int {
	trackX, trackEnd, _ := panelTrackGeometry()
	ratio := (float64(lx) - trackX) / (trackEnd - trackX)
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	return clampPetSize(minPetSize + int(math.Round(ratio*float64(maxPetSize-minPetSize))))
}

// renderSizePanelPixels 绘制统一风格的尺寸设置面板（直通 alpha 预乘 BGRA）。
func renderSizePanelPixels(p *petWindow) []byte {
	canvas, err := newGdiCanvas(sizePanelWidth, sizePanelHeight)
	if err != nil {
		return nil
	}
	w := float64(sizePanelWidth)
	h := float64(sizePanelHeight)
	// 顶部柔和投影 + 白色磨砂圆角卡片
	canvas.fillRoundRect(1.5, 3.0, w-3, h-4, sizePanelCardRadius,
		argbColor(38, 20, 28, 40))
	canvas.fillRoundRect(1.0, 1.0, w-2, h-4, sizePanelCardRadius,
		argbColor(246, inputBgRed, inputBgGreen, inputBgBlue))
	canvas.strokeRoundRect(1.0, 1.0, w-2, h-4, sizePanelCardRadius, 1,
		argbColor(38, 31, 35, 41))

	family := sharedFontFamily(statusFontCandidates...)
	// 标题 / 当前尺寸
	canvas.drawText(family, true, 14, "桌宠大小",
		argbColor(255, uiFgRed, uiFgGreen, uiFgBlue), sizePad, sizePanelTitleY, alignNear, alignCenter)
	valueText := fmt.Sprintf("%d px", clampPetSize(p.size))
	canvas.drawText(family, true, 13, valueText,
		argbColor(255, sendRed, sendGreen, sendBlue), w-sizePad, sizePanelTitleY, alignFar, alignCenter)

	// 滑轨与已填充段
	trackX, trackEnd, trackY := panelTrackGeometry()
	trackW := trackEnd - trackX
	ratio := p.panelSliderRatio()
	canvas.fillRoundRect(trackX, trackY-sizePanelTrackH/2, trackW, sizePanelTrackH,
		sizePanelTrackH/2, argbColor(255, 228, 233, 240))
	fillW := trackW * ratio
	if fillW > 0.5 {
		canvas.fillRoundRect(trackX, trackY-sizePanelTrackH/2, math.Max(fillW, sizePanelTrackH),
			sizePanelTrackH, sizePanelTrackH/2, argbColor(255, sendRed, sendGreen, sendBlue))
	}
	// 滑块圆点：投影 + 白芯 + 强调蓝描边
	thumbX := trackX + trackW*ratio
	active := p.sizeTracking || p.sizeHoverTrack
	canvas.fillCircle(thumbX, trackY+1.5, sizePanelThumbR+1.5, argbColor(40, 20, 28, 40))
	canvas.fillCircle(thumbX, trackY, sizePanelThumbR+1.0, argbColor(255, 255, 255, 255))
	canvas.strokeCircle(thumbX, trackY, sizePanelThumbR, 2.2, argbColor(255, sendRed, sendGreen, sendBlue))
	if active {
		canvas.fillCircle(thumbX, trackY, 3.0, argbColor(255, sendRed, sendGreen, sendBlue))
	}

	// 提示文案
	canvas.drawText(family, false, 11, "拖动滑块实时调整桌宠大小",
		argbColor(255, 122, 132, 148), sizePad, sizePanelHintY, alignNear, alignCenter)

	// 完成按钮（胶囊）
	btnColor := argbColor(255, sendRed, sendGreen, sendBlue)
	if p.sizeDonePressed {
		btnColor = argbColor(255, sendPressRed, sendPressGreen, sendPressBlue)
	} else if p.sizeDoneHover {
		btnColor = argbColor(255, 34, 170, 255)
	}
	canvas.fillRoundRect(sizePanelButtonX, sizePanelButtonY, sizeButtonWidth, sizeButtonHeight,
		sizeButtonHeight/2, btnColor)
	canvas.drawText(family, true, 13, "完成", argbColor(255, 255, 255, 255),
		sizePanelButtonX+sizeButtonWidth/2, sizePanelButtonY+sizeButtonHeight/2-0.5, alignCenter, alignCenter)
	return premultiplyBGRA(canvas.finish())
}

// renderSizePanel 重绘并提交分层窗口。
func (p *petWindow) renderSizePanel() {
	if p.sizeHwnd == 0 {
		return
	}
	pixels := renderSizePanelPixels(p)
	if pixels == nil {
		return
	}
	updateLayeredARGB(p.sizeHwnd, p.sizeX, p.sizeY, sizePanelWidth, sizePanelHeight, pixels)
}

func decodeClientX(lParam uintptr) int { return int(int16(lParam & 0xFFFF)) }
func decodeClientY(lParam uintptr) int { return int(int16((lParam >> 16) & 0xFFFF)) }

// sizeWndProc 尺寸滑块面板窗口过程（自绘分层窗口，鼠标/键盘交互）。
func sizeWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	pet := lookupPet()
	if pet == nil || pet.sizeHwnd != hwnd {
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	}
	switch msg {
	case wmEraseBkgnd:
		return 1
	case wmLButtonDown:
		lx, ly := decodeClientX(lParam), decodeClientY(lParam)
		if panelHitDone(lx, ly) {
			pet.sizeDonePressed = true
			pet.sizeDoneHover = true
			procSetCapture.Call(hwnd)
			pet.renderSizePanel()
			return 0
		}
		pet.sizeDonePressed = false
		if panelHitTrack(lx, ly) {
			pet.sizeTracking = true
			pet.sizeHoverTrack = true
			procSetCapture.Call(hwnd)
			pet.resize(panelSizeForX(lx))
			pet.renderSizePanel()
			return 0
		}
		return 0
	case wmMouseMove:
		lx, ly := decodeClientX(lParam), decodeClientY(lParam)
		changed := false
		if pet.sizeTracking {
			pet.resize(panelSizeForX(lx))
			pet.renderSizePanel()
			return 0
		}
		hoverTrack := panelHitTrack(lx, ly)
		if hoverTrack != pet.sizeHoverTrack {
			pet.sizeHoverTrack = hoverTrack
			changed = true
		}
		hoverDone := panelHitDone(lx, ly)
		if hoverDone != pet.sizeDoneHover && !pet.sizeDonePressed {
			pet.sizeDoneHover = hoverDone
			changed = true
		}
		if changed {
			pet.renderSizePanel()
		}
		return 0
	case wmLButtonUp:
		lx, ly := decodeClientX(lParam), decodeClientY(lParam)
		if pet.sizeDonePressed {
			pet.sizeDonePressed = false
			procReleaseCapture.Call()
			if panelHitDone(lx, ly) {
				pet.hideSizePanel()
				return 0
			}
			pet.sizeDoneHover = panelHitDone(lx, ly)
			pet.renderSizePanel()
			return 0
		}
		if pet.sizeTracking {
			pet.sizeTracking = false
			procReleaseCapture.Call()
			pet.sizeHoverTrack = panelHitTrack(lx, ly)
			pet.renderSizePanel()
		}
		return 0
	case wmMouseWheel:
		// 滚轮直接微调尺寸（无需焦点）。
		delta := int16((wParam >> 16) & 0xFFFF)
		step := 8
		if delta < 0 {
			step = -8
		}
		pet.resize(pet.size + step)
		pet.renderSizePanel()
		return 0
	case wmKeyDown:
		switch wParam {
		case vkEscape, vkReturn:
			pet.hideSizePanel()
			return 0
		case vkLeft:
			pet.resize(pet.size - 4)
			pet.renderSizePanel()
			return 0
		case vkRight:
			pet.resize(pet.size + 4)
			pet.renderSizePanel()
			return 0
		case vkHome:
			pet.resize(minPetSize)
			pet.renderSizePanel()
			return 0
		case vkEnd:
			pet.resize(maxPetSize)
			pet.renderSizePanel()
			return 0
		}
		return 0
	case wmActivate:
		// 失焦且不在拖动/按钮按下状态时自动收起。
		if uint16(wParam&0xFFFF) == 0 && !pet.sizeTracking && !pet.sizeDonePressed {
			pet.hideSizePanel()
		}
		return 0
	case wmClose:
		pet.hideSizePanel()
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

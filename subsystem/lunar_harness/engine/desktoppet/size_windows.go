//go:build windows

package desktoppet

// size_windows.go 悬浮窗尺寸：记住上次选择 + 滑块无极缩放。
//
// 尺寸与其他用户偏好统一保存在 config/user.yaml 的 desktoppet 段。

import (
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

// registerSizePanelClass 注册尺寸面板窗口类（回调只注册一次）。
func registerSizePanelClass() error {
	petMu.Lock()
	defer petMu.Unlock()
	if sizeClassAtom != 0 {
		return nil
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString(sizeClassName)
	ensureUIFont()
	sizePanelBrush, _, _ = procCreateSolidBrush.Call(rgb(inputBgRed, inputBgGreen, inputBgBlue))
	sizeWndProcCallback = syscall.NewCallback(sizeWndProc)
	cls := wndClassEx{
		lpfnWndProc:   sizeWndProcCallback,
		hInstance:     hInstance,
		hbrBackground: sizePanelBrush,
		lpszClassName: className,
	}
	cls.cbSize = uint32(unsafe.Sizeof(cls))
	atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&cls)))
	if atom == 0 {
		return callErr
	}
	sizeClassAtom = atom
	return nil
}

// showSizePanel 打开尺寸滑块面板；已打开时收起。
func (p *petWindow) showSizePanel() {
	if p.sizeHwnd != 0 {
		p.hideSizePanel()
		return
	}
	if err := registerSizePanelClass(); err != nil {
		return
	}
	initCommonControls()
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString(sizeClassName)
	title, _ := syscall.UTF16PtrFromString(sizeWindowTitle)
	x, y := p.sizePanelPos()
	hwnd, _, _ := procCreateWindowExW.Call(
		uintptr(wsExTopmost|wsExToolWindow),
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		uintptr(wsPopup),
		uintptr(x), uintptr(y), sizePanelWidth, sizePanelHeight,
		0, 0, hInstance, 0,
	)
	if hwnd == 0 {
		return
	}

	staticClass, _ := syscall.UTF16PtrFromString("STATIC")
	labelText, _ := syscall.UTF16PtrFromString("大小")
	label, _, _ := procCreateWindowExW.Call(0,
		uintptr(unsafe.Pointer(staticClass)), uintptr(unsafe.Pointer(labelText)),
		uintptr(wsChild|wsVisible|ssCenterImage),
		sizePad, 18, sizeLabelWidth, 20, hwnd, 0, hInstance, 0)

	trackClass, _ := syscall.UTF16PtrFromString("msctls_trackbar32")
	track, _, _ := procCreateWindowExW.Call(0,
		uintptr(unsafe.Pointer(trackClass)), 0,
		uintptr(wsChild|wsVisible|wsTabStop|tbsHorz|tbsNoTicks),
		sizePad+sizeLabelWidth+8, 14, uintptr(sizePanelWidth-sizePad*3-sizeLabelWidth-sizeButtonWidth), 28,
		hwnd, sizeTrackID, hInstance, 0)

	buttonClass, _ := syscall.UTF16PtrFromString("BUTTON")
	buttonText, _ := syscall.UTF16PtrFromString("完成")
	button, _, _ := procCreateWindowExW.Call(0,
		uintptr(unsafe.Pointer(buttonClass)), uintptr(unsafe.Pointer(buttonText)),
		uintptr(wsChild|wsVisible|wsTabStop),
		sizePanelWidth-sizePad-sizeButtonWidth, 14, sizeButtonWidth, 28,
		hwnd, sizeDoneID, hInstance, 0)

	if label == 0 || track == 0 || button == 0 {
		procDestroyWindow.Call(hwnd)
		return
	}
	for _, control := range []uintptr{label, track, button} {
		procSendMessageW.Call(control, wmSetFont, uiFont, 1)
	}
	procSendMessageW.Call(track, tbmSetRange, 1,
		uintptr(uint32(minPetSize)|uint32(maxPetSize)<<16))
	procSendMessageW.Call(track, tbmSetPos, 1, uintptr(p.size))

	p.sizeHwnd = hwnd
	p.sizeTrack = track
	procShowWindow.Call(hwnd, swShow)
	procSetForegroundWindow.Call(hwnd)
	procSetFocus.Call(track)
}

// hideSizePanel 收起面板并保存当前尺寸。
func (p *petWindow) hideSizePanel() {
	if p.sizeHwnd == 0 {
		return
	}
	savePetSize(p.size)
	procDestroyWindow.Call(p.sizeHwnd)
	p.sizeHwnd = 0
	p.sizeTrack = 0
}

// sizePanelPos 面板默认放在人物上方，越界时回落到屏幕内。
func (p *petWindow) sizePanelPos() (int, int) {
	x := p.x + (p.size-sizePanelWidth)/2
	y := p.y - sizePanelHeight - 8
	screenW := int(systemMetric(smCxScreen))
	if x < 8 {
		x = 8
	}
	if x+sizePanelWidth > screenW-8 {
		x = screenW - sizePanelWidth - 8
	}
	if y < 8 {
		y = p.y + p.size + 8
	}
	return x, y
}

// layoutSizePanel 人物移动或缩放后同步面板位置。
func (p *petWindow) layoutSizePanel() {
	if p.sizeHwnd == 0 {
		return
	}
	x, y := p.sizePanelPos()
	procSetWindowPos.Call(p.sizeHwnd, ^uintptr(0), uintptr(x), uintptr(y),
		sizePanelWidth, sizePanelHeight, swpNoActivate)
}

// sizeWndProc 尺寸面板窗口过程。
func sizeWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	pet := lookupPet()
	if pet == nil || pet.sizeHwnd != hwnd {
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	}
	switch msg {
	case wmHScroll:
		pos, _, _ := procSendMessageW.Call(pet.sizeTrack, tbmGetPos, 0, 0)
		pet.resize(int(pos))
		pet.layoutSizePanel()
		return 0
	case wmCommand:
		if uint16(wParam&0xFFFF) == sizeDoneID && uint16(wParam>>16) == bnClicked {
			pet.hideSizePanel()
			return 0
		}
	case wmClose:
		pet.hideSizePanel()
		return 0
	case wmDestroy:
		pet.sizeHwnd = 0
		pet.sizeTrack = 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

// initCommonControls 初始化滑块控件类（幂等）。
func initCommonControls() {
	if sizeControlsReady {
		return
	}
	info := initCommonControlsEx{size: uint32(unsafe.Sizeof(initCommonControlsEx{})), icc: iccBarClasses}
	if ret, _, _ := procInitCommonControlsEx.Call(uintptr(unsafe.Pointer(&info))); ret != 0 {
		sizeControlsReady = true
	}
}

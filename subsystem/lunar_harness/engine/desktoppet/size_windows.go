//go:build windows

package desktoppet

// size_windows.go 桌宠尺寸设置：上次尺寸持久化、面板生命周期与滑块几何。

import (
	"fmt"
	"math"
	"syscall"
	"unsafe"

	"LunarSubsystem/LunarHarness/engine/logger"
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

//go:build windows

package desktoppet

// keycap_overlay_windows.go 键帽叠加层窗口：在桌宠旁边并排绘制最近按下的键帽。
//
// 独立的点击穿透分层窗口，逐像素 alpha（键帽位置、间距、淡出沿用既定几何）。

import (
	"fmt"
	"syscall"
	"unsafe"
)

// registerKeycapClass 注册键帽叠加层窗口类（回调只注册一次）。
func registerKeycapClass() error {
	petMu.Lock()
	defer petMu.Unlock()
	if keycapClassAtom != 0 {
		return nil
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString(keycapClassName)
	keycapWndProcCallback = syscall.NewCallback(keycapWndProc)
	cls := wndClassEx{
		lpfnWndProc:   keycapWndProcCallback,
		hInstance:     hInstance,
		lpszClassName: className,
	}
	cls.cbSize = uint32(unsafe.Sizeof(cls))
	atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&cls)))
	if atom == 0 {
		return fmt.Errorf("注册键帽叠加层窗口类失败: %v", callErr)
	}
	keycapClassAtom = atom
	return nil
}

// keycapWndProc 键帽窗口不处理输入，全部交给默认过程。
func keycapWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

// ensureKeycapWindow 创建键帽叠加层窗口（点击穿透、不抢焦点）。
func (p *petWindow) ensureKeycapWindow() bool {
	if p.keycapHwnd != 0 {
		return true
	}
	if err := registerKeycapClass(); err != nil {
		return false
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString(keycapClassName)
	title, _ := syscall.UTF16PtrFromString(keycapWindowTitle)
	hwnd, _, _ := procCreateWindowExW.Call(
		uintptr(wsExTopmost|wsExToolWindow|wsExNoActivate|wsExTransparent|wsExLayered),
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		uintptr(wsPopup),
		0, 0, 1, 1, 0, 0, hInstance, 0,
	)
	if hwnd == 0 {
		return false
	}
	p.keycapHwnd = hwnd
	return true
}

// keycapOverlayLayout 计算叠加层窗口尺寸与屏幕位置（桌宠右侧、底边对齐，越界回退左侧）。
func keycapOverlayLayout(petX, petY, petSize, width, height int) (int, int) {
	x := petX + petSize + keycapOverlayMargin
	y := petY + petSize - height
	screenW := int(systemMetric(smCxScreen))
	screenH := int(systemMetric(smCyScreen))
	if x+width > screenW-8 {
		x = petX - width - keycapOverlayMargin
	}
	if x < 8 {
		x = 8
	}
	if y+height > screenH-8 {
		y = screenH - height - 8
	}
	if y < 8 {
		y = 8
	}
	return x, y
}

// renderKeycapOverlay 按当前叠加层项合成并提交分层窗口；空列表则隐藏窗口。
func (p *petWindow) renderKeycapOverlay() {
	if p.keycapOverlay == nil || len(p.keycapOverlay.items) == 0 {
		p.hideKeycapOverlay()
		return
	}
	if !p.ensureKeycapWindow() {
		return
	}
	width := 0
	height := 0
	for i, item := range p.keycapOverlay.items {
		if item.frame == nil {
			continue
		}
		if i > 0 {
			width += keycapGapPX
		}
		width += item.frame.width
		if item.frame.height > height {
			height = item.frame.height
		}
	}
	if width <= 0 || height <= 0 {
		p.hideKeycapOverlay()
		return
	}
	pixels := make([]byte, width*height*4)
	offsetX := 0
	for _, item := range p.keycapOverlay.items {
		if item.frame == nil {
			continue
		}
		frame := item.frame
		opacity := item.opacity
		if opacity < 0 {
			opacity = 0
		}
		if opacity > 1 {
			opacity = 1
		}
		for y := 0; y < frame.height && y < height; y++ {
			srcRow := y * frame.width * 4
			dstRow := y * width * 4
			for x := 0; x < frame.width; x++ {
				si := srcRow + x*4
				di := dstRow + (offsetX+x)*4
				if opacity >= 0.999 {
					copy(pixels[di:di+4], frame.pixels[si:si+4])
				} else {
					for k := 0; k < 4; k++ {
						pixels[di+k] = byte(float64(frame.pixels[si+k]) * opacity)
					}
				}
			}
		}
		offsetX += frame.width + keycapGapPX
	}
	x, y := keycapOverlayLayout(p.x, p.y, p.size, width, height)
	updateLayeredARGB(p.keycapHwnd, x, y, width, height, pixels)
	procShowWindow.Call(p.keycapHwnd, swShowNoActivate)
	p.keycapW = width
	p.keycapH = height
	p.keycapX = x
	p.keycapY = y
}

// positionKeycapOverlay 桌宠移动 / 缩放后同步键帽窗口位置。
func (p *petWindow) positionKeycapOverlay() {
	if p.keycapHwnd == 0 || p.keycapW <= 0 || p.keycapH <= 0 {
		return
	}
	visible, _, _ := procIsWindowVisible.Call(p.keycapHwnd)
	if visible == 0 {
		return
	}
	x, y := keycapOverlayLayout(p.x, p.y, p.size, p.keycapW, p.keycapH)
	p.keycapX, p.keycapY = x, y
	procSetWindowPos.Call(p.keycapHwnd, ^uintptr(0), uintptr(x), uintptr(y),
		uintptr(p.keycapW), uintptr(p.keycapH), swpNoActivate)
}

// hideKeycapOverlay 隐藏键帽窗口并清理尺寸记录。
func (p *petWindow) hideKeycapOverlay() {
	if p.keycapHwnd != 0 {
		procShowWindow.Call(p.keycapHwnd, swHide)
	}
	p.keycapW = 0
	p.keycapH = 0
}

// clearKeycapOverlay 清空叠加层并隐藏窗口。
func (p *petWindow) clearKeycapOverlay() {
	if p.keycapOverlay != nil {
		p.keycapOverlay.clear()
	}
	p.hideKeycapOverlay()
}

// handleKeycapMessage 处理键盘钩子投递的按键：节流、渲染键帽并加入叠加层。
func (p *petWindow) handleKeycapMessage(vk, modifiers uint32) {
	if p.behavior == nil || p.keycapOverlay == nil {
		return
	}
	if !keycapRender.hasVK(vk) {
		return
	}
	nowMS := nowMillis()
	event, ok := p.behavior.OnKeyDown(nowMS, vk, modifiers)
	if !ok {
		return
	}
	thumb := keycapThumbForPet(p.size)
	frame := keycapRender.frameFor(event.vk, event.modifiers, thumb)
	if frame == nil {
		return
	}
	p.keycapOverlay.push(frame, event.vk, event.modifiers, nowMS)
	p.renderKeycapOverlay()
}

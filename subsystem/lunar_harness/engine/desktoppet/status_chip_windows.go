//go:build windows

package desktoppet

// status_chip_windows.go 状态文字分层胶囊窗口的创建、渲染、定位与窗口过程。

import (
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

// ==== 状态文字窗口（分层圆角胶囊，与输入条 / 设置面板同一套玻璃质感） ====

// statusFontCandidates 状态文字与面板共用的字体候选。
var statusFontCandidates = []string{"Microsoft YaHei UI", "Segoe UI", "Arial"}

// registerStatusClass 注册状态文字窗口类。
func registerStatusClass() error {
	petMu.Lock()
	defer petMu.Unlock()
	if statusClassAtom != 0 {
		return nil
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString(statusClassName)
	statusWndProcCallback = syscall.NewCallback(statusWndProc)
	cls := wndClassEx{
		lpfnWndProc:   statusWndProcCallback,
		hInstance:     hInstance,
		lpszClassName: className,
	}
	cls.cbSize = uint32(unsafe.Sizeof(cls))
	atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&cls)))
	if atom == 0 {
		return fmt.Errorf("注册状态文字窗口类失败: %v", callErr)
	}
	statusClassAtom = atom
	return nil
}

// ensureStatusWindow 创建状态文字窗口（分层逐像素 alpha、点击穿透、不抢焦点）。
func (p *petWindow) ensureStatusWindow() bool {
	if p.statusHwnd != 0 {
		return true
	}
	if err := registerStatusClass(); err != nil {
		return false
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString(statusClassName)
	title, _ := syscall.UTF16PtrFromString(statusWindowTitle)
	hwnd, _, _ := procCreateWindowExW.Call(
		uintptr(wsExLayered|wsExTopmost|wsExToolWindow|wsExNoActivate|wsExTransparent),
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		uintptr(wsPopup),
		0, 0, 80, statusChipHeight, 0, 0, hInstance, 0,
	)
	if hwnd == 0 {
		return false
	}
	p.statusHwnd = hwnd
	p.statusLabel = 0
	return true
}

// renderStatusChipPixels 绘制抗锯齿状态胶囊（深色底 + 浅蓝文字 + 生命绿指示点）。
func renderStatusChipPixels(text string, width, height int) []byte {
	canvas, err := newGdiCanvas(width, height)
	if err != nil {
		return nil
	}
	radius := float64(height) / 2
	// 深色半透明胶囊 + 轻描边
	canvas.fillRoundRect(0.5, 0.5, float64(width)-1, float64(height)-1, radius-0.5,
		argbColor(236, uiBgRed, uiBgGreen, uiBgBlue))
	canvas.strokeRoundRect(0.5, 0.5, float64(width)-1, float64(height)-1, radius-0.5, 1,
		argbColor(84, statusFontRed, statusFontGreen, statusFontBlue))
	// 左侧呼吸感指示点（柔光 + 亮点）
	dotX := 13.0
	dotY := float64(height) / 2
	canvas.fillCircle(dotX, dotY, 5.2, argbColor(56, 123, 216, 143))
	canvas.fillCircle(dotX, dotY, 2.9, argbColor(255, 123, 216, 143))
	family := sharedFontFamily(statusFontCandidates...)
	canvas.drawText(family, false, 12.5, text,
		argbColor(255, statusFontRed, statusFontGreen, statusFontBlue),
		21, dotY, alignNear, alignCenter)
	return premultiplyBGRA(canvas.finish())
}

// showStatus 显示状态文字并把它放到人物头顶。
func (p *petWindow) showStatus(text string) {
	if strings.TrimSpace(text) == "" {
		p.hideStatus()
		return
	}
	if !p.ensureStatusWindow() {
		return
	}
	// 同一段文字已绘制时只跟随位置，不每拍重测文本、重绘分层窗口。
	if p.statusText == text && p.statusPainted == text {
		p.positionStatus()
		return
	}
	textW, _ := measureTextGdi(statusFontCandidates, false, 12.5, text)
	width := 21 + int(textW+0.5) + 15
	if width < statusChipMinW {
		width = statusChipMinW
	}
	pixels := renderStatusChipPixels(text, width, statusChipHeight)
	if pixels == nil {
		return
	}
	p.statusText = text
	p.statusPainted = text
	p.statusWidth = width
	p.statusHeight = statusChipHeight
	p.positionStatus()
	updateLayeredARGB(p.statusHwnd, p.statusX(), p.statusY(), width, statusChipHeight, pixels)
	procShowWindow.Call(p.statusHwnd, swShowNoActivate)
}

// hideStatus 收起状态文字。
func (p *petWindow) hideStatus() {
	p.statusText = ""
	p.statusPainted = ""
	if p.statusHwnd != 0 {
		procShowWindow.Call(p.statusHwnd, swHide)
	}
}

// statusX / statusY 状态文字在人物头顶的屏幕坐标（越界时放到脚下）。
func (p *petWindow) statusX() int {
	x := p.x + (p.size-p.statusWidth)/2
	if x < 4 {
		x = 4
	}
	screenW := int(systemMetric(smCxScreen))
	if x+p.statusWidth > screenW-4 {
		x = screenW - p.statusWidth - 4
	}
	return x
}

func (p *petWindow) statusY() int {
	y := p.y - p.statusHeight - 6
	if y < 4 {
		y = p.y + p.size + 6
	}
	return y
}

// positionStatus 人物移动后同步状态文字位置。
func (p *petWindow) positionStatus() {
	if p.statusHwnd == 0 || p.statusWidth == 0 {
		return
	}
	procSetWindowPos.Call(p.statusHwnd, ^uintptr(0), uintptr(p.statusX()), uintptr(p.statusY()),
		uintptr(p.statusWidth), uintptr(p.statusHeight), swpNoActivate)
}

// statusWndProc 状态文字窗口过程：仅处理关闭消息。
func statusWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	pet := lookupPet()
	if pet != nil && pet.statusHwnd == hwnd && msg == wmClose {
		pet.hideStatus()
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

//go:build windows

package desktoppet

// input_proc_windows.go 输入条背景层/输入层窗口过程与文本绘制辅助。

import (
	"syscall"
	"unsafe"
)

// inputBgWndProc 背景层窗口过程：窗口类不能注册空过程，这里全部交给默认处理。
func inputBgWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

// inputWndProc 输入层窗口过程：只保留输入框配色与发送键点击。
func inputWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	pet := lookupPet()
	if pet == nil || pet.inputHwnd != hwnd {
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	}
	switch msg {
	case wmClose:
		pet.hideInput()
		return 0
	case wmCtlColorEdit:
		// 背景使用色键，整块透出下层胶囊，只保留深色文字
		setTextColor(wParam, rgb(uiFgRed, uiFgGreen, uiFgBlue))
		setBkColor(wParam, inputKeyColor())
		return inputBgBrush
	case wmLButtonDown:
		x, y := mousePoint(lParam)
		if pet.hitSendButton(x, y) {
			pet.inputPressed = true
			pet.refreshInputGlass()
			return 0
		}
		procSetFocus.Call(pet.inputEdit)
	case wmLButtonUp:
		if !pet.inputPressed {
			break
		}
		pet.inputPressed = false
		pet.refreshInputGlass()
		x, y := mousePoint(lParam)
		if pet.hitSendButton(x, y) {
			pet.submitInput()
		}
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

// mousePoint 拆出鼠标消息坐标（lParam 低/高 16 位为有符号坐标）。
func mousePoint(lParam uintptr) (int, int) {
	return int(int16(lParam & 0xFFFF)), int(int16((lParam >> 16) & 0xFFFF))
}

// inputEditProc 输入框子类化：Enter 发送，Esc 收起。
func inputEditProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	if msg == wmKeyDown {
		pet := lookupPet()
		if pet != nil && pet.inputEdit == hwnd {
			switch wParam {
			case vkReturn:
				pet.submitInput()
				return 0
			case vkEscape:
				pet.hideInput()
				return 0
			}
		}
	}
	ret, _, _ := procCallWindowProcW.Call(inputEditOldProc, hwnd, uintptr(msg), wParam, lParam)
	return ret
}

// getWindowText 读取控件文本（完整返回，不做截断）。
func getWindowText(hwnd uintptr) string {
	length, _, _ := procGetWindowTextLength.Call(hwnd)
	if int32(length) <= 0 {
		return ""
	}
	buf := make([]uint16, int(length)+1)
	procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf)
}

// setWindowText 覆盖控件文本。
func setWindowText(hwnd uintptr, text string) {
	ptr, _ := syscall.UTF16PtrFromString(text)
	procSetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(ptr)))
}

// rgb 组装 COLORREF。
func rgb(r, g, b int) uintptr {
	return uintptr(uint32(r) | uint32(g)<<8 | uint32(b)<<16)
}

// inputKeyColor 输入层的色键颜色：与胶囊底色相同，文字抗锯齿边缘因此不会发黑发紫。
func inputKeyColor() uintptr {
	return rgb(inputBgRed, inputBgGreen, inputBgBlue)
}

// ensureUIFont 创建输入条与状态文字共用的字体（只创建一次）。
func ensureUIFont() {
	if uiFont != 0 {
		return
	}
	face, _ := syscall.UTF16PtrFromString("Microsoft YaHei UI")
	height := -uiFontHeight
	uiFont, _, _ = procCreateFontW.Call(
		uintptr(height), 0, 0, 0, uiFontWeight, 0, 0, 0,
		uiCharSet, 0, 0, uiFontQuality, 0, uintptr(unsafe.Pointer(face)),
	)
}

// setTextColor 设置 HDC 文本颜色。
func setTextColor(hdc uintptr, color uintptr) {
	procSetTextColor.Call(hdc, color)
}

// setBkColor 设置 HDC 背景颜色。
func setBkColor(hdc uintptr, color uintptr) {
	procSetBkColor.Call(hdc, color)
}

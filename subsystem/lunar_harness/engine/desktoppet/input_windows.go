//go:build windows

package desktoppet

// input_windows.go 悬浮精灵的输入条：原生 EDIT + 发送按钮，跟随人物移动。
//
// 分层窗口（UpdateLayeredWindow）无法承载子控件，因此输入条用独立的
// 非分层置顶窗口，中文输入法可直接工作；按 Enter 发送，Esc 收起。

import (
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

const (
	swShow        = 5
	swpNoActivate = 0x0010
	swpShowWindow = 0x0040
)

// inputVisible 输入条是否正在显示。
func (p *petWindow) inputVisible() bool {
	if p.inputHwnd == 0 {
		return false
	}
	visible, _, _ := procIsWindowVisible.Call(p.inputHwnd)
	return visible != 0
}

// toggleInput 右键菜单「文本对话」：显示 / 收起输入条。
func (p *petWindow) toggleInput() {
	if p.inputVisible() {
		p.hideInput()
		return
	}
	p.showInput()
}

// showInput 显示输入条并把焦点交给输入框。
func (p *petWindow) showInput() {
	if p.inputHwnd == 0 {
		if err := p.createInputBar(); err != nil {
			return
		}
	}
	p.layoutInputBar()
	procShowWindow.Call(p.inputHwnd, swShow)
	procSetForegroundWindow.Call(p.inputHwnd)
	procSetFocus.Call(p.inputEdit)
}

// hideInput 收起输入条。
func (p *petWindow) hideInput() {
	if p.inputHwnd != 0 {
		procShowWindow.Call(p.inputHwnd, swHide)
	}
}

// registerInputClass 注册输入条窗口类（字体与背景画刷只创建一次）。
func registerInputClass() error {
	petMu.Lock()
	defer petMu.Unlock()
	if inputClassAtom != 0 {
		return nil
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString(inputClassName)
	ensureUIFont()
	inputBrush, _, _ = procCreateSolidBrush.Call(rgb(uiBgRed, uiBgGreen, uiBgBlue))
	inputWndProcCallback = syscall.NewCallback(inputWndProc)

	cls := wndClassEx{
		lpfnWndProc:   inputWndProcCallback,
		hInstance:     hInstance,
		hbrBackground: inputBrush,
		lpszClassName: className,
	}
	cls.cbSize = uint32(unsafe.Sizeof(cls))
	atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&cls)))
	if atom == 0 {
		return fmt.Errorf("注册输入条窗口类失败: %v", callErr)
	}
	inputClassAtom = atom
	return nil
}

// createInputBar 创建输入条窗口与子控件。
func (p *petWindow) createInputBar() error {
	if p.inputHwnd != 0 {
		return nil
	}
	if err := registerInputClass(); err != nil {
		return err
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString(inputClassName)
	title, _ := syscall.UTF16PtrFromString(inputWindowTitle)
	width := p.inputWidth()
	hwnd, _, callErr := procCreateWindowExW.Call(
		uintptr(wsExTopmost|wsExToolWindow),
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		uintptr(wsPopup),
		0, 0, uintptr(width), uintptr(inputHeight),
		0, 0, hInstance, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("创建输入条窗口失败: %v", callErr)
	}

	editClass, _ := syscall.UTF16PtrFromString("EDIT")
	edit, _, _ := procCreateWindowExW.Call(0,
		uintptr(unsafe.Pointer(editClass)), 0,
		uintptr(wsChild|wsVisible|wsTabStop|esAutoHScroll),
		0, 0, 0, 0, hwnd, inputEditID, hInstance, 0)

	buttonClass, _ := syscall.UTF16PtrFromString("BUTTON")
	buttonText, _ := syscall.UTF16PtrFromString("发送")
	button, _, _ := procCreateWindowExW.Call(0,
		uintptr(unsafe.Pointer(buttonClass)),
		uintptr(unsafe.Pointer(buttonText)),
		uintptr(wsChild|wsVisible|wsTabStop|bsOwnerDraw),
		0, 0, 0, 0, hwnd, inputSendID, hInstance, 0)
	if edit == 0 || button == 0 {
		procDestroyWindow.Call(hwnd)
		return fmt.Errorf("创建输入条子控件失败")
	}

	procSendMessageW.Call(edit, wmSetFont, uiFont, 1)
	procSendMessageW.Call(button, wmSetFont, uiFont, 1)
	cue, _ := syscall.UTF16PtrFromString("输入消息…")
	procSendMessageW.Call(edit, emSetCueBanner, 1, uintptr(unsafe.Pointer(cue)))
	if inputEditCallback == 0 {
		inputEditCallback = syscall.NewCallback(inputEditProc)
	}
	if old, _, _ := procSetWindowLongPtrW.Call(edit, ^uintptr(3), inputEditCallback); old != 0 {
		inputEditOldProc = old
	}

	p.inputHwnd = hwnd
	p.inputEdit = edit
	p.inputSend = button
	p.applyInputRegion()
	return nil
}

// inputWidth 输入条宽度：随人物尺寸加宽，保证输入框可用。
func (p *petWindow) inputWidth() int {
	width := p.size + 120
	if width < inputMinWidth {
		width = inputMinWidth
	}
	return width
}

// layoutInputBar 重新计算输入条与子控件的位置（不改变显示状态）。
func (p *petWindow) layoutInputBar() {
	if p.inputHwnd == 0 {
		return
	}
	width := p.inputWidth()
	x := p.x + (p.size-width)/2
	y := p.y + p.size + 8
	screenW := int(systemMetric(smCxScreen))
	screenH := int(systemMetric(smCyScreen))
	if y+inputHeight > screenH-8 {
		y = p.y - inputHeight - 8
	}
	if y < 8 {
		y = 8
	}
	if x < 8 {
		x = 8
	}
	if x+width > screenW-8 {
		x = screenW - width - 8
	}

	editWidth := width - inputPadX*2 - inputSendWidth - 8
	if editWidth < 60 {
		editWidth = 60
	}
	procMoveWindow.Call(p.inputEdit, uintptr(inputPadX), inputFieldTop, uintptr(editWidth), inputFieldHeight, 1)
	procMoveWindow.Call(p.inputSend, uintptr(inputPadX+editWidth+8), inputFieldTop, inputSendWidth, inputFieldHeight, 1)
	procSetWindowPos.Call(p.inputHwnd, ^uintptr(0), uintptr(x), uintptr(y),
		uintptr(width), uintptr(inputHeight), swpNoActivate)
	p.applyInputRegion()
}

// applyInputRegion 把输入条裁剪成圆角矩形，与前端圆角风格保持一致。
func (p *petWindow) applyInputRegion() {
	if p.inputHwnd == 0 {
		return
	}
	region, _, _ := procCreateRoundRectRgn.Call(0, 0,
		uintptr(p.inputWidth()+1), uintptr(inputHeight+1), inputCorner, inputCorner)
	if region != 0 {
		// SetWindowRgn 接管区域所有权，不需要再 DeleteObject
		procSetWindowRgn.Call(p.inputHwnd, region, 1)
	}
}

// drawSendButton 自绘发送按钮：强调色圆角矩形 + 白色文字。
func (p *petWindow) drawSendButton(item *drawItemStruct) {
	if item == nil || item.hdc == 0 {
		return
	}
	hdc := item.hdc
	// 先铺输入条底色，保证圆角外侧与输入条一致
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&item.rcItem)), inputBrush)

	red, green, blue := sendRed, sendGreen, sendBlue
	if item.itemState&odsSelected != 0 {
		red, green, blue = sendPressRed, sendPressGreen, sendPressBlue
	}
	brush, _, _ := procCreateSolidBrush.Call(rgb(red, green, blue))
	if brush == 0 {
		return
	}
	oldBrush, _, _ := procSelectObject.Call(hdc, brush)
	nullPen, _, _ := procGetStockObject.Call(nullPenStock)
	oldPen, _, _ := procSelectObject.Call(hdc, nullPen)
	procRoundRect.Call(hdc,
		uintptr(item.rcItem.left), uintptr(item.rcItem.top),
		uintptr(item.rcItem.right), uintptr(item.rcItem.bottom),
		sendCorner, sendCorner)
	procSelectObject.Call(hdc, oldPen)
	procSelectObject.Call(hdc, oldBrush)
	procDeleteObject.Call(brush)

	procSetBkMode.Call(hdc, transparentBk)
	setTextColor(hdc, rgb(255, 255, 255))
	oldFont, _, _ := procSelectObject.Call(hdc, uiFont)
	text, _ := syscall.UTF16PtrFromString(getWindowText(p.inputSend))
	rect := item.rcItem
	procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(text)), ^uintptr(0),
		uintptr(unsafe.Pointer(&rect)), dtCenter|dtVCenter|dtSingleLine)
	procSelectObject.Call(hdc, oldFont)
}

// positionInputBar 人物移动后同步输入条位置。
func (p *petWindow) positionInputBar() {
	if p.inputHwnd != 0 {
		p.layoutInputBar()
	}
}

// submitInput 读取输入框内容并发送，成功后清空输入框。
func (p *petWindow) submitInput() {
	if p.inputEdit == 0 {
		return
	}
	text := getWindowText(p.inputEdit)
	if strings.TrimSpace(text) == "" {
		return
	}
	setWindowText(p.inputEdit, "")
	go func() {
		_ = sendUserText(text)
	}()
}

// inputWndProc 输入条窗口过程。
func inputWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	pet := lookupPet()
	if pet == nil || pet.inputHwnd != hwnd {
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	}
	switch msg {
	case wmCommand:
		if uint16(wParam&0xFFFF) == inputSendID && uint16(wParam>>16) == bnClicked {
			pet.submitInput()
			return 0
		}
	case wmClose:
		pet.hideInput()
		return 0
	case wmDrawItem:
		item := (*drawItemStruct)(ptrFromUintptr(lParam))
		if item != nil && item.hwndItem == pet.inputSend {
			pet.drawSendButton(item)
			return 1
		}
	case wmCtlColorEdit:
		setTextColor(wParam, rgb(uiFgRed, uiFgGreen, uiFgBlue))
		setBkColor(wParam, rgb(uiBgRed, uiBgGreen, uiBgBlue))
		return inputBrush
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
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

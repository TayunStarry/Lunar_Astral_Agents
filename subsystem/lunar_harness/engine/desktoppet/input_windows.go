//go:build windows

package desktoppet

// input_windows.go 悬浮精灵的输入条：胶囊输入框 + 圆形发送键，跟随人物移动。
//
// 结构分两层：
//   - 背景层（分层窗口，逐像素 alpha）：抗锯齿胶囊与发送键，只负责显示；
//   - 输入层（色键透明窗口）：原生 EDIT 承载中文输入法，只画文字。
//
// 原生窗口区域只有 1 位掩码，直接裁剪圆角必然是锯齿，因此形状改由背景层位图决定。

import (
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

const (
	swShow        = 5
	swpNoSize     = 0x0001
	swpNoMove     = 0x0002
	swpNoActivate = 0x0010
	hwndTop       = 0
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
	procShowWindow.Call(p.inputBgHwnd, swShow)
	procShowWindow.Call(p.inputHwnd, swShow)
	// 背景层始终压在输入层下面
	procSetWindowPos.Call(p.inputBgHwnd, p.inputHwnd, 0, 0, 0, 0,
		uintptr(swpNoSize|swpNoMove|swpNoActivate))
	procSetForegroundWindow.Call(p.inputHwnd)
	procSetFocus.Call(p.inputEdit)
}

// hideInput 收起输入条。
func (p *petWindow) hideInput() {
	if p.inputHwnd != 0 {
		procShowWindow.Call(p.inputHwnd, swHide)
	}
	if p.inputBgHwnd != 0 {
		procShowWindow.Call(p.inputBgHwnd, swHide)
	}
}

// registerInputClasses 注册背景层与输入层窗口类（字体与色键画刷只创建一次）。
func registerInputClasses() error {
	petMu.Lock()
	defer petMu.Unlock()
	if inputClassAtom != 0 && inputBgClassAtom != 0 {
		return nil
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	ensureUIFont()

	if inputBgClassAtom == 0 {
		bgClass, _ := syscall.UTF16PtrFromString(inputBgClassName)
		inputBgWndProcCallback = syscall.NewCallback(inputBgWndProc)
		bgCls := wndClassEx{
			lpfnWndProc:   inputBgWndProcCallback,
			hInstance:     hInstance,
			lpszClassName: bgClass,
		}
		bgCls.cbSize = uint32(unsafe.Sizeof(bgCls))
		atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&bgCls)))
		if atom == 0 {
			return fmt.Errorf("注册输入条背景类失败: %v", callErr)
		}
		inputBgClassAtom = atom
	}

	if inputClassAtom == 0 {
		className, _ := syscall.UTF16PtrFromString(inputClassName)
		inputBgBrush, _, _ = procCreateSolidBrush.Call(inputKeyColor())
		inputWndProcCallback = syscall.NewCallback(inputWndProc)
		cls := wndClassEx{
			lpfnWndProc:   inputWndProcCallback,
			hInstance:     hInstance,
			hbrBackground: inputBgBrush,
			lpszClassName: className,
		}
		cls.cbSize = uint32(unsafe.Sizeof(cls))
		atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&cls)))
		if atom == 0 {
			return fmt.Errorf("注册输入条窗口类失败: %v", callErr)
		}
		inputClassAtom = atom
	}
	return nil
}

// createInputBar 创建背景层、输入层与输入框。
func (p *petWindow) createInputBar() error {
	if p.inputHwnd != 0 {
		return nil
	}
	if err := registerInputClasses(); err != nil {
		return err
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	width := p.inputWidth()
	title, _ := syscall.UTF16PtrFromString(inputWindowTitle)

	// 背景层：只显示位图，点击穿透到输入层
	bgClass, _ := syscall.UTF16PtrFromString(inputBgClassName)
	bgHwnd, _, bgErr := procCreateWindowExW.Call(
		uintptr(wsExTopmost|wsExToolWindow|wsExTransparent|wsExNoActivate|wsExLayered),
		uintptr(unsafe.Pointer(bgClass)),
		uintptr(unsafe.Pointer(title)),
		uintptr(wsPopup),
		0, 0, uintptr(width), uintptr(inputHeight),
		0, 0, hInstance, 0,
	)
	if bgHwnd == 0 {
		return fmt.Errorf("创建输入条背景失败: %v", bgErr)
	}

	// 输入层：整体色键透明，只留下 EDIT 文字与光标
	className, _ := syscall.UTF16PtrFromString(inputClassName)
	hwnd, _, callErr := procCreateWindowExW.Call(
		uintptr(wsExTopmost|wsExToolWindow|wsExLayered),
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		uintptr(wsPopup),
		0, 0, uintptr(width), uintptr(inputHeight),
		0, 0, hInstance, 0,
	)
	if hwnd == 0 {
		procDestroyWindow.Call(bgHwnd)
		return fmt.Errorf("创建输入条窗口失败: %v", callErr)
	}

	editClass, _ := syscall.UTF16PtrFromString("EDIT")
	edit, _, _ := procCreateWindowExW.Call(0,
		uintptr(unsafe.Pointer(editClass)), 0,
		uintptr(wsChild|wsVisible|wsTabStop|esAutoHScroll),
		0, 0, 0, 0, hwnd, inputEditID, hInstance, 0)
	if edit == 0 {
		procDestroyWindow.Call(hwnd)
		procDestroyWindow.Call(bgHwnd)
		return fmt.Errorf("创建输入框失败")
	}

	procSendMessageW.Call(edit, wmSetFont, uiFont, 1)
	cue, _ := syscall.UTF16PtrFromString("说点什么…（@ 可点名）")
	procSendMessageW.Call(edit, emSetCueBanner, 1, uintptr(unsafe.Pointer(cue)))
	if inputEditCallback == 0 {
		inputEditCallback = syscall.NewCallback(inputEditProc)
	}
	if old, _, _ := procSetWindowLongPtrW.Call(edit, ^uintptr(3), inputEditCallback); old != 0 {
		inputEditOldProc = old
	}

	p.inputBgHwnd = bgHwnd
	p.inputHwnd = hwnd
	p.inputEdit = edit
	procSetLayeredWinAttrs.Call(hwnd, inputKeyColor(), 0, lwaColorKey)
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

// inputSendRect 发送键在输入条内的位置（背景层与命中测试共用同一套坐标）。
func inputSendRect(width int) (x, y, sizeValue int) {
	return width - inputPadX - inputSendSize, (inputHeight - inputSendSize) / 2, inputSendSize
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

	editWidth := width - inputPadX*2 - inputSendSize - 10
	if editWidth < 60 {
		editWidth = 60
	}
	procMoveWindow.Call(p.inputEdit, uintptr(inputPadX), inputFieldTop, uintptr(editWidth), inputFieldHeight, 1)
	procSetWindowPos.Call(p.inputHwnd, hwndTop, uintptr(x), uintptr(y),
		uintptr(width), uintptr(inputHeight), swpNoActivate)
	procSetWindowPos.Call(p.inputBgHwnd, p.inputHwnd, uintptr(x), uintptr(y),
		uintptr(width), uintptr(inputHeight), swpNoActivate)

	p.inputX, p.inputY = x, y
	p.renderInputGlass()
}

// refreshInputGlass 重绘背景层（按下态变化时也走这里）。
func (p *petWindow) refreshInputGlass() {
	p.renderInputGlass()
}

// hitSendButton 判断点击是否落在圆形发送键上。
func (p *petWindow) hitSendButton(px, py int) bool {
	bx, by, sizeValue := inputSendRect(p.inputWidth())
	return px >= bx && px < bx+sizeValue && py >= by && py < by+sizeValue
}

// positionInputBar 人物移动后同步输入条位置。
func (p *petWindow) positionInputBar() {
	if p.inputHwnd != 0 {
		p.layoutInputBar()
	}
	p.layoutSizePanel()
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

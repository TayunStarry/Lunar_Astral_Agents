//go:build windows

package desktoppet

// input_windows.go 悬浮精灵输入条：窗口创建、显隐、布局、定位与提交。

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

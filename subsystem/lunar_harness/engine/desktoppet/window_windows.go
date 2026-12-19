//go:build windows

package desktoppet

// window_windows.go 原生透明分层窗口：只绘制人物序列帧，不承载 webview。

import (
	"fmt"
	"image"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

// ==== Win32 动态库与过程 ====
var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	comctl32 = syscall.NewLazyDLL("comctl32.dll")

	procRegisterClassExW      = user32.NewProc("RegisterClassExW")
	procCreateWindowExW       = user32.NewProc("CreateWindowExW")
	procDefWindowProcW        = user32.NewProc("DefWindowProcW")
	procDestroyWindow         = user32.NewProc("DestroyWindow")
	procPostMessageW          = user32.NewProc("PostMessageW")
	procPostQuitMessage       = user32.NewProc("PostQuitMessage")
	procGetMessageW           = user32.NewProc("GetMessageW")
	procTranslateMessage      = user32.NewProc("TranslateMessage")
	procDispatchMessageW      = user32.NewProc("DispatchMessageW")
	procShowWindow            = user32.NewProc("ShowWindow")
	procSetTimer              = user32.NewProc("SetTimer")
	procKillTimer             = user32.NewProc("KillTimer")
	procSetWindowPos          = user32.NewProc("SetWindowPos")
	procGetCursorPos          = user32.NewProc("GetCursorPos")
	procSetCapture            = user32.NewProc("SetCapture")
	procReleaseCapture        = user32.NewProc("ReleaseCapture")
	procUpdateLayeredWin      = user32.NewProc("UpdateLayeredWindow")
	procGetDC                 = user32.NewProc("GetDC")
	procReleaseDC             = user32.NewProc("ReleaseDC")
	procGetSystemMetrics      = user32.NewProc("GetSystemMetrics")
	procCreatePopupMenu       = user32.NewProc("CreatePopupMenu")
	procAppendMenuW           = user32.NewProc("AppendMenuW")
	procDestroyMenu           = user32.NewProc("DestroyMenu")
	procTrackPopupMenu        = user32.NewProc("TrackPopupMenu")
	procSetForegroundWindow   = user32.NewProc("SetForegroundWindow")
	procSetFocus              = user32.NewProc("SetFocus")
	procIsWindowVisible       = user32.NewProc("IsWindowVisible")
	procSetWindowLongPtrW     = user32.NewProc("SetWindowLongPtrW")
	procCallWindowProcW       = user32.NewProc("CallWindowProcW")
	procGetWindowTextLength   = user32.NewProc("GetWindowTextLengthW")
	procGetWindowTextW        = user32.NewProc("GetWindowTextW")
	procSetWindowTextW        = user32.NewProc("SetWindowTextW")
	procSendMessageW          = user32.NewProc("SendMessageW")
	procMoveWindow            = user32.NewProc("MoveWindow")
	procFillRect              = user32.NewProc("FillRect")
	procSetWindowRgn          = user32.NewProc("SetWindowRgn")
	procSetLayeredWinAttrs    = user32.NewProc("SetLayeredWindowAttributes")
	procSystemParametersInfoW = user32.NewProc("SystemParametersInfoW")

	procCreateCompatibleDC = gdi32.NewProc("CreateCompatibleDC")
	procCreateDIBSection   = gdi32.NewProc("CreateDIBSection")
	procSelectObject       = gdi32.NewProc("SelectObject")
	procDeleteObject       = gdi32.NewProc("DeleteObject")
	procDeleteDC           = gdi32.NewProc("DeleteDC")
	procCreateFontW        = gdi32.NewProc("CreateFontW")
	procCreateSolidBrush   = gdi32.NewProc("CreateSolidBrush")
	procSetTextColor       = gdi32.NewProc("SetTextColor")
	procSetBkColor         = gdi32.NewProc("SetBkColor")
	procTextExtentPoint32W = gdi32.NewProc("GetTextExtentPoint32W")

	procGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
	// 尺寸滑块使用 IE 公共控件里的 trackbar
	procInitCommonControlsEx = comctl32.NewProc("InitCommonControlsEx")
)

// ==== Win32 常量 ====
const (
	wmDestroy        = 0x0002
	wmClose          = 0x0010
	wmEraseBkgnd     = 0x0014
	wmSetFont        = 0x0030
	wmKeyDown        = 0x0100
	wmCommand        = 0x0111
	wmTimer          = 0x0113
	wmCtlColorEdit   = 0x0133
	wmCtlColorStatic = 0x0138
	wmMouseMove      = 0x0200
	wmLButtonDown    = 0x0201
	wmLButtonUp      = 0x0202
	wmLButtonDblClk  = 0x0203
	wmRButtonUp      = 0x0205
	wmHScroll        = 0x0114
	emSetCueBanner   = 0x1501
	csDblClks        = 0x0008
	htClient         = 1

	wsPopup     = 0x80000000
	wsChild     = 0x40000000
	wsVisible   = 0x10000000
	wsTabStop   = 0x00010000
	wsExLayered = 0x00080000

	esAutoHScroll = 0x0080
	ssCenter      = 0x00000001
	ssNoPrefix    = 0x00000080
	ssCenterImage = 0x00000200

	bnClicked = 0

	// trackbar 消息与样式
	tbmGetPos     = 0x0400
	tbmSetPos     = 0x0405
	tbmSetRange   = 0x0406
	tbsHorz       = 0x0000
	tbsNoTicks    = 0x0010
	iccBarClasses = 0x0004

	// 发送按钮配色（与前端强调色一致）
	sendRed        = 0
	sendGreen      = 153
	sendBlue       = 255
	sendPressRed   = 0
	sendPressGreen = 135
	sendPressBlue  = 224

	vkReturn = 0x0D
	vkEscape = 0x1B

	// 输入条字体与配色（白色磨砂：深色文字 + 浅色兜底底）
	uiFontHeight  = 15
	uiFontWeight  = 400
	uiCharSet     = 1 // DEFAULT_CHARSET
	uiFontQuality = 5
	uiFgRed       = 31
	uiFgGreen     = 35
	uiFgBlue      = 41
	// 状态文字胶囊的深色底
	uiBgRed   = 27
	uiBgGreen = 39
	uiBgBlue  = 51
	// 输入条底色与不透明度：白色半透明的磨砂观感
	inputBgRed   = 247
	inputBgGreen = 248
	inputBgBlue  = 250
	inputAlpha   = 232
	lwaAlpha     = 2
	lwaColorKey  = 1

	wsExTopmost     = 0x00000008
	wsExToolWindow  = 0x00000080
	wsExTransparent = 0x00000020
	wsExNoActivate  = 0x08000000

	swShowNoActivate = 4
	swHide           = 0
	ulwAlpha         = 0x00000002
	acSrcOver        = 0
	acSrcAlpha       = 1
	dibRGBColors     = 0

	smCxScreen     = 0
	smCyScreen     = 1
	spiGetWorkArea = 0x0030
)

const (
	mfString    = 0x00000000
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmReturnCmd   = 0x0100

	menuResize  = 1
	menuChat    = 4
	menuClose   = 5
	menuText    = 6
	menuVoice   = 7
	menuCapture = 8
)

// ==== Win32 结构 ====
type wndClassEx struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type message struct {
	hwnd    uintptr
	message uint32
	_       uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
	_       uint32
}

type point struct {
	x int32
	y int32
}

type size struct {
	cx int32
	cy int32
}

// winRect Win32 RECT。
type winRect struct {
	left   int32
	top    int32
	right  int32
	bottom int32
}

// drawItemStruct Win32 DRAWITEMSTRUCT（owner-draw 绘制参数）。
type drawItemStruct struct {
	ctlType    uint32
	ctlID      uint32
	itemID     uint32
	itemAction uint32
	itemState  uint32
	_          uint32
	hwndItem   uintptr
	hdc        uintptr
	rcItem     winRect
	itemData   uintptr
}

type blendFunction struct {
	blendOp             byte
	blendFlags          byte
	sourceConstantAlpha byte
	alphaFormat         byte
}

// initCommonControlsEx InitCommonControlsEx 的入参。
type initCommonControlsEx struct {
	size uint32
	icc  uint32
}

type bitmapInfoHeader struct {
	biSize          uint32
	biWidth         int32
	biHeight        int32
	biPlanes        uint16
	biBitCount      uint16
	biCompression   uint32
	biSizeImage     uint32
	biXPelsPerMeter int32
	biYPelsPerMeter int32
	biClrUsed       uint32
	biClrImportant  uint32
}

type bitmapInfo struct {
	bmiHeader bitmapInfoHeader
	bmiColors [1]uint32
}

// ==== 生命周期 ====

// Open 打开桌面悬浮精灵；已打开时只把现有窗口置前。
func Open(opts Options) error {
	petMu.Lock()
	if activePet != nil {
		pet := activePet
		petMu.Unlock()
		pet.bringToFront()
		return nil
	}
	petMu.Unlock()

	sizeValue := opts.Size
	if sizeValue <= 0 {
		sizeValue = loadSavedPetSize()
	}
	if sizeValue <= 0 {
		sizeValue = defaultPetSize
	}
	sizeValue = clampPetSize(sizeValue)

	created := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		pet, err := createPetWindow(sizeValue, opts.OnOpenChat)
		if err != nil {
			created <- err
			return
		}
		petMu.Lock()
		activePet = pet
		petMu.Unlock()
		created <- nil

		pet.messageLoop()

		petMu.Lock()
		if activePet == pet {
			activePet = nil
		}
		petMu.Unlock()
		pet.release()
	}()
	return <-created
}

// IsOpen 悬浮精灵是否已打开。
func IsOpen() bool {
	petMu.Lock()
	defer petMu.Unlock()
	return activePet != nil
}

// Close 关闭悬浮精灵（跨线程投递 WM_CLOSE，由窗口线程销毁）。
func Close() {
	if pet := lookupPet(); pet != nil {
		procPostMessageW.Call(pet.hwnd, wmClose, 0, 0)
	}
}

func lookupPet() *petWindow {
	petMu.Lock()
	defer petMu.Unlock()
	return activePet
}

func (p *petWindow) bringToFront() {
	procSetWindowPos.Call(p.hwnd, ^uintptr(0), uintptr(p.x), uintptr(p.y), uintptr(p.size), uintptr(p.size),
		uintptr(0x0001|0x0010)) // NOSIZE | NOACTIVATE
}

// shutdown 销毁宠物窗口时的统一清理：
// 无论从右键菜单、Close() 还是系统销毁进入，都必须带走输入条 / 状态文字 / 语音 / 状态长连接。
func (p *petWindow) shutdown() {
	petMu.Lock()
	if activePet == p {
		activePet = nil
	}
	petMu.Unlock()
	stopVoiceForPet(p)
	p.stopAgentChannel()
	p.stopPetTTSPlayer()
	// 输入条 / 状态胶囊 / 设置面板 / 键帽叠加层清理
	uninstallKeyboardHook()
	p.clearKeycapOverlay()
	if p.statusHwnd != 0 {
		procDestroyWindow.Call(p.statusHwnd)
		p.statusHwnd = 0
		p.statusLabel = 0
	}
	if p.keycapHwnd != 0 {
		procDestroyWindow.Call(p.keycapHwnd)
		p.keycapHwnd = 0
	}
	if p.inputHwnd != 0 {
		procDestroyWindow.Call(p.inputHwnd)
		p.inputHwnd = 0
		p.inputEdit = 0
	}
	if p.inputBgHwnd != 0 {
		procDestroyWindow.Call(p.inputBgHwnd)
		p.inputBgHwnd = 0
	}
	if p.sizeHwnd != 0 {
		procDestroyWindow.Call(p.sizeHwnd)
		p.sizeHwnd = 0
		p.sizeTrack = 0
	}
	if p.effects != nil {
		p.effects.reset()
	}
	savePetSize(p.size)
	p.release()
}

// postState 后台协程把状态同步到窗口线程。
func (p *petWindow) postState(state int) {
	if p.hwnd != 0 {
		procPostMessageW.Call(p.hwnd, wmPetState, uintptr(state), 0)
	}
}

// captureScreen 截屏：先隐藏悬浮精灵与输入条，截完再恢复（避免把自己截进去）。
func (p *petWindow) captureScreen() {
	p.CancelBehaviorForInterrupt()
	p.inputWasVisible = p.inputVisible()
	procShowWindow.Call(p.hwnd, swHide)
	if p.inputHwnd != 0 {
		procShowWindow.Call(p.inputHwnd, swHide)
	}
	if p.inputBgHwnd != 0 {
		procShowWindow.Call(p.inputBgHwnd, swHide)
	}
	go func() {
		time.Sleep(captureHideDelayMS * time.Millisecond)
		_ = captureAndSendScreenshot()
		p.postState(petStateRestore)
		p.postState(petStateScreenshot)
	}()
}

// applyState 在窗口线程应用语音 / 截图等临时状态（优先于智能体状态）。
func (p *petWindow) applyState(state int) {
	switch state {
	case petStateWaiting:
		p.overrideFrame = waitingFrame
		p.overrideUntil = time.Time{}
		p.overrideAgent = false
		p.walking = false
		p.setVoiceLabel("等待回应")
		p.setFrame(waitingFrame)
	case petStateVoiceListening:
		p.setVoiceLabel("聆听中")
	case petStateVoiceCapturing:
		p.setVoiceLabel("录音中")
	case petStateVoiceIdle:
		p.setVoiceLabel("")
	case petStateScreenshot:
		p.overrideFrame = screenshotFrame
		p.overrideUntil = time.Now().Add(screenshotFeedbackMS * time.Millisecond)
		p.overrideAgent = false
		p.setFrame(screenshotFrame)
	case petStateRestore:
		procShowWindow.Call(p.hwnd, swShowNoActivate)
		if p.inputWasVisible {
			p.showInput()
		}
		p.inputWasVisible = false
		p.resumeVisual()
	case petStateVoiceFailure:
		p.setVoiceLabel("")
		p.resumeVisual()
	case petStateIdle:
		p.resumeVisual()
	default:
		p.resumeVisual()
	}
}

// ==== 创建窗口 ====

func createPetWindow(sizeValue int, onOpenChat func()) (*petWindow, error) {
	if err := registerPetClass(); err != nil {
		return nil, err
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString(petClassName)
	title, _ := syscall.UTF16PtrFromString(petWindowTitle)

	screenW := int(systemMetric(smCxScreen))
	screenH := int(systemMetric(smCyScreen))
	x := (screenW - sizeValue) / 2
	y := screenH - sizeValue - 120
	x, y = clampPetPosition(x, y, sizeValue)

	hwnd, _, callErr := procCreateWindowExW.Call(
		uintptr(wsExLayered|wsExTopmost|wsExToolWindow|wsExNoActivate),
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		uintptr(wsPopup),
		uintptr(x), uintptr(y), uintptr(sizeValue), uintptr(sizeValue),
		0, 0, hInstance, 0,
	)
	if hwnd == 0 {
		return nil, fmt.Errorf("创建悬浮精灵窗口失败: %v", callErr)
	}

	behaviorConfig := defaultPetBehaviorConfig()
	behaviorConfig.seed = time.Now().UnixNano()
	pet := &petWindow{
		hwnd:           hwnd,
		size:           sizeValue,
		x:              x,
		y:              y,
		onOpenChat:     onOpenChat,
		idleView:       0,
		currentFrame:   "",
		behavior:       newPetBehaviorController(behaviorConfig),
		keycapOverlay:  newKeycapOverlay(),
		effects:        newPetEffectSystem(),
		tickIntervalMS: tickIntervalMS,
		chaseDirIdx:    -1,
	}
	pet.initSurface()
	procSetTimer.Call(hwnd, 1, uintptr(tickIntervalMS), 0)
	procShowWindow.Call(hwnd, swShowNoActivate)
	pet.setFrame(idleViews[0].frame)
	pet.startAgentChannel()
	pet.startPetTTSPlayer()
	return pet, nil
}

func registerPetClass() error {
	petMu.Lock()
	defer petMu.Unlock()
	if petClassAtom != 0 {
		return nil
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString(petClassName)
	petWndProcCallback = syscall.NewCallback(petWndProc)

	cls := wndClassEx{
		style:         csDblClks,
		lpfnWndProc:   petWndProcCallback,
		hInstance:     hInstance,
		lpszClassName: className,
	}
	cls.cbSize = uint32(unsafe.Sizeof(cls))
	atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&cls)))
	if atom == 0 {
		return fmt.Errorf("注册悬浮精灵窗口类失败: %v", callErr)
	}
	petClassAtom = atom
	return nil
}

// ==== 分层窗口绘制 ====

func (p *petWindow) initSurface() {
	if p.hdcMem != 0 {
		p.releaseSurface()
	}
	screenDC, _, _ := procGetDC.Call(0)
	hdcMem, _, _ := procCreateCompatibleDC.Call(screenDC)
	procReleaseDC.Call(0, screenDC)

	bmi := bitmapInfo{}
	bmi.bmiHeader.biSize = uint32(unsafe.Sizeof(bmi.bmiHeader))
	bmi.bmiHeader.biWidth = int32(p.size)
	bmi.bmiHeader.biHeight = -int32(p.size) // 自上而下
	bmi.bmiHeader.biPlanes = 1
	bmi.bmiHeader.biBitCount = 32
	bmi.bmiHeader.biCompression = 0 // BI_RGB

	var bits unsafe.Pointer
	hbmp, _, _ := procCreateDIBSection.Call(hdcMem, uintptr(unsafe.Pointer(&bmi)), dibRGBColors,
		uintptr(unsafe.Pointer(&bits)), 0, 0)
	oldBitmap, _, _ := procSelectObject.Call(hdcMem, hbmp)

	p.hdcMem = hdcMem
	p.hbmp = hbmp
	p.bits = bits
	p.oldBitmap = oldBitmap
}

func (p *petWindow) releaseSurface() {
	if p.hdcMem != 0 {
		if p.oldBitmap != 0 {
			procSelectObject.Call(p.hdcMem, p.oldBitmap)
		}
		if p.hbmp != 0 {
			procDeleteObject.Call(p.hbmp)
		}
		procDeleteDC.Call(p.hdcMem)
	}
	p.hdcMem = 0
	p.hbmp = 0
	p.bits = nil
	p.oldBitmap = 0
}

func (p *petWindow) release() {
	if p.hwnd != 0 {
		procKillTimer.Call(p.hwnd, 1)
	}
	p.releaseSurface()
}

// setFrame 切换并绘制一帧；帧名相同则跳过。
func (p *petWindow) setFrame(name string) {
	if name == "" || name == p.currentFrame {
		return
	}
	img, err := loadPetFrame(name, p.size)
	if err != nil {
		return
	}
	p.currentFrame = name
	p.blit(img)
}

// blit 把缩放后的 RGBA 图像写入分层窗口表面（预乘 BGRA），并叠加当前交互动效。
func (p *petWindow) blit(img *image.RGBA) {
	p.blitAt(img, nowMillis())
}

// redrawCurrentFrame 按当前帧重绘一次（粒子动效 / 尺寸变化时使用）。
func (p *petWindow) redrawCurrentFrame(nowMS int64) {
	name := p.currentFrame
	if name == "" {
		name = idleViews[p.idleView].frame
	}
	img, err := loadPetFrame(name, p.size)
	if err != nil {
		return
	}
	p.currentFrame = name
	if p.bits == nil {
		p.initSurface()
	}
	if p.bits == nil {
		return
	}
	p.blitAt(img, nowMS)
}

// blitAt 在指定时间点重绘（粒子按 nowMS 采样）。
func (p *petWindow) blitAt(img *image.RGBA, nowMS int64) {
	if p.bits == nil {
		p.initSurface()
		if p.bits == nil {
			return
		}
	}
	sizeValue := p.size
	buf := unsafe.Slice((*byte)(p.bits), sizeValue*sizeValue*4)
	for i := range buf {
		buf[i] = 0
	}
	for y := 0; y < sizeValue; y++ {
		srcRow := y * img.Stride
		dstRow := y * sizeValue * 4
		for x := 0; x < sizeValue; x++ {
			si := srcRow + x*4
			di := dstRow + x*4
			a := uint16(img.Pix[si+3])
			if a == 0 {
				continue
			}
			buf[di] = uint8(uint16(img.Pix[si+2]) * a / 255)
			buf[di+1] = uint8(uint16(img.Pix[si+1]) * a / 255)
			buf[di+2] = uint8(uint16(img.Pix[si]) * a / 255)
			buf[di+3] = uint8(a)
		}
	}
	if p.effects != nil && nowMS > 0 {
		p.effects.renderPremul(buf, sizeValue, nowMS)
	}
	screenDC, _, _ := procGetDC.Call(0)
	defer procReleaseDC.Call(0, screenDC)
	dst := point{x: int32(p.x), y: int32(p.y)}
	sz := size{cx: int32(sizeValue), cy: int32(sizeValue)}
	src := point{x: 0, y: 0}
	blend := blendFunction{blendOp: acSrcOver, sourceConstantAlpha: 255, alphaFormat: acSrcAlpha}
	procUpdateLayeredWin.Call(p.hwnd, screenDC,
		uintptr(unsafe.Pointer(&dst)), uintptr(unsafe.Pointer(&sz)),
		p.hdcMem, uintptr(unsafe.Pointer(&src)), 0,
		uintptr(unsafe.Pointer(&blend)), ulwAlpha)
}

// moveTo 移动窗口并同步坐标。
func (p *petWindow) moveTo(x, y int) {
	x, y = clampPetPosition(x, y, p.size)
	p.x, p.y = x, y
	procSetWindowPos.Call(p.hwnd, ^uintptr(0), uintptr(x), uintptr(y), uintptr(p.size), uintptr(p.size),
		uintptr(0x0001|0x0010)) // NOSIZE | NOACTIVATE
	p.positionInputBar()
	p.positionStatus()
	p.positionKeycapOverlay()
}

// resize 更换精灵尺寸并重绘当前帧。
func (p *petWindow) resize(sizeValue int) {
	sizeValue = clampPetSize(sizeValue)
	if sizeValue == p.size {
		return
	}
	previous := p.currentFrame
	p.size = sizeValue
	p.currentFrame = ""
	p.initSurface()
	p.layoutInputBar()
	p.moveTo(p.x, p.y)
	if previous != "" {
		img, err := loadPetFrame(previous, p.size)
		if err == nil {
			p.currentFrame = previous
			p.blit(img)
			return
		}
	}
	p.idleView = 0
	p.setFrame(idleViews[0].frame)
}

// ==== 消息循环 ====

func (p *petWindow) messageLoop() {
	var msg message
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func petWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	pet := lookupPet()
	if pet == nil || pet.hwnd != hwnd {
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	}
	switch msg {
	case wmEraseBkgnd:
		return 1
	case wmTimer:
		pet.onTick()
		return 0
	case wmLButtonDown:
		pet.onMouseDown()
		return 0
	case wmMouseMove:
		pet.onMouseMove()
		return 0
	case wmLButtonUp:
		pet.onMouseUp()
		return 0
	case wmLButtonDblClk:
		pet.onDoubleClick()
		return 0
	case wmRButtonUp:
		pet.showMenu()
		return 0
	case wmPetState:
		pet.applyState(int(wParam))
		return 0
	case wmPetAgentState:
		if pet.agent != nil {
			if state, ok := pet.agent.take(); ok {
				pet.applyAgentState(state)
			}
		}
		return 0
	case wmPetKey:
		pet.handleKeycapMessage(uint32(wParam), uint32(lParam))
		return 0
	case wmPetEffect:
		pet.handlePetEffect(petEffectKind(wParam))
		return 0
	case wmClose:
		procDestroyWindow.Call(pet.hwnd)
		return 0
	case wmDestroy:
		pet.shutdown()
		procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

// ==== 鼠标交互 ====

func (p *petWindow) onMouseDown() {
	if p.sizePanelVisible() {
		p.hideSizePanel()
	}
	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	p.dragging = true
	p.dragMoved = false
	p.dragStartX = p.x
	p.dragStartY = p.y
	p.dragCursorX = int(pt.x)
	p.dragCursorY = int(pt.y)
	procSetCapture.Call(p.hwnd)
}

func (p *petWindow) onMouseMove() {
	if !p.dragging {
		return
	}
	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	dx := int(pt.x) - p.dragCursorX
	dy := int(pt.y) - p.dragCursorY
	if !p.dragMoved && (absInt(dx) > 4 || absInt(dy) > 4) {
		p.dragMoved = true
		p.showLifted()
	}
	if !p.dragMoved {
		return
	}
	if p.walking {
		p.walking = false
	}
	p.moveTo(p.dragStartX+dx, p.dragStartY+dy)
}

func (p *petWindow) onMouseUp() {
	if !p.dragging {
		return
	}
	p.dragging = false
	procReleaseCapture.Call()
	if !p.dragMoved {
		p.lastClickAt = time.Now()
		p.triggerEffect(petEffectClick)
		return
	}
	p.triggerEffect(petEffectDrop)
	p.restoreAfterDrag()
}

// onDoubleClick 双击截取当前屏幕并发给月华（与安卓悬浮窗一致）。
func (p *petWindow) onDoubleClick() {
	if p.dragMoved {
		return
	}
	p.captureScreen()
}

// showMenu 右键菜单：尺寸 / 文本对话 / 语音通话 / 截屏 / 打开聊天 / 关闭。
func (p *petWindow) showMenu() {
	p.CancelBehaviorForInterrupt()
	if p.sizePanelVisible() {
		p.hideSizePanel()
	}
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)
	appendMenu(menu, mfString, menuResize, "调整大小…")
	appendMenu(menu, mfSeparator, 0, "")
	textLabel := "文本对话"
	if p.inputVisible() {
		textLabel = "收起输入框"
	}
	appendMenu(menu, mfString, menuText, textLabel)
	voiceLabel := "语音通话"
	if voiceRunning() {
		voiceLabel = "结束语音通话"
	}
	appendMenu(menu, mfString, menuVoice, voiceLabel)
	appendMenu(menu, mfString, menuCapture, "截屏")
	appendMenu(menu, mfSeparator, 0, "")
	appendMenu(menu, mfString, menuChat, "打开聊天")
	appendMenu(menu, mfString, menuClose, "关闭悬浮窗")

	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(p.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(menu, tpmRightButton|tpmReturnCmd,
		uintptr(pt.x), uintptr(pt.y), 0, p.hwnd, 0)
	switch int(cmd) {
	case menuResize:
		p.showSizePanel()
	case menuText:
		p.toggleInput()
	case menuVoice:
		toggleVoice(p)
	case menuCapture:
		p.captureScreen()
	case menuChat:
		if p.onOpenChat != nil {
			go p.onOpenChat()
		}
	case menuClose:
		procDestroyWindow.Call(p.hwnd)
	}
}

func appendMenu(menu uintptr, flags uintptr, id uintptr, text string) {
	ptr, _ := syscall.UTF16PtrFromString(text)
	procAppendMenuW.Call(menu, flags, id, uintptr(unsafe.Pointer(ptr)))
}

// ==== 工具 ====

func systemMetric(index int) int32 {
	value, _, _ := procGetSystemMetrics.Call(uintptr(index))
	return int32(value)
}

func clampPetSize(value int) int {
	if value < minPetSize {
		return minPetSize
	}
	if value > maxPetSize {
		return maxPetSize
	}
	return value
}

func clampPetPosition(x, y, sizeValue int) (int, int) {
	margin := 8
	maxX := int(systemMetric(smCxScreen)) - sizeValue - margin
	maxY := int(systemMetric(smCyScreen)) - sizeValue - margin
	if maxX < margin {
		maxX = margin
	}
	if maxY < margin {
		maxY = margin
	}
	if x < margin {
		x = margin
	}
	if x > maxX {
		x = maxX
	}
	if y < margin {
		y = margin
	}
	if y > maxY {
		y = maxY
	}
	return x, y
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// ptrFromUintptr 把窗口消息里的指针参数还原为指针。
//
// Win32 的 WndProc 以整数传递指针；这里通过 &value 中转，避免直接 uintptr →
// unsafe.Pointer 触发 vet 的 unsafeptr 误报。
func ptrFromUintptr(value uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&value))
}

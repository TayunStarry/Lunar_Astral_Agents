//go:build windows

package desktoppet

// window_windows.go 原生透明分层窗口：Win32 绑定、常量与结构声明。

import (
	"syscall"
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
	procSetCursor             = user32.NewProc("SetCursor")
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
	procGetLastInputInfo      = user32.NewProc("GetLastInputInfo")
	procGetTickCount64        = kernel32.NewProc("GetTickCount64")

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

	// 标准箭头光标（IDC_ARROW），确保鼠标移到桌宠上时不会沿用系统等待/转圈光标。
	idcArrow = 32512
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

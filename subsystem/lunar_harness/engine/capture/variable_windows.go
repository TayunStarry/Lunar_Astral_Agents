//go:build windows

package capture

// variable_windows.go Windows 截图所需的常量与 Win32 过程句柄。

import "syscall"

const (
	pwClientOnly        = 0x00000001
	pwRenderFullContent = 0x00000002 // Windows 8.1+：渲染 DWM/GPU 合成内容
)

var (
	winUser32 = syscall.NewLazyDLL("user32.dll")
	winGdi32  = syscall.NewLazyDLL("gdi32.dll")

	procPrintWindow = winUser32.NewProc("PrintWindow")

	procCreateCompatibleDC  = winGdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBmp = winGdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject        = winGdi32.NewProc("SelectObject")
	procDeleteObject        = winGdi32.NewProc("DeleteObject")
	procDeleteDC            = winGdi32.NewProc("DeleteDC")
	procGetDIBits           = winGdi32.NewProc("GetDIBits")
)

//go:build windows

package main

import (
	"os/exec"
	"syscall"
	"time"
	"unsafe"
)

const (
	msgBoxYesNo        = 0x00000004
	msgBoxIconQuestion = 0x00000020
	msgBoxTopMost      = 0x00001000
	msgBoxIDYes        = 6
	wmClose            = 0x0010
)

var (
	user32DLL        = syscall.NewLazyDLL("user32.dll")
	procMessageBoxW  = user32DLL.NewProc("MessageBoxW")
	procFindWindowW  = user32DLL.NewProc("FindWindowW")
	procPostMessageW = user32DLL.NewProc("PostMessageW")
)

// notifyPortOccupied 弹原生消息框；8 秒后自动关闭。
func notifyPortOccupied(title, text string) noticeResult {
	caption, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return noticeResult{}
	}
	body, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return noticeResult{}
	}
	go func() {
		time.Sleep(8 * time.Second)
		name, err := syscall.UTF16PtrFromString(title)
		if err != nil {
			return
		}
		hwnd, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(name)))
		if hwnd != 0 {
			procPostMessageW.Call(hwnd, wmClose, 0, 0)
		}
	}()
	ret, _, _ := procMessageBoxW.Call(0,
		uintptr(unsafe.Pointer(body)),
		uintptr(unsafe.Pointer(caption)),
		msgBoxYesNo|msgBoxIconQuestion|msgBoxTopMost)
	if ret == 0 {
		return noticeResult{shown: false}
	}
	return noticeResult{shown: true, openBrowser: int(ret) == msgBoxIDYes}
}

func openInSystemBrowser(url string) {
	_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
}

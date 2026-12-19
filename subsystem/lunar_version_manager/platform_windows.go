//go:build windows

package main

import (
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

// applyWindowIcon 为 WebView2 顶层窗口设置大/小图标。
// 优先从当前 exe 的内嵌资源（icon.syso 编译进 PE）提取，失败时回退到资源 ID 1。
func applyWindowIcon(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	const (
		wmSetIcon  = 0x0080
		iconSmall  = 0
		iconBig    = 1
	)
	var big, small uintptr
	exe, err := os.Executable()
	if err == nil {
		exePtr, _ := syscall.UTF16PtrFromString(exe)
		extract := syscall.NewLazyDLL("shell32.dll").NewProc("ExtractIconExW")
		n, _, _ := extract.Call(
			uintptr(unsafe.Pointer(exePtr)), 0,
			uintptr(unsafe.Pointer(&big)), uintptr(unsafe.Pointer(&small)), 1,
		)
		if n == 0 {
			big, small = 0, 0
		}
	}
	if big == 0 && small == 0 {
		hinst, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
		h, _, _ := syscall.NewLazyDLL("user32.dll").NewProc("LoadIconW").Call(hinst, 1)
		if h == 0 {
			return false
		}
		big, small = h, h
	}
	send := syscall.NewLazyDLL("user32.dll").NewProc("SendMessageW")
	if small != 0 {
		send.Call(hwnd, wmSetIcon, iconSmall, small)
	}
	if big != 0 {
		send.Call(hwnd, wmSetIcon, iconBig, big)
	}
	return true
}

// revealPath 在资源管理器中定位文件或打开目录。
func revealPath(path string) error {
	if fileExists(path) {
		return exec.Command("explorer.exe", "/select,", path).Start()
	}
	return exec.Command("explorer.exe", path).Start()
}

// openSystemBrowser 用系统默认浏览器打开地址（WebView2 不可用时的兜底）。
func openSystemBrowser(url string) error {
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
}

// showFatal 在没有控制台的 GUI 进程里用系统对话框说明启动失败。
func showFatal(title, message string) {
	const mbOK, mbIconError = 0x00000000, 0x00000010
	user32 := syscall.NewLazyDLL("user32.dll")
	proc := user32.NewProc("MessageBoxW")
	titlePtr, _ := syscall.UTF16PtrFromString("星月智能 · 版本管理器 — " + title)
	msgPtr, _ := syscall.UTF16PtrFromString(message)
	proc.Call(0, uintptr(unsafe.Pointer(msgPtr)), uintptr(unsafe.Pointer(titlePtr)), mbOK|mbIconError)
}

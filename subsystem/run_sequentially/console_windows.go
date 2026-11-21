//go:build windows

package main

import "syscall"

// initConsole 将控制台输出代码页切换为 UTF-8，避免中文日志在 PowerShell 5.1（GBK）下乱码
func initConsole() {
	const utf8CodePage = 65001
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	setConsoleOutputCP := kernel32.NewProc("SetConsoleOutputCP")
	_, _, _ = setConsoleOutputCP.Call(utf8CodePage)
}

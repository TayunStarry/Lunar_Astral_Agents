//go:build windows

package ui

// clipboard_windows.go 用 Win32 剪贴板 API 写入 UTF-16 文本。
// 直接调用 clip.exe 会按控制台代码页解释 UTF-8，中文会被写坏；这里绕过外部进程。

import (
	"fmt"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	user32               = syscall.NewLazyDLL("user32.dll")
	kernel32             = syscall.NewLazyDLL("kernel32.dll")
	procOpenClipboard    = user32.NewProc("OpenClipboard")
	procCloseClipboard   = user32.NewProc("CloseClipboard")
	procEmptyClipboard   = user32.NewProc("EmptyClipboard")
	procSetClipboardData = user32.NewProc("SetClipboardData")
	procGlobalAlloc      = kernel32.NewProc("GlobalAlloc")
	procGlobalFree       = kernel32.NewProc("GlobalFree")
	procGlobalLock       = kernel32.NewProc("GlobalLock")
	procGlobalUnlock     = kernel32.NewProc("GlobalUnlock")
)

const (
	cfUnicodeText = 13
	gmemMoveable  = 0x0002
)

// clipboardUTF16 返回带结尾 NUL 的 UTF-16 码元序列（去掉文本内 NUL）。
func clipboardUTF16(text string) []uint16 {
	clean := make([]rune, 0, len(text))
	for _, r := range text {
		if r != 0 {
			clean = append(clean, r)
		}
	}
	return append(utf16.Encode(clean), 0)
}

func writeSystemClipboard(text string) error {
	units := clipboardUTF16(text)
	size := uintptr(len(units)) * 2
	hMem, _, allocErr := procGlobalAlloc.Call(gmemMoveable, size)
	if hMem == 0 {
		return fmt.Errorf("申请剪贴板内存失败：%v", allocErr)
	}
	transferred := false
	defer func() {
		if !transferred {
			procGlobalFree.Call(hMem)
		}
	}()
	ptr, _, lockErr := procGlobalLock.Call(hMem)
	if ptr == 0 {
		return fmt.Errorf("锁定剪贴板内存失败：%v", lockErr)
	}
	// GlobalLock 返回的地址在 GlobalUnlock 前有效；经指针间接转换取回 unsafe.Pointer，避免 uintptr 直接转指针的误用告警。
	locked := *(*unsafe.Pointer)(unsafe.Pointer(&ptr))
	dst := unsafe.Slice((*uint16)(locked), len(units))
	copy(dst, units)
	procGlobalUnlock.Call(hMem)

	opened := false
	for range 15 {
		if r, _, _ := procOpenClipboard.Call(0); r != 0 {
			opened = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !opened {
		return fmt.Errorf("剪贴板正被其他程序占用")
	}
	defer procCloseClipboard.Call()
	if r, _, _ := procEmptyClipboard.Call(); r == 0 {
		return fmt.Errorf("清空剪贴板失败")
	}
	r, _, setErr := procSetClipboardData.Call(cfUnicodeText, hMem)
	if r == 0 {
		return fmt.Errorf("写入剪贴板失败：%v", setErr)
	}
	transferred = true // 所有权已交给系统，不能再 GlobalFree
	return nil
}

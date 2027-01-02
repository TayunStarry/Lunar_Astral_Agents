//go:build windows

package desktoppet

// keyboard_hook_windows.go 待机按键展示的底层键盘钩子（WH_KEYBOARD_LL）。
//
// 仅在桌宠处于待机朝向状态时安装，离开待机或销毁立即卸载；钩子只投递首次按下的
// 虚拟键码与修饰键位（1=Ctrl、2=Alt、4=Shift、8=Win），自动过滤长按重复，不缓存
// 文本、不记录序列、不拦截输入。

import (
	"fmt"
	"syscall"
)

var (
	procSetWindowsHookExW   = user32.NewProc("SetWindowsHookExW")
	procUnhookWindowsHookEx = user32.NewProc("UnhookWindowsHookEx")
	procCallNextHookEx      = user32.NewProc("CallNextHookEx")
	procGetAsyncKeyState    = user32.NewProc("GetAsyncKeyState")

	keyboardHookCallback uintptr
	keyboardHookHandle   uintptr
	keyboardHookTarget   uintptr
	// keyboardDownKeys 记录当前已按下的键，用于过滤长按自动重复的 keydown。
	keyboardDownKeys [256]bool
)

const (
	whKeyboardLL = 13
	wmKeyUp      = 0x0101
	wmSysKeyDown = 0x0104
	wmSysKeyUp   = 0x0105
	vkShiftKey   = 0x10
	vkControlKey = 0x11
	vkMenuKey    = 0x12
	vkLWinKey    = 0x5B
	vkRWinKey    = 0x5C
)

type kbdLLHookStruct struct {
	vkCode      uint32
	scanCode    uint32
	flags       uint32
	time        uint32
	dwExtraInfo uintptr
}

// keyModifierMask 组装修饰键位。
func keyModifierMask(ctrl, alt, shift, win bool) uint32 {
	var mask uint32
	if ctrl {
		mask |= 1
	}
	if alt {
		mask |= 2
	}
	if shift {
		mask |= 4
	}
	if win {
		mask |= 8
	}
	return mask
}

// keyDownPressed 查询按键是否处于按下状态。
func keyDownPressed(vk uintptr) bool {
	ret, _, _ := procGetAsyncKeyState.Call(vk)
	return uint16(ret)&0x8000 != 0
}

// installKeyboardHook 在当前窗口线程安装键盘钩子（消息投递到 targetHwnd 的 message）。
func installKeyboardHook(targetHwnd uintptr, message uint32) error {
	if keyboardHookHandle != 0 {
		return nil
	}
	if targetHwnd == 0 || message == 0 {
		return fmt.Errorf("键盘钩子目标窗口或消息非法")
	}
	if keyboardHookCallback == 0 {
		keyboardHookCallback = syscall.NewCallback(keyboardHookProc)
	}
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	handle, _, callErr := procSetWindowsHookExW.Call(
		whKeyboardLL, keyboardHookCallback, hInstance, 0)
	if handle == 0 {
		return fmt.Errorf("安装 WH_KEYBOARD_LL 失败: %v", callErr)
	}
	keyboardHookHandle = handle
	keyboardHookTarget = targetHwnd
	keyboardDownKeys = [256]bool{}
	// 消息号通过包级变量由窗口过程读取。
	keyboardHookMessage = uintptr(message)
	return nil
}

// uninstallKeyboardHook 卸载键盘钩子。
func uninstallKeyboardHook() {
	if keyboardHookHandle != 0 {
		procUnhookWindowsHookEx.Call(keyboardHookHandle)
		keyboardHookHandle = 0
	}
	keyboardHookTarget = 0
	keyboardHookMessage = 0
	keyboardDownKeys = [256]bool{}
}

// keyboardHookMessage 钩子事件投递的消息号。
var keyboardHookMessage uintptr

// keyboardHookProc 底层键盘钩子回调：仅首次按下投递 WM_KEYDOWN / WM_SYSKEYDOWN。
func keyboardHookProc(nCode int32, wParam, lParam uintptr) uintptr {
	if nCode >= 0 && lParam != 0 {
		kb := (*kbdLLHookStruct)(ptrFromUintptr(lParam))
		if kb.vkCode <= 0xFF {
			switch wParam {
			case wmKeyUp, wmSysKeyUp:
				keyboardDownKeys[kb.vkCode] = false
			case wmKeyDown, wmSysKeyDown:
				if kb.vkCode != 0 && !keyboardDownKeys[kb.vkCode] {
					keyboardDownKeys[kb.vkCode] = true
					if keyboardHookTarget != 0 && keyboardHookMessage != 0 {
						modifiers := keyModifierMask(
							keyDownPressed(vkControlKey),
							keyDownPressed(vkMenuKey),
							keyDownPressed(vkShiftKey),
							keyDownPressed(vkLWinKey) || keyDownPressed(vkRWinKey),
						)
						procPostMessageW.Call(keyboardHookTarget, keyboardHookMessage, uintptr(kb.vkCode), uintptr(modifiers))
					}
				}
			}
		}
	}
	ret, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, lParam)
	return ret
}

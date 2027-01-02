//go:build windows

package desktoppet

// window_msg_windows.go 消息循环与窗口过程分发。

import (
	"unsafe"
)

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
	case wmSetCursor:
		// 悬停时始终显示标准箭头，修复鼠标移到桌宠上一直转圈的问题。
		cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
		procSetCursor.Call(cursor)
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
		pet.onRightClick()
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
	case wmPetAssetReady:
		// 后台动画解码完成：重新同步当前外观（之前因未解码而沿用旧帧）。
		pet.syncFrame(nowMillis())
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

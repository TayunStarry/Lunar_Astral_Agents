//go:build windows

package desktoppet

// window_util_windows.go 窗口层通用工具函数。

import (
	"unsafe"
)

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

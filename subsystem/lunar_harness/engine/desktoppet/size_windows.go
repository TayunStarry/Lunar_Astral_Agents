//go:build windows

package desktoppet

// size_windows.go 桌宠尺寸设置持久化（读写 userconfig 中的悬浮窗边长）。

import (
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/userconfig"
)

// loadSavedPetSize 读取上次保存的尺寸；缺失或越界时返回 0。
func loadSavedPetSize() int {
	size := userconfig.PetSize()
	if size < minPetSize || size > maxPetSize {
		return 0
	}
	return size
}

// savePetSize 保存当前尺寸；失败只记录日志，不影响悬浮窗运行。
func savePetSize(size int) {
	if err := userconfig.SetPetSize(clampPetSize(size)); err != nil {
		logger.Warn("DesktopPet", "保存悬浮窗尺寸失败: %v", err)
	}
}

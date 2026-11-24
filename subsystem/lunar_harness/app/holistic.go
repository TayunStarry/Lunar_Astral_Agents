package app

// holistic.go 统一推理引擎的装配：进程内推理是唯一后端。

import (
	"fmt"
	"path/filepath"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	holistic "LunarSubsystem/LunarHarness/engine/holistic/runtime"
	"LunarSubsystem/LunarHarness/engine/holistic/transport"
	"LunarSubsystem/LunarHarness/protocol/modellease"
)

// startHolistic 启动统一推理引擎并把 agentbase 切到进程内推理。
func startHolistic() error {
	dllPath := filepath.Join(config.HolisticEngineDir, config.HolisticCoreDLL)
	if err := holistic.Init(config.HolisticModelsPath, dllPath); err != nil {
		return err
	}
	transport.Install()
	modellease.SetUnloader(func(id string) (bool, error) {
		s := holistic.Scheduler()
		if s == nil {
			return false, fmt.Errorf("统一推理引擎未初始化")
		}
		return s.Unload(id)
	})
	logger.Info("Holistic", "统一推理引擎已启用: %s", dllPath)
	return nil
}

// assembleInfer 装配进程内推理后端；失败即启动失败，不再回退 HTTP 模型服务。
func assembleInfer() error {
	return startHolistic()
}

// stopHolistic 关闭统一推理引擎（未启用时为空操作）。
func stopHolistic() {
	if !holistic.Enabled() {
		return
	}
	transport.Uninstall()
	holistic.Shutdown()
}

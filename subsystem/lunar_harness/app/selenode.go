package app

// selenode.go 统一推理引擎的装配：进程内推理是唯一后端。

import (
	"fmt"
	"os"
	"path/filepath"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/selenodebridge"
	"LunarSubsystem/LunarHarness/protocol/modellease"
	selenode "LunarSubsystem/SelenodeRuntime/runtime"
)

// startSelenode 启动统一推理引擎并把 agentbase 切到进程内推理。
func startSelenode() error {
	dllPath := filepath.Join(config.SelenodeEngineDir, config.SelenodeCoreDLL)
	if _, statErr := os.Stat(config.SelenodeModelsPath); os.IsNotExist(statErr) {
		logger.Info("Selenode", "未找到模型清单，将写入内置默认清单：%s", config.SelenodeModelsPath)
	}
	if err := selenode.Init(config.SelenodeModelsPath, dllPath); err != nil {
		return err
	}
	selenodebridge.Install()
	// KV 目录是旁路能力：启动失败不影响推理，但要说清楚，否则控制台的 KV 段会莫名空着。
	if err := selenode.KVCatalogError(); err != nil {
		logger.Warn("Selenode", "KV 快照目录未启用（推理不受影响）: %v", err)
	} else if catalog := selenode.KVCatalog(); catalog != nil {
		if stats, ok := catalog.LastStats(); ok {
			logger.Info("Selenode", "KV 快照目录已就绪: 驻留 %d 份 / %.1f MiB，命中 %d 次",
				stats.Entries, stats.ResidentMB, stats.LiveHits)
		} else {
			logger.Info("Selenode", "KV 快照目录已就绪")
		}
	}
	modellease.SetUnloader(func(id string) (bool, error) {
		s := selenode.Scheduler()
		if s == nil {
			return false, fmt.Errorf("统一推理引擎未初始化")
		}
		return s.Unload(id)
	})
	logger.Info("Selenode", "统一推理引擎已启用: %s", dllPath)
	return nil
}

// assembleInfer 装配进程内推理后端；失败即启动失败，模型推理只走进程内后端。
func assembleInfer() error {
	return startSelenode()
}

// stopSelenode 关闭统一推理引擎（未启用时为空操作）。
func stopSelenode() {
	if !selenode.Enabled() {
		return
	}
	selenodebridge.Uninstall()
	selenode.Shutdown()
}

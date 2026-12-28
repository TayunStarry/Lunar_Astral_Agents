package app

// ai_server.go 运行时状态投影（供 Astral Deck 总览与指标接口读取）。
//
// 开发者模式（system.developer）不再使用独立轻量启动路径：完整装配后的宿主进程由
// engine/devmode 统一门控，暂停人格 Tick 与桌宠，同时保留前端界面、统一推理、
// 资源库与任务服务。这里只维护服务状态缓存。

import (
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/logbuf"
	"LunarSubsystem/SelenodeRuntime/runtime"
)

// aiServerStatusInterval 控制台指标缓存的刷新节拍。
const aiServerStatusInterval = time.Second

// ==== 状态缓存 ====

var (
	// aiServerStatusCache 最近一次刷新的服务状态（渲染路径只读它）
	aiServerStatusCache atomic.Pointer[logbuf.AIServerStatus]
	// aiServerStatusMu 保护刷新协程的启停
	aiServerStatusMu sync.Mutex
	// aiServerStatusStop 停止刷新协程的通道（未启动时为 nil）
	aiServerStatusStop chan struct{}
)

// startAIServerStatus 建立首份快照并启动刷新协程（重复调用为空操作）。
func startAIServerStatus() {
	aiServerStatusMu.Lock()
	defer aiServerStatusMu.Unlock()
	if aiServerStatusStop != nil {
		return
	}
	stop := make(chan struct{})
	aiServerStatusStop = stop
	// 先同步落一份：控制台首帧就有内容，而不是先显示一屏「未知」。
	initial := readAIServerStatus()
	aiServerStatusCache.Store(&initial)
	logbuf.SetAIServerStatusHook(func() logbuf.AIServerStatus {
		if p := aiServerStatusCache.Load(); p != nil {
			return *p
		}
		return logbuf.AIServerStatus{}
	})
	go func() {
		ticker := time.NewTicker(aiServerStatusInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				next := readAIServerStatus()
				aiServerStatusCache.Store(&next)
			}
		}
	}()
}

// stopAIServerStatus 停止刷新协程并清空钩子。
func stopAIServerStatus() {
	aiServerStatusMu.Lock()
	defer aiServerStatusMu.Unlock()
	if aiServerStatusStop != nil {
		close(aiServerStatusStop)
		aiServerStatusStop = nil
	}
	logbuf.SetAIServerStatusHook(nil)
}

// readAIServerStatus 实时组装一次服务状态（只在刷新协程与首帧里调用）。
func readAIServerStatus() logbuf.AIServerStatus {
	status := logbuf.AIServerStatus{
		Addr:   aiServerURL(),
		Models: len(runtime.Models()),
		Stats:  logbuf.GetModelCallStats(),
	}
	if raw := runtime.BackendSummary(); raw != "" {
		var info struct {
			Selected string `json:"selected"`
		}
		if json.Unmarshal([]byte(raw), &info) == nil {
			status.Backend = info.Selected
		}
	}
	for _, slot := range runtime.SlotSnapshot() {
		status.Slots = append(status.Slots, logbuf.RuntimeSlot{
			Slot:   slot.Slot,
			Model:  slot.Model,
			Loaded: slot.Loaded,
		})
	}
	// 显存：BackendInfo 是实时读数（cudaMemGetInfo），取第一块 CUDA 设备。
	if raw := runtime.BackendInfo(); raw != "" {
		var info struct {
			CUDA struct {
				Devices []struct {
					FreeMiB  float64 `json:"memory_free_mib"`
					TotalMiB float64 `json:"memory_total_mib"`
				} `json:"devices"`
			} `json:"cuda"`
		}
		if json.Unmarshal([]byte(raw), &info) == nil && len(info.CUDA.Devices) > 0 {
			device := info.CUDA.Devices[0]
			status.VRAMTotalMB = device.TotalMiB
			status.VRAMUsedMB = device.TotalMiB - device.FreeMiB
		}
	}
	return status
}

// aiServerURL 对外展示的服务地址（与监听绑定口径一致）
func aiServerURL() string {
	hostName := "127.0.0.1"
	if config.AllowLAN {
		hostName = "localhost"
	}
	return fmt.Sprintf("http://%s:%d", hostName, config.BasicPort)
}

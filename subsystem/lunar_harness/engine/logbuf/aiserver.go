package logbuf

// aiserver.go 纯 AI 服务模式的只读状态模型。
//
// 界面由 Astral Deck 承载；本文件只保留宿主注入的状态读取钩子与数据结构，
// 供宿主快照与计费侧取用（不依赖任何终端 UI 库）。

import "sync"

// RuntimeSlot 推理调度槽位的在位状态。
type RuntimeSlot struct {
	Slot   string
	Model  string
	Loaded bool
}

// AIServerStatus 纯 AI 服务模式的运行时状态（由宿主注入的钩子提供）。
type AIServerStatus struct {
	Addr        string         // 对外服务地址（形如 http://127.0.0.1:36789）
	Backend     string         // 选定的推理后端（cuda / cpu；空表示未知）
	Models      int            // 可装载的模型数量
	VRAMUsedMB  float64        // 已用显存（MiB）
	VRAMTotalMB float64        // 总显存（MiB；0 表示未探测到设备）
	Slots       []RuntimeSlot  // 槽位在位状态
	Stats       ModelCallStats // 本进程的模型调用计量
}

var (
	aiServerMu   sync.RWMutex
	aiServerHook func() AIServerStatus
)

// SetAIServerStatusHook 注入纯 AI 服务模式的状态读取能力（宿主在启动该模式前调用）。
func SetAIServerStatusHook(hook func() AIServerStatus) {
	aiServerMu.Lock()
	defer aiServerMu.Unlock()
	aiServerHook = hook
}

// AIServerStatusSnapshot 读取纯服务模式状态；未注入时返回零值。
func AIServerStatusSnapshot() AIServerStatus {
	aiServerMu.RLock()
	hook := aiServerHook
	aiServerMu.RUnlock()
	if hook == nil {
		return AIServerStatus{}
	}
	return hook()
}

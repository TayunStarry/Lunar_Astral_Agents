package logbuf

// hooks.go 宿主注入的最小运行时钩子集合。
//
// 旧控制台专属的前端管理 / 数据导出 / 工具目录 / 桌面操作 / 生命周期状态钩子
// 已随旧界面移除；当前只保留 Astral Deck 写操作需要的模型推理中断入口。

import "sync"

var (
	modelInterruptMu   sync.RWMutex
	modelInterruptHook func() []string
)

// SetModelInterruptHook 注入「取消进行中的模型推理」能力（宿主装配时调用）。
func SetModelInterruptHook(hook func() []string) {
	modelInterruptMu.Lock()
	defer modelInterruptMu.Unlock()
	modelInterruptHook = hook
}

// InterruptModelInference 中断当前进行中的模型推理，返回被中止的调用标识。
func InterruptModelInference() []string {
	modelInterruptMu.RLock()
	hook := modelInterruptHook
	modelInterruptMu.RUnlock()
	if hook == nil {
		return nil
	}
	return hook()
}

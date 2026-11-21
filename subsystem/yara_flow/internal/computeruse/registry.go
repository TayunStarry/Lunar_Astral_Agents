// Package computeruse 维护电脑操作扩展的运行状态：
// 活跃任务注册表（全局单任务），供决策链执行、群消息中断拦截、WebUI 停止按钮共用。
package computeruse

import (
	"sync"
	"time"
)

// ActiveTask 活跃的电脑操作任务
type ActiveTask struct {
	GroupID   string    // 任务所属群（私聊为 private_xxx 之前使用原始值，空为私聊）
	SessionID string    // 关联会话
	ModuleID  string    // 扩展模块 ID
	Port      int       // 扩展进程端口（供 abort 调用）
	UserID    string    // 发起人
	Task      string    // 任务文本
	StartedAt time.Time // 开始时间
}

var (
	mu     sync.Mutex
	active *ActiveTask
)

// TryAcquire 尝试登记活跃任务；全局只允许一个电脑操作任务，忙则返回 false
func TryAcquire(groupID, sessionID, moduleID string, port int, userID, task string) bool {
	mu.Lock()
	defer mu.Unlock()
	if active != nil {
		return false
	}
	active = &ActiveTask{
		GroupID:   groupID,
		SessionID: sessionID,
		ModuleID:  moduleID,
		Port:      port,
		UserID:    userID,
		Task:      task,
		StartedAt: time.Now(),
	}
	return true
}

// Release 释放任务占用（仅在 groupID 匹配时清除，防止串号）
func Release(groupID string) {
	mu.Lock()
	defer mu.Unlock()
	if active != nil && (active.GroupID == groupID) {
		active = nil
	}
}

// Get 返回当前活跃任务（无则 nil）
func Get() *ActiveTask {
	mu.Lock()
	defer mu.Unlock()
	if active == nil {
		return nil
	}
	clone := *active
	return &clone
}

// CountActive 返回活跃任务数（0/1，供 WebUI 状态展示）
func CountActive() int {
	mu.Lock()
	defer mu.Unlock()
	if active != nil {
		return 1
	}
	return 0
}

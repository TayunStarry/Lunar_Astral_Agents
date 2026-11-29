//go:build windows

package orchestrator

// variable.go 桌面编排的导出标识常量。
//
// scopeID / scopeLabel 是「编排层导出标识」，不是任何智能体的身份：
// 本族没有名为 desktop_operator 的成员，感知 / 规划 / 执行各用自己的成员 ID。

import (
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

const (
	// scopeID 编排层标识（导出共用）。
	scopeID = "desktop_operator"
	// scopeLabel 编排层实况显示名与导出条目标签。
	scopeLabel = agentinfo.NameDesktopOperator
)

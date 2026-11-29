package Crystal

// wire.go 装配层注入点：本包不 import chain，跨层能力由链侧实现后注入。
//
// 未注入时对应工具如实报告能力未接入，不静默降级。

import "context"

var (
	// DesktopRun 桌面操作执行器（链层桌面编排）。
	DesktopRun func(ctx context.Context, instruction string) (string, error)
)

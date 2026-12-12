package selenodebridge

// direct.go 直驱推理的引用点。
//
// 实现已迁移到运行时模块（SelenodeRuntime/chat）：HTTP 面与这里调用的是同一份代码。
// 宿主不再提供直驱实现，只保留这个转出函数给需要直接调用的地方（如人格回归测试）。

import (
	"context"

	runtimechat "LunarSubsystem/SelenodeRuntime/chat"
	"LunarSubsystem/SelenodeRuntime/host"
)

// DirectChat 同步执行一次直驱推理（非流式）。
func DirectChat(ctx context.Context, req host.DirectRequest) (host.DirectResult, error) {
	return runtimechat.Direct(ctx, req)
}

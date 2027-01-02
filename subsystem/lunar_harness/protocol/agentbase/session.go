package agentbase

// session.go 独占推理会话入口：由链在整段后台整理（记忆小憩）前后开启 / 结束，
// 内部模型调用携带会话上下文即可跳过逐次门闸；普通调用自动走共享门闸。

import (
	"context"

	"LunarSubsystem/LunarHarness/protocol/modellease"
)

// BeginExclusiveInference 进入一段独占推理会话，返回的释放函数必须调用。
func BeginExclusiveInference(ctx context.Context) (context.Context, func(), error) {
	return modellease.BeginExclusiveInference(ctx)
}

// InExclusiveInference 报告上下文是否处于当前生效的独占推理会话中。
func InExclusiveInference(ctx context.Context) bool {
	return modellease.InExclusiveInference(ctx)
}

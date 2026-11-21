package tool

import (
	"fmt"

	"YaraFlow/internal/processor/types"
)

// executeBuiltinToolByName 按指定工具名执行内置工具。
// bctx 传非 nil 时优先用它：调用方可能在自己的上下文里执行（如私聊），
// 不能读执行器上那份会被其他会话并发覆盖的共享快照。
func (te *ToolExecutor) executeBuiltinToolByName(_ *types.DecisionResult, toolName string, toolArgs map[string]any, bctx *BuiltinToolContext) ([]types.ToolResult, error) {
	ctxUse := bctx
	if ctxUse == nil {
		// 取共享上下文的加锁快照，防止读到其他群刚覆盖的 GroupID / Voice 等 per-message 字段
		ctxUse = te.builtinToolCtxSnapshot()
		if ctxUse == nil {
			return nil, fmt.Errorf("工具上下文未初始化")
		}
	}
	resultStr, err := te.builtinTools.Execute(toolName, toolArgs, ctxUse)
	if err != nil {
		return nil, err
	}
	// send_voice 的成功判定必须与真实发送一致：只有 Voice.Requested 被置位，
	// 回复器才会去合成并发送语音；TTS 未启用/音色不可用时这里只是返回提示文本。
	status := types.ToolStatusDone
	if toolName == "send_voice" && (ctxUse.Voice == nil || !ctxUse.Voice.Requested) {
		status = types.ToolStatusSkipped
	}
	return []types.ToolResult{{
		Success:  true,
		Status:   status,
		ToolName: toolName,
		Result:   resultStr,
	}}, nil
}

package tool

import (
	"context"
	"fmt"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/types"
)

// executeMcpTool 执行 MCP 服务器上的单个工具（同步阻塞，等待结果）。
// 由 executeToolsInternal 决策链按名调用；内部完成群白名单校验与超时控制。
func (te *ToolExecutor) executeMcpTool(serverID, toolName string, toolArgs map[string]any, processedMsg *platform.ProcessedMessage, bctx *BuiltinToolContext) ([]types.ToolResult, error) {
	if te.mcpToolProvider == nil {
		return nil, fmt.Errorf("MCP 工具未接入")
	}

	// 会话上下文：优先取决策链注入的 builtinToolCtx，否则从消息构建
	groupID := ""
	ctx := context.Background()
	if bctx != nil {
		groupID = bctx.GroupID
		if bctx.Ctx != nil {
			ctx = bctx.Ctx
		}
	} else if processedMsg != nil {
		msgCtx := te.buildToolContextForMsg(processedMsg)
		groupID, _ = msgCtx["groupId"].(string)
	}

	result, err := te.mcpToolProvider.Call(ctx, serverID, toolName, toolArgs, groupID)
	if err != nil {
		return nil, err
	}

	logger.Sugar.Infow("MCP 工具调用完成", "tool", toolName, "server", serverID, "group_id", groupID)
	return []types.ToolResult{{
		Success:  true,
		Status:   types.ToolStatusDone,
		ToolName: toolName,
		Result:   result,
	}}, nil
}

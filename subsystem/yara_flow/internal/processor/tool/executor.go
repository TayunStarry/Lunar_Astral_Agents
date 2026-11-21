package tool

import (
	"context"
	"sync"

	"YaraFlow/internal/chat"
	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/types"
)

type PluginToolExecutor interface {
	ExecuteTool(pluginID string, toolName string, params map[string]any, context map[string]any) (any, error)
	FindPluginByToolName(toolName string) (string, error)
	SearchTools(query string) []config.ToolDefData
	SetSessionForPlugin(pluginID string, session *chat.ChatSession)
	IsAsyncTool(toolName string) bool
	// IsPluginAuthorizedForContext 插件是否授权给该会话。
	// 工具表过滤只决定"模型看不看得见"，模型仍可能直接按名字调用，
	// 所以执行前必须再查一次，否则未授权的群也能通过指名调用绕过白名单。
	IsPluginAuthorizedForContext(pluginID, platform, groupID string) bool
}

// McpToolProvider MCP 工具提供方（由 McpManager 实现）。
// 查找链为：插件 → 扩展 → MCP → 内置，MCP 插在扩展之后。
type McpToolProvider interface {
	// ToolDefs 返回某群可见的 MCP 工具定义（groupID 为空=私聊跳过白名单；
	// onlyVisible 为 true 时只返回常驻可见工具，跳过 deferred）。
	ToolDefs(groupID string, onlyVisible bool) []config.ToolDefData
	FindServerByToolName(toolName string) (string, bool)
	Call(ctx context.Context, serverID, toolName string, args map[string]any, groupID string) (string, error)
}

// mcpEnvFinder 可选接口：按环境查找 MCP 服务器（本地私聊使用）。
type mcpEnvFinder interface {
	FindServerByToolNameInEnv(toolName, env string) (string, bool)
}

type ToolExecutor struct {
	config                 *config.Config
	visionProvider         llm.VisionProvider
	toolLLMProvider        llm.LLMProvider
	pluginExecutor         PluginToolExecutor
	extToolProvider        ExtensionToolProvider
	mcpToolProvider        McpToolProvider
	builtinTools           *BuiltinToolRegistry
	builtinToolCtx         *BuiltinToolContext
	builtinToolCtxMu       sync.RWMutex
	lastVisionDescriptions []string
	visionDone             bool

	// asyncNotifyFn 异步工具完成后通知 Planner 的回调（sessionID, 通知内容）
	asyncNotifyFn func(sessionID string, content string)

	// asyncInflight 同会话同异步工具的单实例限制：key = 工具名 + "\x00" + sessionID。
	// 前一个尚未完成时，后续请求直接丢弃（不排队、不启动），实现"一个群同时只画一张图"。
	asyncInflight   map[string]bool
	asyncInflightMu sync.Mutex
}

// SetAsyncNotifyFn 设置异步工具完成后的通知回调。
// 耗时工具（如生图）改为后台执行，不阻塞主消息循环，完成后通过该回调通知 Planner。
func (te *ToolExecutor) SetAsyncNotifyFn(fn func(sessionID string, content string)) {
	te.asyncNotifyFn = fn
}

func NewToolExecutor(cfg *config.Config, vision llm.VisionProvider) *ToolExecutor {
	return &ToolExecutor{
		config:         cfg,
		visionProvider: vision,
		asyncInflight:  make(map[string]bool),
	}
}

func (te *ToolExecutor) SetPluginExecutor(executor PluginToolExecutor) {
	te.pluginExecutor = executor
}

// SetExtensionToolProvider 接入扩展模块工具提供方（extension.Manager）
func (te *ToolExecutor) SetExtensionToolProvider(provider ExtensionToolProvider) {
	te.extToolProvider = provider
}

// SetMcpToolProvider 接入 MCP 工具提供方（mcp.Manager）
func (te *ToolExecutor) SetMcpToolProvider(provider McpToolProvider) {
	te.mcpToolProvider = provider
}

func (te *ToolExecutor) SetToolLLMProvider(provider llm.LLMProvider) {
	te.toolLLMProvider = provider
}

func (te *ToolExecutor) SetBuiltinTools(registry *BuiltinToolRegistry) {
	te.builtinTools = registry
}

// GetBuiltinTools 返回内置工具注册表，供外部设置回调
func (te *ToolExecutor) GetBuiltinTools() *BuiltinToolRegistry {
	return te.builtinTools
}

func (te *ToolExecutor) SetBuiltinToolContext(ctx *BuiltinToolContext) {
	te.builtinToolCtxMu.Lock()
	te.builtinToolCtx = ctx
	te.builtinToolCtxMu.Unlock()
}

// GetBuiltinToolContext 获取当前工具上下文。
// 这是 per-message 状态，多群并发时会指向最近一次设置的消息；
// 新代码应优先显式传 bctx（ExecuteToolsWithNameCtx），这里只作为兼容入口。
func (te *ToolExecutor) GetBuiltinToolContext() *BuiltinToolContext {
	te.builtinToolCtxMu.RLock()
	defer te.builtinToolCtxMu.RUnlock()
	return te.builtinToolCtx
}

// builtinToolCtxSnapshot 返回共享上下文的快照副本，避免执行时读到别的群刚写入的字段。
func (te *ToolExecutor) builtinToolCtxSnapshot() *BuiltinToolContext {
	te.builtinToolCtxMu.RLock()
	defer te.builtinToolCtxMu.RUnlock()
	if te.builtinToolCtx == nil {
		return nil
	}
	cp := *te.builtinToolCtx
	return &cp
}

// GetReplyContextBuffer 获取 inject_reply_context 累积的回复上下文缓冲区
func (te *ToolExecutor) GetReplyContextBuffer() *types.ReplyContextBuffer {
	te.builtinToolCtxMu.RLock()
	defer te.builtinToolCtxMu.RUnlock()
	if te.builtinToolCtx != nil {
		return te.builtinToolCtx.ReplyContextBuffer
	}
	return nil
}

// SetToolCtxReasoning 更新当前工具上下文的推理文本，供工具执行时参考决策
func (te *ToolExecutor) SetToolCtxReasoning(reasoning string) {
	te.builtinToolCtxMu.Lock()
	defer te.builtinToolCtxMu.Unlock()
	if te.builtinToolCtx != nil {
		te.builtinToolCtx.Reasoning = reasoning
	}
}

// ExecuteToolsWithName 用指定工具名直接执行（深思模式自动调用）
func (te *ToolExecutor) ExecuteToolsWithName(decision *types.DecisionResult, processedMsg *platform.ProcessedMessage, toolName string, toolArgs map[string]any) ([]types.ToolResult, error) {
	return te.executeToolsInternal(decision, processedMsg, toolName, toolArgs, nil)
}

// ExecuteToolsWithNameCtx 带显式工具上下文的执行入口。
// 用它带上"这次调用属于哪个群/哪条消息"，避免读到执行器上被并发覆盖的共享快照。
func (te *ToolExecutor) ExecuteToolsWithNameCtx(bctx *BuiltinToolContext, decision *types.DecisionResult, processedMsg *platform.ProcessedMessage, toolName string, toolArgs map[string]any) ([]types.ToolResult, error) {
	return te.executeToolsInternal(decision, processedMsg, toolName, toolArgs, bctx)
}

// executeToolsInternal 统一的工具执行入口，查找优先级：插件工具 → 内置工具
func (te *ToolExecutor) executeToolsInternal(decision *types.DecisionResult, processedMsg *platform.ProcessedMessage, forceToolName string, forceToolArgs map[string]any, bctx *BuiltinToolContext) ([]types.ToolResult, error) {
	var results []types.ToolResult

	toolName := forceToolName
	toolArgs := forceToolArgs
	if toolName != "" && toolArgs != nil {
		// 已指定工具名和参数，直接执行
		logger.Sugar.Infow("直接执行工具", "tool", toolName)

		// 同名冲突保护：扩展模块（如电脑操作）注册过同名工具时，内置工具优先。
		// 之前 send_file 就被扩展里同名工具抢走，把扩展 exe 当文件发了出去。
		if te.builtinTools != nil && te.builtinTools.HasTool(toolName) &&
			te.extToolProvider != nil && te.extToolProvider.FindModuleByToolName(toolName) != nil {
			logger.Sugar.Warnw("[工具] 名称冲突，内置优先", "tool", toolName)
			builtinResults, bErr := te.executeBuiltinToolByName(decision, toolName, toolArgs, bctx)
			if bErr != nil {
				logger.Sugar.Warnw("内置工具执行失败", "error", bErr, "tool", toolName)
				results = append(results, types.ToolResult{Success: false, ToolName: toolName, Error: bErr.Error()})
			} else {
				results = append(results, builtinResults...)
			}
			return results, nil
		}

		// 先尝试插件工具
		if te.pluginExecutor != nil {
			// 异步工具：后台执行，立即返回"任务已启动"，完成后通过 asyncNotifyFn 通知 Planner。
			// 同会话前一个异步任务尚未完成时，本次请求直接丢弃（不排队、不启动）。
			if te.pluginExecutor.IsAsyncTool(toolName) {
				launched, skipMsg := te.launchAsyncPluginTool(toolName, toolArgs, processedMsg)
				if launched {
					logger.Sugar.Infow("异步插件工具已启动，后台执行", "tool", toolName)
					results = append(results, types.ToolResult{
						Success:  true,
						Status:   types.ToolStatusStarted,
						ToolName: toolName,
						Result:   "任务已启动，正在后台执行，完成后会告知结果",
					})
				} else {
					logger.Sugar.Infow("异步插件工具已忽略（同会话前一个仍在执行）", "tool", toolName, "msg", skipMsg)
					results = append(results, types.ToolResult{
						Success:  true,
						Status:   types.ToolStatusSkipped,
						ToolName: toolName,
						Result:   skipMsg,
					})
				}
			} else {
				pluginResults, err := te.executePluginToolByName(toolName, toolArgs, processedMsg)
				handled := false
				if err == nil {
					results = append(results, pluginResults...)
					handled = true
				} else if te.extToolProvider != nil && te.extToolProvider.FindModuleByToolName(toolName) != nil {
					// 插件未提供该工具，尝试扩展模块工具（如 computer_use）
					extResults, extErr := te.ExecuteExtensionToolByName(toolName, toolArgs, processedMsg)
					if extErr != nil {
						logger.Sugar.Warnw("扩展工具执行失败", "error", extErr, "tool", toolName)
						results = append(results, types.ToolResult{
							Success:  false,
							ToolName: toolName,
							Error:    extErr.Error(),
						})
					} else {
						results = append(results, extResults...)
					}
					handled = true
				} else if te.mcpToolProvider != nil {
					// 插件、扩展未命中，尝试 MCP 工具
					env := "group"
					if bctx != nil && bctx.Platform == "local" {
						env = "local"
					}
					serverID, ok := "", false
					if finder, envOK := te.mcpToolProvider.(mcpEnvFinder); envOK {
						serverID, ok = finder.FindServerByToolNameInEnv(toolName, env)
					} else {
						serverID, ok = te.mcpToolProvider.FindServerByToolName(toolName)
					}
					if ok {
						mcpResults, mcpErr := te.executeMcpTool(serverID, toolName, toolArgs, processedMsg, bctx)
						if mcpErr != nil {
							logger.Sugar.Warnw("MCP 工具执行失败", "error", mcpErr, "tool", toolName)
							results = append(results, types.ToolResult{
								Success:  false,
								ToolName: toolName,
								Error:    mcpErr.Error(),
							})
						} else {
							results = append(results, mcpResults...)
						}
						handled = true
					}
				}

				// MCP 也未命中（或未接入）：回退内置工具
				if !handled {
					if te.builtinTools != nil && te.builtinTools.HasTool(toolName) {
						logger.Sugar.Infow("插件未找到工具，回退到内置工具", "tool", toolName)
						builtinResults, bErr := te.executeBuiltinToolByName(decision, toolName, toolArgs, bctx)
						if bErr != nil {
							logger.Sugar.Warnw("内置工具执行失败", "error", bErr, "tool", toolName)
							results = append(results, types.ToolResult{
								Success:  false,
								ToolName: toolName,
								Error:    bErr.Error(),
							})
						} else {
							results = append(results, builtinResults...)
						}
					} else {
						logger.Sugar.Warnw("工具执行失败", "error", err, "tool", toolName)
						results = append(results, types.ToolResult{
							Success:  false,
							ToolName: toolName,
							Error:    err.Error(),
						})
					}
				}
			}
		} else if te.builtinTools != nil {
			builtinResults, err := te.executeBuiltinToolByName(decision, toolName, toolArgs, bctx)
			if err != nil {
				logger.Sugar.Warnw("内置工具执行失败", "error", err, "tool", toolName)
				results = append(results, types.ToolResult{
					Success:  false,
					ToolName: toolName,
					Error:    err.Error(),
				})
			} else {
				results = append(results, builtinResults...)
			}
		}
	}

	if len(results) > 0 {
		logger.Sugar.Infow("工具执行完成", "count", len(results))
	}
	return results, nil
}

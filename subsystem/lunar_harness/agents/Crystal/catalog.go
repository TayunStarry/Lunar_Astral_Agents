package Crystal

// catalog.go 琉璃智能体的工具声明、执行器与工具清单。
//
// 工具声明归智能体：静态工具在 init 中登记，扩展应用清单由 provider 按运行时状态
// 重新计算；执行器同样由本包提供，链与装配层只做查表，不硬编码工具目录。

import (
	"context"

	"LunarSubsystem/LunarHarness/engine/resourcehub"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
	"LunarSubsystem/LunarHarness/protocol/toolreg"
)

func init() {
	toolreg.Register(AgentID, toolreg.Schema{
		Name:        ToolConfigManage,
		Description: "调控本地配置文件：查看、读取或按点分路径修改；写回前校验并保留可回退副本。",
		Parameters:  configManageSchema(),
	})
	toolreg.Register(AgentID, toolreg.Schema{
		Name:        ToolFetchResources,
		Description: resourcehub.ToolDescription(),
		Parameters:  resourcehub.ToolSchema(),
	})
	toolreg.RegisterProvider(AgentID, programSchemas)
	registerExecutors()
}

// registerExecutors 把工具执行器注册进全局注册表。
func registerExecutors() {
	toolreg.RegisterExecutor(ToolConfigManage, func(_ context.Context, args map[string]any) (any, error) {
		return executeConfigManage(args).JSON(), nil
	})
	toolreg.RegisterExecutor(ToolUseTheProgram, func(_ context.Context, args map[string]any) (any, error) {
		return executeUseTheProgram(args).JSON(), nil
	})
}

// ToolCatalog 返回琉璃智能体的工具清单（供控制台「工具列表」屏展示）。
func ToolCatalog() []agentinfo.Agent {
	return []agentinfo.Agent{{
		ID: AgentID, Name: Role,
		Note:  "琉璃人格：调控 local_data/config 下的现行配置文件，统一调用 LTPX 扩展应用，并可查询资源句柄。",
		Tools: agentinfo.ToolsFromRegistry(AgentID),
	}}
}

// toolDefinitions 把注册表里的声明转换为模型工具定义。
func toolDefinitions() []agentbase.ToolDefinition {
	schemas := toolreg.Schemas(AgentID)
	defs := make([]agentbase.ToolDefinition, 0, len(schemas))
	for _, schema := range schemas {
		defs = append(defs, agentbase.ToolDefinition{
			Type: "function",
			Function: agentbase.ToolFunctionDef{
				Name:        schema.Name,
				Description: schema.Description,
				Parameters:  schema.Parameters,
			},
		})
	}
	return defs
}

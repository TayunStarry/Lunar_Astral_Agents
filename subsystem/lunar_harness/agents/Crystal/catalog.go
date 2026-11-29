package Crystal

// catalog.go 琉璃人格的工具清单与模型工具定义。
//
// 工具声明与执行器统一在 tools.go 登记；本文件只负责把注册表里的声明
// 转换为控制台清单与模型工具定义。

import (
	"LunarSubsystem/LunarHarness/protocol/agentbase"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
	"LunarSubsystem/LunarHarness/protocol/toolreg"
)

// ToolCatalog 返回琉璃人格可调用的工具清单（供控制台「工具列表」屏展示）。
func ToolCatalog() []agentinfo.Agent {
	return []agentinfo.Agent{{
		ID: AgentID, Name: Role,
		Note: "琉璃人格的工具：文件编辑、故事创作、配置调控、桌面操作与 LTPX 扩展应用，" +
			"并可查询资源句柄、书写双人格共享日记。",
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

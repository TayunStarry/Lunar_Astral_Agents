package webui

import (
	"net/http"

	"YaraFlow/internal/config"
	"YaraFlow/internal/extension"
	"YaraFlow/internal/mcp"
	"YaraFlow/internal/plugin"
	"YaraFlow/internal/psyche"
)

// ToolDefProvider 工具定义来源（内置工具注册表实现）
type ToolDefProvider interface {
	GetToolDefinitions() []config.ToolDefData
}

// SetBuiltinToolProvider 注入内置工具定义来源
func (s *Server) SetBuiltinToolProvider(p ToolDefProvider) {
	s.builtinToolProvider = p
}

// SetOfficeToolCatalog 注入办公工具目录来源（传 psyche.OfficeToolCatalog）
func (s *Server) SetOfficeToolCatalog(fn func() []psyche.OfficeToolInfo) {
	s.officeToolCatalog = fn
}

// ToolOwnershipProvider 工具归属（由主程序用 tool 包实现注入，
// 避免 webui 反向依赖工具执行链）
type ToolOwnershipProvider interface {
	DescribeOwnership(def config.ToolDefData) string
}

// SetToolOwnershipProvider 注入工具归属计算
func (s *Server) SetToolOwnershipProvider(p ToolOwnershipProvider) {
	s.toolOwnership = p
}

// toolCatalogItem 工具目录条目：工具定义 + 来源 / 场景 / 归属 / 授予条件
type toolCatalogItem struct {
	Source string   `json:"source"` // builtin | plugin | extension | mcp | office
	Scope  string   `json:"scope"`  // chat（聊天机器人）| work（办公任务）
	Owner  string   `json:"owner"`  // planner | office
	Access []string `json:"access,omitempty"`
	config.ToolDefData
}

// handleTools 处理 /api/tools：汇总所有已注册的工具
func (s *Server) handleTools(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		jsonError(w, 405, "Method not allowed")
		return
	}

	tools := make([]toolCatalogItem, 0, 96)
	counts := map[string]int{
		"builtin": 0, "plugin": 0, "extension": 0, "mcp": 0, "office": 0,
		"chat": 0, "work": 0, "planner": 0,
	}
	appendTools := func(source string, defs []config.ToolDefData) {
		for _, def := range defs {
			owner := "planner"
			if s.toolOwnership != nil {
				owner = s.toolOwnership.DescribeOwnership(def)
			}
			tools = append(tools, toolCatalogItem{
				Source:      source,
				Scope:       "chat",
				Owner:       owner,
				ToolDefData: def,
			})
			counts[source]++
			counts["chat"]++
		}
	}

	if s.builtinToolProvider != nil {
		appendTools("builtin", s.builtinToolProvider.GetToolDefinitions())
	}
	if plugin.DefaultPluginManager != nil {
		appendTools("plugin", plugin.DefaultPluginManager.GetAllToolDefinitions())
	}
	if s.extensionManager != nil {
		infos := s.extensionManager.ExtensionToolDefs()
		defs := make([]config.ToolDefData, 0, len(infos))
		for _, info := range infos {
			defs = append(defs, extensionToolDefData(info))
		}
		appendTools("extension", defs)
	}
	if s.mcpManager != nil {
		// 群环境全量（groupID 为空 = 不做群白名单过滤）
		appendTools("mcp", s.mcpManager.ToolDefsForEnv(mcp.EnvGroup, ""))
		// 办公环境的 MCP 工具单独算进 work 场景：办公不做 deferred / 白名单
		for _, def := range s.mcpManager.OfficeToolDefs() {
			tools = append(tools, toolCatalogItem{
				Source:      "mcp",
				Scope:       "work",
				Owner:       "office",
				ToolDefData: def,
			})
			counts["mcp"]++
			counts["work"]++
			counts["office"]++
		}
	}
	// 办公工具不参与聊天，只按工单动态授予，单独作为 work 场景列出
	if s.officeToolCatalog != nil {
		for _, info := range s.officeToolCatalog() {
			tools = append(tools, toolCatalogItem{
				Source:      "office",
				Scope:       "work",
				Owner:       "office",
				Access:      info.Access,
				ToolDefData: info.ToolDefData,
			})
			counts["office"]++
			counts["work"]++
		}
	}

	// 统计归属：常驻 Planner / 办公
	for _, item := range tools {
		counts[item.Owner]++
	}

	counts["total"] = len(tools)
	jsonResponse(w, map[string]any{
		"success": true,
		"tools":   tools,
		"counts":  counts,
	})
}

// extensionToolDefData 将扩展模块工具定义转换为统一结构
func extensionToolDefData(info extension.ExtensionToolInfo) config.ToolDefData {
	def := config.ToolDefData{
		Name:        info.Tool.Name,
		Description: info.Tool.Description,
		Visibility:  info.Tool.Visibility,
		ToolType:    info.Tool.ToolType,
		Group:       info.Tool.Group,
		Guide:       info.Tool.Guide,
	}
	for _, p := range info.Tool.Parameters {
		def.Parameters = append(def.Parameters, config.ToolParamData{
			Name:        p.Name,
			Type:        p.Type,
			Description: p.Description,
			Required:    p.Required,
		})
	}
	return def
}

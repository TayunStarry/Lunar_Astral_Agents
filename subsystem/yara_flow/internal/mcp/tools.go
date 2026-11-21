package mcp

import (
	"encoding/json"
	"strings"

	"YaraFlow/internal/config"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

// toolGroupTag 把 MCP 工具归属标在 ToolDefData.Group 上，形如 "mcp:<serverID>"，
// 用于决策链归组展示与跨服务器区分。
func toolGroupTag(serverID string) string {
	return "mcp:" + serverID
}

// toolToDefData 把 MCP 服务器上报的工具转成决策链统一的 ToolDefData。
// 工具名保持原样（稳定），归属通过 Group 表达；visible=false 时标记为 deferred，
// 靠 tool_search 发现后动态注入，不常驻占 FC token。
// toolPrefix 工具的命名空间前缀：优先用服务器名称，没填名称时退回 ID，
// 避免多个服务器同名工具互相覆盖，也避免和内置工具重名（重名时内置工具会先命中）。
func toolPrefix(cfg Server) string {
	if name := strings.TrimSpace(cfg.Name); name != "" {
		return name
	}
	return strings.TrimSpace(cfg.ID)
}

func toolToDefData(cfg Server, t mcpgo.Tool) config.ToolDefData {
	td := config.ToolDefData{
		Name:        t.Name,
		Description: t.Description,
		Group:       toolGroupTag(cfg.ID),
		ToolType:    "mcp",
		Visibility:  "visible",
	}
	// 域代理已移除：MCP 工具直接归 Planner，归属只体现在 Group（mcp:<serverID>）。
	if !cfg.Visible {
		td.Visibility = "deferred"
	}
	// 命名空间前缀：避免多个服务器同名工具互相覆盖，也方便 LLM 识别来源。
	if prefix := toolPrefix(cfg); prefix != "" {
		td.Name = prefix + "_" + t.Name
		td.Description = "[来源: " + prefix + "] " + t.Description
	}

	// 解析参数：Properties 是 map[string]any，每个值为 JSON Schema 描述（type/description/...）
	props := t.InputSchema.Properties
	for name, raw := range props {
		schema, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		param := config.ToolParamData{
			Name:        name,
			Type:        typeOf(schema),
			Description: descOf(schema),
		}
		for _, req := range t.InputSchema.Required {
			if req == name {
				param.Required = true
				break
			}
		}
		td.Parameters = append(td.Parameters, param)
	}
	return td
}

// typeOf 提取 JSON Schema 的类型（支持数组元素类型）。
func typeOf(schema map[string]any) string {
	typ, _ := schema["type"].(string)
	if typ == "array" {
		if items, ok := schema["items"].(map[string]any); ok {
			if itemType, _ := items["type"].(string); itemType != "" {
				return "array<" + itemType + ">"
			}
		}
		return "array"
	}
	if typ == "" {
		// 无显式 type 时按 enums 推断
		if _, ok := schema["enum"]; ok {
			return "enum"
		}
		return "any"
	}
	return typ
}

// descOf 提取 JSON Schema 的描述。
func descOf(schema map[string]any) string {
	desc, _ := schema["description"].(string)
	if desc != "" {
		return strings.TrimSpace(desc)
	}
	// 回退到 enum 枚举项
	if enums, ok := schema["enum"].([]any); ok {
		var items []string
		for _, v := range enums {
			switch val := v.(type) {
			case string:
				items = append(items, val)
			default:
				if b, err := json.Marshal(val); err == nil {
					items = append(items, string(b))
				}
			}
		}
		return "可选值: " + strings.Join(items, " / ")
	}
	return ""
}

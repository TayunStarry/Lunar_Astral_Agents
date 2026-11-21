package Crystal

// config_tool.go config_manage 工具：列出 / 读取 / 按路径更新配置文件。
//
// 输入输出都走统一原语的 JSON 形态；校验与备份在 config_files.go 内完成，
// 本文件只做参数解析与结果文案。

import (
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
)

// configManageSchema 配置调控工具声明。
func configManageSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"action": map[string]any{
				"type":        "string",
				"description": "list=列出可调控配置；read=读取单个配置；update=按路径更新单个配置",
				"enum":        []string{configActionList, configActionRead, configActionUpdate},
			},
			"file": map[string]any{
				"type":        "string",
				"description": "配置文件名（read / update 必填），如 general.yaml、painter.yaml、layout.yaml",
			},
			"changes": map[string]any{
				"type":        "array",
				"description": "update 时的修改列表，每项一处改动",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":  map[string]any{"type": "string", "description": "点分路径（如 system.developer），只允许在对象内定位"},
						"value": map[string]any{"description": "新值（字符串 / 数字 / 布尔 / 数组 / 对象 / null）"},
					},
					"required": []string{"path", "value"},
				},
			},
		},
		"required": []string{"action"},
	}
}

// executeConfigManage 执行一次配置调控。
func executeConfigManage(args map[string]any) agentdispatch.Result {
	action := strings.ToLower(argString(args, "action"))
	switch action {
	case configActionList:
		return agentdispatch.Success(ConfigOverviewText(), nil)
	case configActionRead:
		name := argString(args, "file")
		if name == "" {
			return agentdispatch.Failure("read 需要提供 file", nil)
		}
		text, err := readConfigDocument(name)
		if err != nil {
			return agentdispatch.Failure(err.Error(), nil)
		}
		return agentdispatch.Success("【"+name+"】\n"+text, nil)
	case configActionUpdate:
		name := argString(args, "file")
		if name == "" {
			return agentdispatch.Failure("update 需要提供 file", nil)
		}
		changes, err := parseConfigChanges(args["changes"])
		if err != nil {
			return agentdispatch.Failure(err.Error(), nil)
		}
		backup, err := updateConfigDocument(name, changes)
		if err != nil {
			return agentdispatch.Failure(err.Error(), nil)
		}
		paths := make([]string, 0, len(changes))
		for _, change := range changes {
			paths = append(paths, change.Path)
		}
		text := fmt.Sprintf("已更新 %s：%s\n回退副本：%s", name, strings.Join(paths, "、"), backup)
		if name == "general.yaml" || name == "painter.yaml" {
			text += "\n提示：这类运行参数在下次启动时生效，需要重启后才能看到效果。"
		}
		return agentdispatch.Success(text, nil)
	default:
		return agentdispatch.Failure("action 只能取 list / read / update", nil)
	}
}

// parseConfigChanges 解析 changes 数组。
func parseConfigChanges(raw any) ([]configChange, error) {
	items, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("changes 必须是数组，每项包含 path 与 value")
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("changes 不能为空")
	}
	changes := make([]configChange, 0, len(items))
	for i, item := range items {
		entry, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("changes[%d] 必须是对象", i)
		}
		path := argString(entry, "path")
		if path == "" {
			return nil, fmt.Errorf("changes[%d] 缺少 path", i)
		}
		value, exists := entry["value"]
		if !exists {
			return nil, fmt.Errorf("changes[%d] 缺少 value", i)
		}
		changes = append(changes, configChange{Path: path, Value: value})
	}
	return changes, nil
}

// argString 读取字符串参数。
func argString(args map[string]any, key string) string {
	value, _ := args[key].(string)
	return strings.TrimSpace(value)
}

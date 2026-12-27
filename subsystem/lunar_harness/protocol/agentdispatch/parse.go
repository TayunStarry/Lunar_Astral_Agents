package agentdispatch

// parse.go 统一输入的解析与合法性校验。
//
// 解析限定四个字段：未知字段、字段类型不符一律判为格式错误。
// type 只用于带分支的聚合工具，非分支工具可以省略；handle / details 缺省时按规范语义取空数组与 false。

import (
	"fmt"
	"sort"
	"strings"
)

// allowedFields 统一输入允许出现的字段集合。
var allowedFields = map[string]bool{
	FieldType:        true,
	FieldInstruction: true,
	FieldHandle:      true,
	FieldDetails:     true,
}

// Parse 解析并校验统一输入原语。
func Parse(args map[string]any) (Call, error) {
	call := Call{Handle: []string{}}
	if err := rejectUnknownFields(args); err != nil {
		return Call{}, err
	}
	if raw, exists := args[FieldType]; exists {
		// 契约里 type 是一个字符串；模型偶尔会写成单元素数组（如 ["search"]），
		// 这里只把「唯一元素」归一化成字符串，多元素或非字符串仍判格式错误。
		switch value := raw.(type) {
		case string:
			call.Type = strings.TrimSpace(value)
		case []any, []string:
			single, ok := singleTypeValue(value)
			if !ok {
				return Call{}, ErrTypeType
			}
			call.Type = strings.TrimSpace(single)
		default:
			return Call{}, ErrTypeType
		}
	}
	if raw, exists := args[FieldInstruction]; exists && raw != nil {
		text, ok := raw.(string)
		if !ok {
			return Call{}, ErrInstructionType
		}
		call.Instruction = strings.TrimSpace(text)
		if hasControlRunes(call.Instruction) {
			return Call{}, ErrInstructionControl
		}
	}
	if raw, exists := args[FieldHandle]; exists && raw != nil {
		handles, err := parseHandles(raw)
		if err != nil {
			return Call{}, err
		}
		call.Handle = handles
	}
	if raw, exists := args[FieldDetails]; exists && raw != nil {
		details, ok := parseFlag(raw)
		if !ok {
			return Call{}, ErrDetailsType
		}
		call.Details = details
	}
	return call, nil
}

// parseFlag 解析布尔开关。
//
// 模型偶尔把 false 写成字符串 "False"：这种参数风格漂移不该让整次请求被判
// 格式错误，否则人格会以为任务没传出去，再发起一次同样的创作。
func parseFlag(raw any) (bool, bool) {
	switch value := raw.(type) {
	case bool:
		return value, true
	case string:
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "true":
			return true, true
		case "false":
			return false, true
		}
	case float64:
		if value == 0 {
			return false, true
		}
		if value == 1 {
			return true, true
		}
	}
	return false, false
}

// Schema 构造带分支聚合工具的统一输入 schema。
//
// branchDesc 描述 type 的取值含义；branches 非空时写入枚举；
// handleDesc 用于补充该工具对目标句柄的额外约定。
func Schema(branchDesc string, branches []string, instructionDesc, handleDesc string) map[string]any {
	properties := unifiedProperties(instructionDesc, handleDesc)
	properties[FieldType] = map[string]any{
		"type":        "string",
		"description": branchDesc + "（type 是单个字符串，只能取一个枚举值，不要传数组）",
		"enum":        append([]string(nil), branches...),
	}
	return map[string]any{
		"type":       "object",
		"properties": properties,
		"required":   []string{FieldType, FieldInstruction, FieldHandle, FieldDetails},
	}
}

// SingleSchema 构造非分支工具的统一输入 schema：没有分支可选时不暴露 type。
func SingleSchema(instructionDesc, handleDesc string) map[string]any {
	return map[string]any{
		"type":       "object",
		"properties": unifiedProperties(instructionDesc, handleDesc),
		"required":   []string{FieldInstruction, FieldHandle, FieldDetails},
	}
}

// unifiedProperties 构造 instruction / handle / details 三个共用字段。
func unifiedProperties(instructionDesc, handleDesc string) map[string]any {
	handleText := defaultHandleDesc
	if strings.TrimSpace(handleDesc) != "" {
		handleText += " " + strings.TrimSpace(handleDesc)
	}
	return map[string]any{
		FieldInstruction: map[string]any{"type": "string", "description": instructionDesc},
		FieldHandle: map[string]any{
			"type":        "array",
			"items":       map[string]any{"type": "string"},
			"description": handleText,
		},
		FieldDetails: map[string]any{
			"type":        "boolean",
			"description": defaultDetailsDesc,
			"default":     false,
		},
	}
}

// rejectUnknownFields 拒绝规范以外的输入字段。
func rejectUnknownFields(args map[string]any) error {
	unknown := make([]string, 0)
	for name := range args {
		if !allowedFields[name] {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	sort.Strings(unknown)
	return fmt.Errorf("%s；收到不支持的字段：%s", unknownFieldHint, strings.Join(unknown, "、"))
}

// singleTypeValue 取单元素数组里的唯一条目；元素多于一个或不是字符串时返回 false。
func singleTypeValue(raw any) (string, bool) {
	items := make([]string, 0, 1)
	switch value := raw.(type) {
	case []string:
		items = append(items, value...)
	case []any:
		for _, item := range value {
			text, ok := item.(string)
			if !ok {
				return "", false
			}
			items = append(items, text)
		}
	default:
		return "", false
	}
	if len(items) != 1 {
		return "", false
	}
	return items[0], true
}

// parseHandles 解析 handle 字段：只接受字符串数组，空元素会被丢弃。
func parseHandles(raw any) ([]string, error) {
	switch value := raw.(type) {
	case []string:
		return trimHandles(value), nil
	case []any:
		items := make([]string, 0, len(value))
		for _, item := range value {
			text, ok := item.(string)
			if !ok {
				return nil, ErrHandleItem
			}
			items = append(items, text)
		}
		return trimHandles(items), nil
	}
	return nil, ErrHandleType
}

// trimHandles 去掉首尾空白并丢弃空元素。
func trimHandles(items []string) []string {
	handles := make([]string, 0, len(items))
	for _, item := range items {
		if text := strings.TrimSpace(item); text != "" {
			handles = append(handles, text)
		}
	}
	return handles
}

// hasControlRunes 判断文本是否含控制字符（换行、制表与回车除外）。
func hasControlRunes(text string) bool {
	for _, char := range text {
		if char == '\n' || char == '\t' || char == '\r' {
			continue
		}
		if char < 0x20 || char == 0x7f {
			return true
		}
	}
	return false
}

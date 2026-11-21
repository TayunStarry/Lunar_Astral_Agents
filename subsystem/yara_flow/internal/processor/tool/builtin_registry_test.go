package tool

import (
	"testing"

	"YaraFlow/internal/config"
)

// 同一作用域同名注册是冲突，保留先注册的定义，不静默覆盖。
func TestBuiltinAddToolKeepsFirstDefinition(t *testing.T) {
	r := newBareBuiltinRegistry()
	handlerCalls := ""
	r.addTool("x", builtinToolEntry{
		Def: config.ToolDefData{Name: "x", Description: "第一个"},
		Handler: func(map[string]any, *BuiltinToolContext) (string, error) {
			handlerCalls = "first"
			return "", nil
		},
	})
	r.addTool("x", builtinToolEntry{
		Def: config.ToolDefData{Name: "x", Description: "第二个"},
		Handler: func(map[string]any, *BuiltinToolContext) (string, error) {
			handlerCalls = "second"
			return "", nil
		},
	})

	var got string
	for _, def := range r.GetToolDefinitions() {
		if def.Name == "x" {
			got = def.Description
		}
	}
	if got != "第一个" {
		t.Fatalf("重复注册应保留先注册的定义，实际 %q", got)
	}
	if _, err := r.Execute("x", nil, nil); err != nil {
		t.Fatal(err)
	}
	if handlerCalls != "second" {
		t.Fatalf("处理器应更新为最新实现，实际 %q", handlerCalls)
	}
}

package processor

import (
	"testing"

	"YaraFlow/internal/config"
	"YaraFlow/internal/processor/tool"
)

// 注意：parseLimitArg 现在是 tool 包中的未导出函数，无法直接测试。
// 如需测试，请将测试移至 tool 包中。

func TestNewBuiltinToolRegistry(t *testing.T) {
	registry := tool.NewBuiltinToolRegistry()
	if registry == nil {
		t.Error("expected non-nil registry")
	}
	tools := registry.GetToolDefinitions()
	if len(tools) == 0 {
		t.Error("expected at least tool_search to be registered")
	}
}

func TestBuiltinToolRegistryHasTool(t *testing.T) {
	registry := tool.NewBuiltinToolRegistry()
	if !registry.HasTool("tool_search") {
		t.Error("expected tool_search to be registered")
	}
	if registry.HasTool("nonexistent") {
		t.Error("expected nonexistent tool to not be found")
	}
}

func TestBuiltinToolRegistryGetDeferredToolNames(t *testing.T) {
	registry := tool.NewBuiltinToolRegistry()
	names := registry.GetDeferredToolNames()
	// 取决于配置，deferred tools 数量可能为 0
	// 只验证不 panic，不做数量断言
	_ = names
}

func TestBuiltinToolRegistryGetVisibleToolDefinitions(t *testing.T) {
	registry := tool.NewBuiltinToolRegistry()
	defs := registry.GetVisibleToolDefinitions()
	if len(defs) == 0 {
		t.Error("expected at least one visible definition")
	}
	// 工具按归属直接给 Planner：能力工具常驻，不该再出现"域入口"。
	byName := make(map[string]config.ToolDefData, len(defs))
	for _, d := range defs {
		byName[d.Name] = d
		// tool_search 不再对 Planner 暴露（工具少，全部按归属直接可见）
		if d.Name == "tool_search" {
			t.Error("tool_search 不应出现在 Planner 的可见工具里")
		}
	}
	for _, name := range []string{"describe_image", "send_emoji", "life_status"} {
		if _, ok := byName[name]; !ok {
			t.Errorf("直接模式下的工具 %s 应在 Planner 可见工具里", name)
		}
	}
	if _, ok := byName["info"]; ok {
		t.Error("域代理已移除，不该再注册 info 入口")
	}
}

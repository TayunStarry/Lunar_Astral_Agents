package Vision

// media_test.go 视觉理解智能体的单元测试：工具边界。

import "testing"

// TestToolCatalogVisionOnly 视觉理解只能暴露视觉链路工具，不能混入文件 / 归档能力。
func TestToolCatalogVisionOnly(t *testing.T) {
	agents := ToolCatalog()
	if len(agents) != 1 {
		t.Fatalf("应只有一个视觉理解智能体，实际 %d", len(agents))
	}
	agent := agents[0]
	if agent.ID != "vision" {
		t.Fatalf("智能体标识错误: %s", agent.ID)
	}
	names := map[string]bool{}
	for _, tool := range agent.Tools {
		names[tool.Name] = true
	}
	for _, want := range []string{ToolDescribe, ToolAsk, ToolWatch} {
		if !names[want] {
			t.Fatalf("缺少视觉工具 %s", want)
		}
	}
	for _, forbidden := range []string{"file_read", "archive_create", "gguf_metadata"} {
		if names[forbidden] {
			t.Fatalf("视觉理解不应持有非视觉工具 %s", forbidden)
		}
	}
}

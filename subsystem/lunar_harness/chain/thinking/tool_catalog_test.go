package thinking

// tool_catalog_test.go 钉住工具目录的三个事实：
//  1. 记忆者不是独立智能体，不出现在工具列表；
//  2. 月华没有委派琉璃的工具，点名琉璃的对话在路由层直接交给琉璃；
//  3. 琉璃以独立智能体出现，并声明配置调控与扩展应用两个工具。

import (
	"testing"

	"LunarSubsystem/LunarHarness/agents/Crystal"
)

func TestToolCatalogIncludesCrystalAndExcludesMemorizer(t *testing.T) {
	catalog := ToolCatalog()

	for _, agent := range catalog {
		if agent.ID == "memorizer" || agent.Name == "记忆者" {
			t.Fatalf("记忆者只是记忆入库流程，不应作为智能体出现在工具列表: %#v", agent)
		}
	}

	var dialogueTools []string
	for _, agent := range catalog {
		if agent.ID != "dialogue" {
			continue
		}
		for _, tool := range agent.Tools {
			dialogueTools = append(dialogueTools, tool.Name)
		}
	}
	if len(dialogueTools) == 0 {
		t.Fatal("月华工具清单为空")
	}
	for _, banned := range []string{"crystal_ops", "config_manage", "use_the_program"} {
		if containsToolName(dialogueTools, banned) {
			t.Fatalf("月华不应再持有琉璃的工具 %s：%v", banned, dialogueTools)
		}
	}
}

func TestCrystalToolCatalog(t *testing.T) {
	catalog := Crystal.ToolCatalog()
	if len(catalog) != 1 || catalog[0].ID != Crystal.AgentID {
		t.Fatalf("琉璃工具目录应只有 %s 一个智能体，实际 %#v", Crystal.AgentID, catalog)
	}
	names := make([]string, 0, len(catalog[0].Tools))
	for _, tool := range catalog[0].Tools {
		names = append(names, tool.Name)
	}
	for _, want := range []string{Crystal.ToolConfigManage, Crystal.ToolUseTheProgram} {
		if !containsToolName(names, want) {
			t.Fatalf("琉璃工具清单缺少 %s：%v", want, names)
		}
	}
}

func containsToolName(names []string, target string) bool {
	for _, name := range names {
		if name == target {
			return true
		}
	}
	return false
}

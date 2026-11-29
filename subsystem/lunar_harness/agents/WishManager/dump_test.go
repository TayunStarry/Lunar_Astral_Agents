package WishManager

// dump_test.go 愿望管理的上下文导出：导出必须读自己的上下文。

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/wishchain"
	"LunarSubsystem/LunarHarness/internal/testenv"
	"LunarSubsystem/LunarHarness/protocol/agentdump"
)

// TestExportUsesOwnContext 注册后导出返回愿望管理自己的上下文。
func TestExportUsesOwnContext(t *testing.T) {
	testenv.Isolate(t)
	wishchain.Reset()
	recordRun("把看电影的愿望提到最高优先级", Result{OK: true, Action: "priority", Summary: "已提到 P0"}, nil)

	out, err := agentdump.Export(AgentID, false)
	if err != nil {
		t.Fatalf("愿望管理应已登记导出目标: %v", err)
	}
	if !strings.Contains(out, `"kind": "wish-chain-context"`) {
		t.Fatalf("导出未返回愿望链路上下文: %s", out)
	}
	if !strings.Contains(out, "把看电影的愿望提到最高优先级") {
		t.Fatalf("导出应包含本轮指令: %s", out)
	}
	if !strings.Contains(out, `"moods"`) {
		t.Fatalf("导出应包含两人格的心情: %s", out)
	}
	if strings.Contains(out, "月华主上下文") {
		t.Fatalf("导出不应回落到对话者上下文: %s", out)
	}
}

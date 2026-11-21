package console

import (
	"fmt"
	"testing"

	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// 覆盖：数据导出屏的每个可导出对象都必须是**列表里可选的一行**，
// 智能体清单与 agentinfo 登记一致，并且底栏键位数量受控。
//
// 背景（用户实测反馈）：把各导出动作挂到底栏快捷键上会被挤爆——
// 底部键位栏在与右侧状态争宽时会被截断（layout.go composeRule 的取舍顺序是
// 「状态不可丢、键位可压缩」），动作一多就被截掉，用户既看不到也按不到。
// 因此约定：动作在列表里（回车即可），底栏只留通用的「选择 / 导出 / 返回」。
func TestDumpScreenActionsAreListEntries(t *testing.T) {
	kinds := map[dumpKind]bool{}
	agentKeys := map[string]bool{}
	for _, opt := range dumpOptionList {
		kinds[opt.kind] = true
		if opt.title == "" {
			t.Fatalf("条目缺少标题: %#v", opt)
		}
		if opt.desc == "" {
			t.Fatalf("条目 %s 缺少说明", opt.title)
		}
		if opt.hotkey == "" {
			t.Fatalf("条目 %s 缺少热键（列表中应显示其键位）", opt.title)
		}
		if opt.kind == dumpKindAgentContext {
			if opt.key == "" {
				t.Fatalf("智能体条目 %s 缺少 agent ID", opt.title)
			}
			if agentKeys[opt.key] {
				t.Fatalf("智能体 %s 重复导出", opt.key)
			}
			agentKeys[opt.key] = true
		}
	}
	for _, need := range []dumpKind{dumpKindLogs, dumpKindTranscript, dumpKindAgentContext} {
		if !kinds[need] {
			t.Fatalf("缺少取数通道 %d 的条目", need)
		}
	}

	// 清单 = agentinfo 中全部真实智能体，一项不多一项不少
	ids := agentinfo.AgentIDs()
	if len(ids) != len(agentKeys) {
		t.Fatalf("智能体导出项数量 %d 与登记数量 %d 不一致", len(agentKeys), len(ids))
	}
	for _, id := range ids {
		if !agentKeys[id] {
			t.Fatalf("智能体 %s 缺少导出项", id)
		}
	}
	// 旧的链级 / 功能分组不得残留
	for _, legacy := range []string{"web_search", "bilibili", "desktop", "web_crawler", "archive_reader", "core", "lunar"} {
		if agentKeys[legacy] {
			t.Fatalf("旧功能分组 %s 不应再作为导出项", legacy)
		}
	}

	// 底栏不得膨胀：只保留通用键位，导出动作不在此枚举
	keys := dumpKeys(dumpState{})
	if len(keys) > 3 {
		t.Fatalf("底栏键位过多（%d 条），会与右侧状态争宽被截断: %#v", len(keys), keys)
	}
	if rendered := dispWidth(keyHints(keys)); rendered > 40 {
		t.Fatalf("底栏键位渲染宽度 %d 列，占位过大（窄终端会被截断）", rendered)
	}
	// 导出进行中时只提示状态，不给可能误导的键位
	if running := dumpKeys(dumpState{running: true}); len(running) != 1 {
		t.Fatalf("进行中应只提示状态，实际 %d 条", len(running))
	}
}

// 覆盖：热键按下标查找，且每个热键都能唯一定位到条目。
//
// 依 hotkey 字段解析（而非行号）的意义：今后在列表中间插入新条目，
// 既有热键的位置不会漂移——用户记住的键位仍然有效。
func TestDumpHotkeyIndexIsFieldBased(t *testing.T) {
	seen := map[string]int{}
	for i, opt := range dumpOptionList {
		if prev, dup := seen[opt.hotkey]; dup {
			t.Fatalf("热键 %q 重复：条目 %d 与 %d", opt.hotkey, prev, i)
		}
		seen[opt.hotkey] = i
		if want := fmt.Sprintf("%02d", i+1); opt.hotkey != want {
			t.Fatalf("第 %d 项的编号应为 %s，实际 %s", i+1, want, opt.hotkey)
		}
		if got := dumpHotkeyIndex(opt.hotkey); got != i {
			t.Fatalf("热键 %q 定位错误: 期望 %d，实际 %d", opt.hotkey, i, got)
		}
	}

	// 未分配的编号、半截编号与空串必须返回 -1（调用方据此判断"不是完整热键"）
	for _, miss := range []string{"", "0", "1", "99", "x", "esc", "enter"} {
		if _, exists := seen[miss]; exists {
			continue
		}
		if got := dumpHotkeyIndex(miss); got != -1 {
			t.Fatalf("非热键 %q 不应命中，实际返回 %d", miss, got)
		}
	}

	// 固定前两项：01 原始日志、02 推理实况；03 起为第一个智能体
	if got := dumpHotkeyIndex("01"); got < 0 || dumpOptionList[got].kind != dumpKindLogs {
		t.Fatal("编号 01 应指向原始日志")
	}
	if got := dumpHotkeyIndex("02"); got < 0 || dumpOptionList[got].kind != dumpKindTranscript {
		t.Fatal("编号 02 应指向推理实况")
	}
	if got := dumpHotkeyIndex("03"); got < 0 || dumpOptionList[got].kind != dumpKindAgentContext {
		t.Fatal("编号 03 应指向智能体上下文")
	}
}

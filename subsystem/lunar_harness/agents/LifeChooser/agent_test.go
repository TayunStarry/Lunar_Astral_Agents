package LifeChooser

// agent_test.go 生活选择智能体的请求契约与解析失败路径。

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

func TestToolDefinitionsOnlyExposeCandidates(t *testing.T) {
	defs := toolDefinitions([]Candidate{
		{ID: "watch", Label: "看视频", Remaining: 2},
		{ID: "forum", Label: "逛论坛", Remaining: 1},
	})
	if len(defs) != 1 || defs[0].Function.Name != chooseToolName {
		t.Fatalf("应只有一个选择工具，实际 %+v", defs)
	}
	props := defs[0].Function.Parameters["properties"].(map[string]any)
	eventID := props["event_id"].(map[string]any)
	enum := eventID["enum"].([]string)
	if len(enum) != 2 || enum[0] != "watch" || enum[1] != "forum" {
		t.Fatalf("工具枚举应只包含候选事件，实际 %+v", enum)
	}
}

func TestDecisionFromReplyRejectsUnavailableEvent(t *testing.T) {
	reply := agentbase.Reply{ToolCalls: []agentbase.ToolCall{{
		Function: agentbase.ToolFunction{Name: chooseToolName, Arguments: `{"event_id":"creative"}`},
	}}}
	_, err := decisionFromReply(reply, []Candidate{{ID: "watch"}})
	if err == nil || !strings.Contains(err.Error(), "不可用") {
		t.Fatalf("应拒绝候选之外的事件，实际 %v", err)
	}
}

func TestDecisionFromReplyAcceptsCandidate(t *testing.T) {
	reply := agentbase.Reply{ToolCalls: []agentbase.ToolCall{{
		Function: agentbase.ToolFunction{Name: chooseToolName, Arguments: `{"event_id":"forum"}`},
	}}}
	id, err := decisionFromReply(reply, []Candidate{{ID: "watch"}, {ID: "forum"}})
	if err != nil || id != "forum" {
		t.Fatalf("应接受候选内事件，实际 id=%q err=%v", id, err)
	}
}

func TestDecisionFromReplyRejectsMissingTool(t *testing.T) {
	if _, err := decisionFromReply(agentbase.Reply{}, []Candidate{{ID: "watch"}}); err == nil {
		t.Fatal("未调用工具应返回错误")
	}
}

package LifeSpeaker

// agent_test.go 生活发言智能体的请求契约与解析失败路径。

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

func TestToolDefinitionsExposeChannels(t *testing.T) {
	defs := toolDefinitions()
	if len(defs) != 1 || defs[0].Function.Name != submitToolName {
		t.Fatalf("应只有一个发言工具，实际 %+v", defs)
	}
	props := defs[0].Function.Parameters["properties"].(map[string]any)
	channel := props["channel"].(map[string]any)
	enum := channel["enum"].([]string)
	if len(enum) != 2 || enum[0] != ChannelFrontend || enum[1] != ChannelBridge {
		t.Fatalf("投递方式枚举不正确: %+v", enum)
	}
}

func TestResultFromReplyRejectsEmptyText(t *testing.T) {
	reply := agentbase.Reply{ToolCalls: []agentbase.ToolCall{{
		Function: agentbase.ToolFunction{Name: submitToolName, Arguments: `{"text":"  ","channel":"frontend"}`},
	}}}
	if _, err := resultFromReply(reply); err == nil {
		t.Fatal("空正文应返回错误")
	}
}

func TestResultFromReplyRejectsUnknownChannel(t *testing.T) {
	reply := agentbase.Reply{ToolCalls: []agentbase.ToolCall{{
		Function: agentbase.ToolFunction{Name: submitToolName, Arguments: `{"text":"晚安","channel":"qq"}`},
	}}}
	_, err := resultFromReply(reply)
	if err == nil || !strings.Contains(err.Error(), "投递方式") {
		t.Fatalf("未知投递方式应返回错误，实际 %v", err)
	}
}

func TestResultFromReplyAccepts(t *testing.T) {
	reply := agentbase.Reply{ToolCalls: []agentbase.ToolCall{{
		Function: agentbase.ToolFunction{Name: submitToolName, Arguments: `{"text":"夜深了，早点休息。","channel":"bridge"}`},
	}}}
	result, err := resultFromReply(reply)
	if err != nil || result.Text != "夜深了，早点休息。" || result.Channel != ChannelBridge {
		t.Fatalf("解析结果不正确: %+v err=%v", result, err)
	}
}

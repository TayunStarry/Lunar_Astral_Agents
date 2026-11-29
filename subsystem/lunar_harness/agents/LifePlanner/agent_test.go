package LifePlanner

// agent_test.go 规划提交的校验：正文必须点名接手的那个，不能自己叫自己。

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/protocol/agentbase"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// replyWith 构造一条提交指定参数的规划工具调用回复。
func replyWith(owner, category, message string) agentbase.Reply {
	arguments := `{"owner":"` + owner + `","category":"` + category + `","message":"` + message + `"}`
	return agentbase.Reply{ToolCalls: []agentbase.ToolCall{{
		Function: agentbase.ToolFunction{Name: submitToolName, Arguments: arguments},
	}}}
}

// 归属月华时必须由琉璃开口叫「月华」；写成「琉璃，……」属于自己叫自己，应判失败。
func TestResultFromReplyRejectsSelfCall(t *testing.T) {
	abilities := []Ability{{ID: "watch", Label: "看视频", Owner: agentinfo.PersonaLunar}}

	if _, err := resultFromReply(replyWith(agentinfo.PersonaLunar, "watch", "琉璃，陪我看段深海纪录片吧。"), abilities); err == nil {
		t.Fatal("正文写成开口者自己的名字时应判失败")
	} else if !strings.Contains(err.Error(), agentinfo.SpeakerLunar) {
		t.Fatalf("错误信息应指出被点名者，实际 %v", err)
	}

	result, err := resultFromReply(replyWith(agentinfo.PersonaLunar, "watch", "月华，陪我看段深海纪录片吧。"), abilities)
	if err != nil {
		t.Fatalf("点名月华的正文应通过校验: %v", err)
	}
	if result.Owner != agentinfo.PersonaLunar || result.Message == "" {
		t.Fatalf("解析结果不正确: %+v", result)
	}
}

// 归属琉璃时必须叫「琉璃」，叫「月华」同样判失败。
func TestResultFromReplyChecksCrystalOwner(t *testing.T) {
	abilities := []Ability{{ID: "file_edit", Label: "整理文件", Owner: agentinfo.PersonaCrystal}}
	if _, err := resultFromReply(replyWith(agentinfo.PersonaCrystal, "file_edit", "月华，帮我理理这些文件吧。"), abilities); err == nil {
		t.Fatal("归属琉璃的规划正文却叫月华，应判失败")
	}
	if _, err := resultFromReply(replyWith(agentinfo.PersonaCrystal, "file_edit", "琉璃，帮我理理这些文件吧。"), abilities); err != nil {
		t.Fatalf("正确点名应通过校验: %v", err)
	}
}

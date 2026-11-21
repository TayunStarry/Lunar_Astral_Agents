package processor

import (
	"testing"

	"YaraFlow/internal/platform"
)

// 平台私聊是一对一：不受群聊触发率/自动回复开关影响。
func TestTriggerPrivateAlwaysReplies(t *testing.T) {
	cfg := makeTestConfig()
	cfg.Trigger.AutoReply = true
	cfg.Trigger.BaseFrequency = 0

	tc := NewTriggerController(cfg)
	msg := &platform.ProcessedMessage{
		Content:         "在吗",
		OriginalMessage: platform.Message{SenderID: "u1"},
	}
	res := tc.CheckTrigger(msg)
	if !res.ShouldReply || !res.ForceReply {
		t.Fatalf("私聊必须强制回复，got %+v", res)
	}
}

// 私聊不走"观望/克制"规则：即使自动回复关掉，也要回应。
func TestTimingGatePrivateAlwaysResponds(t *testing.T) {
	cfg := makeTestConfig()
	cfg.Trigger.AutoReply = false

	tg := NewTimingGate(cfg)
	msg := &platform.ProcessedMessage{
		Content:         "在吗",
		OriginalMessage: platform.Message{SenderID: "u1"},
	}
	res, err := tg.Evaluate(msg, "")
	if err != nil {
		t.Fatal(err)
	}
	if !res.ShouldRespond || res.Strategy != GateRespondNow {
		t.Fatalf("私聊应直接回应，got %+v", res)
	}
}

package life

// event_speak_test.go 随口说一句：前端推送 / 白名单桥接 / 无目标降级。

import (
	"context"
	"strings"
	"testing"
	"time"
)

func stubSpeak(t *testing.T, result SpeakResult) {
	t.Helper()
	speakHook = func(context.Context, SpeakRequest) (SpeakResult, error) {
		return result, nil
	}
}

func TestSpeakPushesFrontendAndRecords(t *testing.T) {
	resetLifeForTest(t)
	var pushed, recorded []string
	pushUtteranceHook = func(text string) { pushed = append(pushed, text) }
	recordUtteranceHook = func(text string) { recorded = append(recorded, text) }
	stubSpeak(t, SpeakResult{Text: "夜深了，早点休息。", Channel: SpeakChannelFrontend})

	run := &speakRun{}
	step, err := run.Next(context.Background(), Env{
		Now:         time.Unix(1_800_000_000, 0),
		MoodLabel:   "平静",
		LastRecords: map[string]string{"watch": "刚看完一集"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !step.Done || !strings.Contains(step.Record, "随口") {
		t.Fatalf("前端发言应完成并写活动记录，实际 %+v", step)
	}
	if len(pushed) != 1 || pushed[0] != "夜深了，早点休息。" {
		t.Fatalf("应推送到前端一次，实际 %+v", pushed)
	}
	if len(recorded) != 0 {
		t.Fatalf("前端推送由推送钩子写入近期记忆，不应重复只记一次，实际 %+v", recorded)
	}
}

func TestSpeakBridgeUsesRandomWhitelistTarget(t *testing.T) {
	resetLifeForTest(t)
	var pushed, recorded []string
	var instruction string
	pushUtteranceHook = func(text string) { pushed = append(pushed, text) }
	recordUtteranceHook = func(text string) { recorded = append(recorded, text) }
	whitelistTargetHook = func() (WhitelistTarget, bool) {
		return WhitelistTarget{Kind: "group", ID: 123456, Name: "测试群"}, true
	}
	bridgeSendHook = func(text string) (string, error) {
		instruction = text
		return "已投递", nil
	}
	stubSpeak(t, SpeakResult{Text: "忙完记得喝口水。", Channel: SpeakChannelBridge})

	run := &speakRun{}
	step, err := run.Next(context.Background(), Env{Now: time.Now(), MoodLabel: "平静"})
	if err != nil {
		t.Fatal(err)
	}
	if !step.Done || !strings.Contains(step.Record, "测试群") {
		t.Fatalf("桥接发言应记录目标，实际 %+v", step)
	}
	for _, want := range []string{"测试群", "123456", "忙完记得喝口水。"} {
		if !strings.Contains(instruction, want) {
			t.Fatalf("桥接指令缺少 %q: %s", want, instruction)
		}
	}
	if len(recorded) != 1 || recorded[0] != "忙完记得喝口水。" {
		t.Fatalf("桥接发送后应写入近期记忆，实际 %+v", recorded)
	}
	if len(pushed) != 0 {
		t.Fatalf("桥接发送不应重复推送到前端，实际 %+v", pushed)
	}
}

func TestSpeakBridgeFallsBackToFrontendWithoutTarget(t *testing.T) {
	resetLifeForTest(t)
	var pushed []string
	pushUtteranceHook = func(text string) { pushed = append(pushed, text) }
	whitelistTargetHook = func() (WhitelistTarget, bool) { return WhitelistTarget{}, false }
	stubSpeak(t, SpeakResult{Text: "该歇会儿了。", Channel: SpeakChannelBridge})

	run := &speakRun{}
	step, err := run.Next(context.Background(), Env{Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if len(pushed) != 1 || pushed[0] != "该歇会儿了。" {
		t.Fatalf("没有白名单目标时应降级推送到前端，实际 %+v", pushed)
	}
	if !strings.Contains(step.Detail, "改为推送到前端") {
		t.Fatalf("降级应有明确说明，实际 %q", step.Detail)
	}
}

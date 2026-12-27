package persona

import "testing"

// TestTTSSkippedWhenMainDesktopPetClosed 主控端桌宠关闭时，月华与琉璃都跳过 TTS 加载和合成，
// 不会进入具体音色合成函数（因此也不会触发 broadcaster 的 TTS 引擎懒加载）。
func TestTTSSkippedWhenMainDesktopPetClosed(t *testing.T) {
	previousGate := ttsDesktopPetOpen
	previousSynth := synthesizeSpeech
	synthesizeSpeech = func(text string) string {
		t.Fatalf("桌宠关闭时不应调用月华语音合成: %q", text)
		return ""
	}
	ttsDesktopPetOpen = func() bool { return false }
	t.Cleanup(func() {
		ttsDesktopPetOpen = previousGate
		synthesizeSpeech = previousSynth
	})

	for _, persona := range []string{PersonaLunar, PersonaCrystal} {
		if got := synthesizeSpeechFor(persona, "测试一句"); got != "" {
			t.Fatalf("%s: 桌宠关闭时应跳过合成并返回空音频，实际 %q", persona, got)
		}
	}
}

// TestTTSRunsWhenMainDesktopPetOpen 主控端桌宠打开时，语音合成照常进入对应音色入口。
func TestTTSRunsWhenMainDesktopPetOpen(t *testing.T) {
	previousGate := ttsDesktopPetOpen
	previousSynth := synthesizeSpeech
	synthesizeSpeech = func(text string) string { return "audio:" + text }
	ttsDesktopPetOpen = func() bool { return true }
	t.Cleanup(func() {
		ttsDesktopPetOpen = previousGate
		synthesizeSpeech = previousSynth
	})

	if got := synthesizeSpeechFor(PersonaLunar, "你好"); got != "audio:你好" {
		t.Fatalf("桌宠打开时应正常合成月华语音，实际 %q", got)
	}
}

package persona

// tts_bridge.go 语音合成桥接与主控端桌宠门槛。
//
// TTS 是否合成只看主控端桌面悬浮窗（engine/desktoppet）是否打开：
// 主控端桌宠关闭时直接跳过 TTS 模型加载与合成，消息只下发文本；
// 网页聊天页、访客端、Android 悬浮窗、代理与远程在线都不再作为触发条件。

import (
	"LunarSubsystem/LunarHarness/agents/Crystal"
	"LunarSubsystem/LunarHarness/engine/desktoppet"
	"LunarSubsystem/LunarHarness/engine/emotion"
	broadcaster "LunarSubsystem/SelenodeRuntime/broadcaster"
	hconfig "LunarSubsystem/SelenodeRuntime/config"
)

// ttsDesktopPetOpen 主控端桌面悬浮窗是否已打开；测试可替换。
var ttsDesktopPetOpen = desktoppet.IsOpen

// synthesizeText 经统一播报链路合成语音（月华音色，使用内嵌模板参考音）
func synthesizeText(persona, text string) (string, error) {
	return synthesizeWithVoice(persona, text, nil)
}

// synthesizeCrystalSpeech 用琉璃自己的参考音色合成语音
func synthesizeCrystalSpeech(persona, text string) (string, error) {
	refAudio, err := Crystal.RefAudioBytes()
	if err != nil {
		return "", err
	}
	return synthesizeWithVoice(persona, text, refAudio)
}

// synthesizeWithVoice 合成语音并落盘；refAudio 为空时由播报链路使用内嵌模板音色。
// 参考音频以字节直接注入 TTS 引擎，不经过文件路径；情绪标签取该人格自己的心情。
// 返回 /file/read/multimedia/... URL：聊天记录与前端只持有路径，不保存 base64。
func synthesizeWithVoice(persona, text string, refAudio []byte) (string, error) {
	return broadcaster.SynthesizeAudioURL(broadcaster.TTSRequest{
		Text:              text,
		Mood:              emotion.SnapshotMood(persona).Label,
		RefAudioBytes:     refAudio,
		Temperature:       0.8,
		TopK:              50,
		TopP:              0.9,
		RepetitionPenalty: 1.1,
		Threads:           int32(hconfig.DefaultCPUThreads()),
	})
}

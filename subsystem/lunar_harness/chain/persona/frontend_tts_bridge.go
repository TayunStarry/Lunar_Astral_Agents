package persona

// frontend_tts_bridge.go 前端在线判定与语音合成桥接。
//
// 动作匹配由前端引擎完成：消息推送后由 lunar.live2d_engine / lunar.rendering_engine
// 各自调用嵌入模型匹配自己的动作列表；后端不读取 animation_list / telemetry，
// 也不下发 action / movement 指令。

import (
	"LunarSubsystem/LunarHarness/agents/Crystal"
	proxy "LunarSubsystem/LunarHarness/engine/proxy"
	"LunarSubsystem/LunarHarness/engine/desktoppet"
	"LunarSubsystem/LunarHarness/engine/remote"
	"LunarSubsystem/LunarHarness/engine/websocket"
	"LunarSubsystem/LunarHarness/engine/wishchain"
	broadcaster "LunarSubsystem/SelenodeRuntime/broadcaster"
	hconfig "LunarSubsystem/SelenodeRuntime/config"
)

// ttsConsumerOnline 是否存在可能消费 TTS 的终端：
// 桌面悬浮窗、Android 悬浮窗与移动端桌宠都会自动朗读；网页聊天页自身不朗读，
// 但它与悬浮实例共用 message-terminal 频道，因此以频道连接数作为合成门槛，
// 没有任何终端在线时跳过合成，避免无意义的后端音频产出。
func ttsConsumerOnline() bool {
	if frontendConsumerOnline() || proxy.IsRunning() || remote.Available() || desktoppet.IsOpen() {
		return true
	}
	return false
}

// frontendConsumerOnline message-terminal 频道是否有活跃连接（含 Android / 移动端悬浮实例）。
func frontendConsumerOnline() bool {
	return websocket.Instance != nil && websocket.Instance.ChannelClientCount(websocket.ChannelLunarTerminal) > 0
}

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
		Mood:              wishchain.SnapshotMood(persona).Label,
		RefAudioBytes:     refAudio,
		Temperature:       0.8,
		TopK:              50,
		TopP:              0.9,
		RepetitionPenalty: 1.1,
		Threads:           int32(hconfig.DefaultCPUThreads()),
	})
}

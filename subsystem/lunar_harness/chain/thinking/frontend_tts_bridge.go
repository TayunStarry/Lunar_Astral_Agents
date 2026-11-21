package thinking

// frontend_tts_bridge.go 前端在线判定与语音合成桥接。
//
// 动作匹配已移交前端引擎：消息推送后由 lunar.live2d_engine / lunar.rendering_engine
// 各自调用嵌入模型匹配自己的动作列表，后端不再读取 animation_list / telemetry，
// 也不再下发 action / movement 指令。

import (
	"LunarSubsystem/LunarHarness/agents/Crystal"
	broadcaster "LunarSubsystem/LunarHarness/engine/broadcaster"
	proxy "LunarSubsystem/LunarHarness/engine/console/proxy"
	"LunarSubsystem/LunarHarness/engine/desktoppet"
	"LunarSubsystem/LunarHarness/engine/remote"
	"LunarSubsystem/LunarHarness/engine/websocket"
)

// ttsConsumerOnline 是否存在可接收 TTS 的消费方：
// 网页聊天端、HTTPS 桥接、远程桥接、桌面悬浮窗，任一在线即启用 TTS 合成。
func ttsConsumerOnline() bool {
	if frontendConsumerOnline() || proxy.IsRunning() || remote.Available() || desktoppet.IsOpen() {
		return true
	}
	return false
}

// frontendConsumerOnline 网页聊天端是否有活跃连接（悬浮窗语音会话也接入该频道）。
func frontendConsumerOnline() bool {
	return websocket.Instance != nil && websocket.Instance.ChannelClientCount(websocket.ChannelLunarTerminal) > 0
}

// contextAudioOwner 决定本条 TTS 由谁播放，保证同一时刻只有一个播放方：
//   - 悬浮窗开启：由悬浮窗独占音频（即使聊天窗口仍打开，避免两端重复播放）；
//   - 否则网页聊天端在线：由网页端播放；
//   - 否则远程桥接 / HTTPS 代理可用：交由远程端播放；
//   - 都没有则空串（此时也不会合成 TTS）。
func contextAudioOwner() string {
	if desktoppet.IsOpen() {
		return "float"
	}
	if frontendConsumerOnline() {
		return "frontend"
	}
	if remote.Available() || proxy.IsRunning() {
		return "remote"
	}
	return ""
}

// synthesizeText 经统一播报链路合成语音（月华音色，使用内嵌模板参考音）
func synthesizeText(text string) (string, error) {
	return synthesizeWithVoice(text, nil)
}

// synthesizeCrystalSpeech 用琉璃自己的参考音色合成语音
func synthesizeCrystalSpeech(text string) (string, error) {
	refAudio, err := Crystal.RefAudioBytes()
	if err != nil {
		return "", err
	}
	return synthesizeWithVoice(text, refAudio)
}

// synthesizeWithVoice 合成语音并落盘；refAudio 为空时由播报链路使用内嵌模板音色。
// 参考音频以字节直接注入 TTS 引擎，不经过文件路径。
// 返回 /file/read/audios/... URL：聊天记录与前端只持有路径，不保存 base64。
func synthesizeWithVoice(text string, refAudio []byte) (string, error) {
	return broadcaster.SynthesizeAudioURL(broadcaster.TTSRequest{
		Text:              text,
		RefAudioBytes:     refAudio,
		Temperature:       0.8,
		TopK:              50,
		TopP:              0.9,
		RepetitionPenalty: 1.1,
		Threads:           4,
	})
}

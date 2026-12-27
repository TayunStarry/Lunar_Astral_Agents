package persona

// persona_emit.go 人格统一输出出口。
//
// 双人格的所有对外文本都从这里出去：人格终稿、快速应答、
// 生活事件日记任务、后台任务回执、群聊代发回执。
//
// 顺序固定：剥离旧前缀 → 语音合成（不念名字）→ 补 `[用户: 人格名]: ` → 推送。
// 先合成后标注，保证 TTS 念不到名字标签；补前缀前先剥旧前缀，保证只有一份。

import (
	"LunarSubsystem/LunarHarness/agents/Watch"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/memory"
	"LunarSubsystem/LunarHarness/engine/runmode"
)

// emitPersonaText 以指定人格名义输出一段文本。
func emitPersonaText(persona, kind, text string, auto bool) bool {
	if runmode.PureServerMode() {
		return false
	}
	body := personaReplyBody(persona, text)
	if body == "" {
		return false
	}
	audio := synthesizeSpeechFor(persona, cleanTextForTTS(body))
	sender := ""
	if persona == PersonaCrystal {
		sender = personaSpeaker(PersonaCrystal)
	}
	return pushAssistantRaw(sender, kind, memory.WithSpeakerPrefix(personaSpeaker(persona), body), audio, auto)
}

// notifyLunarSpeech 月华正式开口后的回调：观影工具看完视频后，
// 她的第一句发言会作为视频评论发出（未登录跳过由 Watch 内部处理）。
func notifyLunarSpeech(persona, text string) {
	if persona != PersonaLunar {
		return
	}
	body := personaReplyBody(persona, text)
	if body == "" {
		return
	}
	Watch.CommentOnSpeech(persona, body)
}

// synthesizeSpeechFor 按人格选择音色合成语音；主控端桌宠关闭时返回空串。
//
// 门槛在进入具体音色前统一判定：桌宠关闭时跳过 TTS 模型加载与合成，只下发文本。
// 音色是人格属性：月华用内嵌模板参考音，琉璃用她自己的参考音频；
// 合成失败只记录并回退为无语音文本，不影响消息本身送达。
func synthesizeSpeechFor(persona, text string) string {
	if !ttsDesktopPetOpen() {
		return ""
	}
	if persona != PersonaCrystal {
		return synthesizeSpeech(text)
	}
	audio, err := synthesizeCrystalSpeech(persona, text)
	if err != nil {
		logger.Warn(lunarCoreModule, "[琉璃] TTS合成失败: %v", err)
		return ""
	}
	return audio
}

package persona

// persona_emit.go 人格统一输出出口。
//
// 双人格的所有对外文本都从这里出去：人格终稿、快速应答、生活规划系统消息、
// 愿望到期、后台任务回执、群聊代发回执、B 站回帖。
//
// 顺序固定：剥离旧前缀 → 语音合成（不念名字）→ 补 `[用户: 人格名]: ` → 推送。
// 先合成后标注，保证 TTS 念不到名字标签；补前缀前先剥旧前缀，保证只有一份。

import (
	"errors"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/memory"
)

// EmitProactiveText 人格在回合中主动向前端补发一条正式消息。
//
// 出口与人格终稿完全一致：先合成语音、再补说话人前缀；正文为空时不推送。
func EmitProactiveText(persona, text string) error {
	if !emitPersonaText(persona, "text", text, false) {
		return errors.New("消息正文为空")
	}
	return nil
}

// emitPersonaText 以指定人格名义输出一段文本。
func emitPersonaText(persona, kind, text string, auto bool) bool {
	body := strings.TrimSpace(memory.SplitConversationPrefix(text).Body)
	if body == "" {
		return false
	}
	audio := synthesizeSpeechFor(persona, cleanTextForTTS(body))
	sender := ""
	if persona == PersonaCrystal {
		sender = personaSpeaker(PersonaCrystal)
	}
	// 视频卡片只挂在月华身上：她刚看完的那段随这句话一起出现。
	biliURL, biliTitle := "", ""
	if !auto && persona == PersonaLunar {
		biliURL, biliTitle = takePendingBiliCard(time.Now())
	}
	return pushAssistantRawCard(sender, kind, memory.WithSpeakerPrefix(personaSpeaker(persona), body), audio, auto, biliURL, biliTitle)
}

// synthesizeSpeechFor 按人格选择音色合成语音；无 TTS 消费方时返回空串。
//
// 音色是人格属性：月华用内嵌模板参考音，琉璃用她自己的参考音频；
// 合成失败只记录并回退为无语音文本，不影响消息本身送达。
func synthesizeSpeechFor(persona, text string) string {
	if persona != PersonaCrystal {
		return synthesizeSpeech(text)
	}
	if !ttsConsumerOnline() {
		return ""
	}
	audio, err := synthesizeCrystalSpeech(persona, text)
	if err != nil {
		logger.Warn(lunarCoreModule, "[琉璃] TTS合成失败: %v", err)
		return ""
	}
	return audio
}

package broadcaster

// emotion.go 情感/风格控制：把月华的基础情绪映射成 VoiceDesign 自然语言指令。

import "strings"

// 情感/风格指令（英文，与 VoiceDesign 训练时的描述分布一致）
const (
	instructHappy   = "Speak in a cheerful, happy and lively tone."
	instructSad     = "Speak in a sad, low and gentle tone."
	instructAngry   = "Speak in an angry, firm and tense tone."
	instructExcited = "Speak in an excited, curious and energetic tone."
	instructCalm    = "Speak in a calm, relaxed and steady tone."
)

// instructByMood 中文基础情绪 → 风格指令。
var instructByMood = map[string]string{
	"开心": instructHappy,
	"愤怒": instructAngry,
	"伤心": instructSad,
	"好奇": instructExcited,
	"无聊": instructCalm,
	"失望": instructSad,
	"厌倦": instructCalm,
	"担忧": instructSad,
	"恐慌": instructSad,
	"满足": instructCalm,
	"遗憾": instructSad,
}

// emotionTags 文本中可能出现的内联情感标签（剥离时按大小写不敏感匹配）。
var emotionTags = []string{
	"happy", "sad", "angry", "excited", "calm", "worried", "bored",
}

// EmotionInstructForMood 把中文情绪翻译成 VoiceDesign 风格指令；未收录返回空串。
func EmotionInstructForMood(mood string) string {
	return instructByMood[strings.TrimSpace(mood)]
}

// StripEmotionTags 移除文本中的内联情感标签标记。
func StripEmotionTags(text string) string {
	if text == "" || !strings.Contains(text, "[") {
		return text
	}
	lower := strings.ToLower(text)
	for _, tag := range emotionTags {
		marker := "[" + tag + "]"
		for {
			idx := strings.Index(lower, marker)
			if idx < 0 {
				break
			}
			text = text[:idx] + text[idx+len(marker):]
			lower = strings.ToLower(text)
		}
	}
	return strings.TrimSpace(text)
}

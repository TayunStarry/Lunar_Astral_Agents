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
// 单遍扫描并直接用 Builder 拼接，避免每删一个标签就整段重新转小写。
func StripEmotionTags(text string) string {
	if text == "" || !strings.Contains(text, "[") {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	for i := 0; i < len(text); {
		if text[i] == '[' {
			matched := 0
			for _, tag := range emotionTags {
				n := len(tag) + 2
				if i+n <= len(text) && text[i+n-1] == ']' && strings.EqualFold(text[i+1:i+n-1], tag) {
					matched = n
					break
				}
			}
			if matched > 0 {
				i += matched
				continue
			}
		}
		b.WriteByte(text[i])
		i++
	}
	return strings.TrimSpace(b.String())
}

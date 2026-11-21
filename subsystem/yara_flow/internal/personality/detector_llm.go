package personality

import (
	"strings"

	"YaraFlow/internal/llm"
)

// emotionLLMPrompt 兜底 prompt：只要求模型从固定标签里挑一个词，不解释、不加标点，
// 把一次调用压到几个出 token，成本极低。只在 NeedsEmotionLLMFallback 命中时才走。
const emotionLLMPrompt = "你是情绪识别器，识别这句话里说话人流露的情绪。只允许返回一个词，从下面选：" +
	"praised 被夸/被认可 / criticized 被骂/被攻击 / thanked 被道谢 / happy_share 对方开心/好消息 / " +
	"sad_share 对方难过/坏消息 / angry_share 对方愤怒/吐槽 / funny 逗笑 / curious 对方好奇/抛出新鲜话题 / " +
	"smalltalk 客套寒暄 / none 无明显情绪。不要解释，不要标点。"

// emotionLabelMap 把模型返回的标签映射回情绪触发。
var emotionLabelMap = map[string]EmotionTrigger{
	"praised":     TriggerPraised,
	"criticized":  TriggerCriticized,
	"thanked":     TriggerThanked,
	"happy_share": TriggerHappyShare,
	"sad_share":   TriggerSadShare,
	"angry_share": TriggerAngryShare,
	"funny":       TriggerFunnyMessage,
	"curious":     TriggerCuriousAsk,
	"smalltalk":   TriggerSmallTalk,
}

// nopTrigger 供解析失败时丢弃
const noneTrigger = "none"

// DetectEmotionEffectsWithLLM 用最精简的一次 LLM 调用，把"规则拿不准"的消息判定出主导情绪。
// 只对 NeedsEmotionLLMFallback 返回 true 的极少数消息调用（异步、低频）。
// 模型返回 none 或不认识 → 返回空切片，表示不改动情绪。
func DetectEmotionEffectsWithLLM(text string, provider llm.LLMProvider) ([]EmotionEffect, error) {
	if provider == nil {
		return nil, nil
	}
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}

	msg := llm.ChatMessage{Role: "user", Content: emotionLLMPrompt + "\n\n句子：" + strings.TrimSpace(text)}
	raw, err := provider.Chat([]llm.ChatMessage{msg})
	if err != nil {
		return nil, err
	}

	label := strings.ToLower(strings.TrimSpace(raw))
	// 去掉模型可能带上的标点、引号、多余说明，只取首个孤立标签
	label = strings.Trim(label, "“”\"'`。，.,!！ ")
	label = strings.SplitN(label, " ", 2)[0]
	// 模型偶尔会返回中文标签
	if strings.Contains(label, "被夸") {
		label = "praised"
	} else if strings.Contains(label, "被骂") {
		label = "criticized"
	} else if strings.Contains(label, "道谢") {
		label = "thanked"
	} else if strings.Contains(label, "难过") {
		label = "sad_share"
	} else if strings.Contains(label, "愤怒") {
		label = "angry_share"
	} else if strings.Contains(label, "逗笑") {
		label = "funny"
	} else if strings.Contains(label, "好奇") || strings.Contains(label, "新鲜") || strings.Contains(label, "感兴趣") {
		label = "curious"
	} else if strings.Contains(label, "客套") || strings.Contains(label, "寒暄") {
		label = "smalltalk"
	} else if strings.Contains(label, "开心") || strings.Contains(label, "好消息") {
		label = "happy_share"
	}

	if label == noneTrigger || label == "" {
		return nil, nil
	}
	tr, ok := emotionLabelMap[label]
	if !ok {
		return nil, nil
	}
	return []EmotionEffect{{Trigger: tr, Intensity: detectIntensity(text)}}, nil
}

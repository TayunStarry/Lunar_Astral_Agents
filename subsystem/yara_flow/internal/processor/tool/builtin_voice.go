package tool

import (
	"fmt"
	"strings"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/processor/types"
	"YaraFlow/internal/tts"
)

// voiceLanguageLabel 工具描述里只暴露自然语言名，不暴露音色/参考音频/引擎。
var voiceLanguageLabel = map[string]string{
	"zh": "中文",
	"ja": "日语",
	"en": "英语",
}

func voiceLabel(language string) string {
	if label, ok := voiceLanguageLabel[language]; ok {
		return label
	}
	return language
}

// voiceToolAvailable 语音总开关打开且至少启用一种语言时才向模型暴露 send_voice。
func voiceToolAvailable() bool {
	return config.AppConfig.TTS.Enabled && len(config.AppConfig.TTS.EnabledVoiceLanguages()) > 0
}

func (r *BuiltinToolRegistry) registerSendVoice() {
	r.addTool("send_voice", builtinToolEntry{
		Def:     voiceToolDef("send_voice"),
		Handler: r.handleSendVoice,
	})
}

// voiceToolDef 按当前配置动态生成 send_voice 的 enum 与描述。
// 即使语音没开也返回完整定义：注册期校验只认"定义本身是否合法"，
// 要不要暴露给模型由 voiceAwareDef 决定，不能靠一个空壳定义躲过校验。
func voiceToolDef(name string) config.ToolDefData {
	languages := config.AppConfig.TTS.EnabledVoiceLanguages()
	labels := make([]string, 0, len(languages))
	enum := make([]string, 0, len(languages))
	for _, language := range languages {
		labels = append(labels, voiceLabel(language))
		enum = append(enum, language)
	}
	description := "把本轮最终回复合成为语音发送（只改变投递方式，不代替回答）。"
	description += "这是正常聊天的一种表达方式，不必等用户明确要求：打趣、开玩笑、撒娇、惊讶、短促的调侃、道晚安这类轻松或情绪化的场合，语音比文字更能传达语气，可以主动用。"
	description += "以下情况不适合用语音、文字更适合：需要把信息说准确、内容偏长，或含链接、代码、数字。"
	description += "语音条里不能引用消息、也不能 @ 人；要引用或 @ 别人时同样更适合用文字。"
	if len(labels) > 0 {
		description += "可用语言：" + strings.Join(labels, "、") + "。"
	}
	description += "调用后立即返回；仍要照常输出 reply 决策并生成正常回复文本，该文本只用于合成语音。"
	languageParam := config.ToolParamData{
		Name:        "language",
		Type:        "string",
		Description: "语音语言，从可用语言里选一个；一般用当前默认语言即可，不必为了发语音特意换成外语。",
		Required:    true,
	}
	// 一种语言都没启用时不要留一个空 enum：空枚举是非法值，
	// 这里直接不带 enum，工具本身仍由 voiceAwareDef 隐藏。
	if len(enum) > 0 {
		languageParam.Enum = enum
	}
	return config.ToolDefData{
		Name:        name,
		Description: description,
		Parameters:  []config.ToolParamData{languageParam},
		Visibility:  "visible",
		ToolType:    "core",
		Group:       "core",
	}
}

func (r *BuiltinToolRegistry) handleSendVoice(args map[string]any, ctx *BuiltinToolContext) (string, error) {
	if ctx == nil || ctx.Voice == nil {
		return "", fmt.Errorf("语音意图上下文未初始化")
	}
	if !config.AppConfig.TTS.Enabled {
		return "语音总开关未启用，本轮无法使用语音。", nil
	}
	raw, _ := args["language"].(string)
	language := strings.ToLower(strings.TrimSpace(raw))
	voiceName, ok := config.AppConfig.TTS.VoiceFor(language)
	if !ok {
		return voiceUnavailableMessage(language), nil
	}
	if _, found := tts.FindVoice(tts.DefaultVoices(), voiceName); !found {
		return fmt.Sprintf("语言 %s 绑定的音色当前不可用。", voiceLabel(language)), nil
	}
	triggeredAt := time.Now()
	*ctx.Voice = types.VoiceRequest{
		Requested:   true,
		Voice:       voiceName,
		Language:    language,
		TriggeredAt: triggeredAt,
	}
	// 立即异步拉起引擎：加载与预热都藏在 reply 生成时间里，工具本身不阻塞。
	tts.PrepareVoiceAsync(language)
	logger.Sugar.Infow("[语音工具] send_voice 触发引擎拉起",
		"language", language, "voice", voiceName, "at_ms", triggeredAt.UnixMilli())
	// 结果只陈述已发生的事实：不写长度上限、不写"请/必须"这类叮嘱。
	// 字数上限属于提示词（回复器收到的 voiceHint），不属于工具结果；
	// 结果会被回灌给回复器，规则句容易被当成台词念出来。
	return fmt.Sprintf("语音已就绪（%s），本轮回复将以语音投递。", voiceLabel(language)), nil
}

// voiceUnavailableMessage 不静默失败：告诉模型当前哪些语言可选。
func voiceUnavailableMessage(language string) string {
	languages := config.AppConfig.TTS.EnabledVoiceLanguages()
	if len(languages) == 0 {
		if language == "zh" {
			return "未配置中文音色，语音不可用。"
		}
		return "当前没有启用任何语音语言，无法使用语音。"
	}
	labels := make([]string, 0, len(languages))
	for _, item := range languages {
		labels = append(labels, voiceLabel(item))
	}
	requested := voiceLabel(language)
	if language == "" {
		requested = "未指定"
	}
	if language == "zh" {
		return fmt.Sprintf("未配置中文音色，语音不可用。当前可用语言：%s。",
			strings.Join(labels, "、"))
	}
	return fmt.Sprintf("语言 %s 未启用。可用语言：%s。",
		requested, strings.Join(labels, "、"))
}

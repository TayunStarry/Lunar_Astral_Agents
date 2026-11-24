package config

// ==== 月华语音合成（TTS）全局默认值 ====

var (
	// TTSRefText 参考音频转写文本（OmniVoice）
	TTSRefText = ""
	// TTSLang 语言提示
	TTSLang = ""
	// TTSInstruct 音色属性关键词（OmniVoice / QwenDesign）
	TTSInstruct = ""
	// TTSSeed 随机种子（OmniVoice）
	TTSSeed = uint64(0)
	// TTSDisablePostproc 关闭输出后处理（OmniVoice）
	TTSDisablePostproc = false
)

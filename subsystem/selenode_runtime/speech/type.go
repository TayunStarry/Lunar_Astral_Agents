// Package speech 是统一推理引擎的语音合成门面。
//
// 语音能力都在主库 selenode_runtime.dll 里，通过 ht_speech_* ABI 暴露：
//   - Qwen3-TTS（音色克隆 / 语音设计）
//   - OmniVoice
//
// 音乐生成（minimaxmusic）走 gpu_generate 槽位，不在语音 ABI 内。
//
// 模型路径与默认模型来自 models.yaml 的 voice_cloning / voice_design / voice_fallback 用途。上层只按引擎名请求，
// 槽位与卸载由调度器负责。
package speech

// Request 一次语音合成请求（与具体引擎无关）。
type Request struct {
	// Text 要合成的文本；使用 TokenHidden 时必须为空，避免双正文条件。
	Text string
	// TokenHidden 为主干逐 token 末层 hidden，行主序，不经过文本 detokenize。
	TokenHidden []float32
	// TokenHiddenWidth 为主干 hidden 宽度；当前 Qwen3.5 为 1024。
	TokenHiddenWidth int
	// BridgePath 为新训练的 qwen35_tts_bridge GGUF。
	BridgePath string
	// Lang 目标文本语言（空表示模型默认）
	Lang string
	// RefLang 参考音频语言（保留字段；当前 Qwen / OmniVoice 不使用）
	RefLang string
	// Instruct 音色属性 / 风格指令
	Instruct string
	// RefAudio 参考音频 WAV 字节（音色克隆）
	RefAudio []byte
	// RefText 参考音频转写文本
	RefText string
	// LanguageID Qwen 语言 id（0 使用模型默认）
	LanguageID int32
	// Temperature 采样温度
	Temperature float32
	// TopK Top-K 采样
	TopK int32
	// TopP Top-P 采样
	TopP float32
	// MaxTokens 最大音频 token 数
	MaxTokens int32
	// RepetitionPenalty 重复惩罚
	RepetitionPenalty float32
	// NoiseScale 噪声比例（保留字段；当前引擎不使用）
	NoiseScale float32
	// Speed 语速倍率（保留字段；当前引擎不使用）
	Speed float32
	// Threads 线程数
	Threads int32
	// Seed 随机种子（0 使用库默认）
	Seed uint64
	// DisablePostproc 关闭缓冲路径输出后处理
	DisablePostproc bool
}

// Result 合成结果。
type Result struct {
	// Samples 单声道 float32 PCM
	Samples []float32
	// SampleRate 采样率（Qwen / OmniVoice 为 24000）
	SampleRate int
}

// Language 引擎支持的语言条目。
type Language struct {
	Id   string `json:"id"`
	Name string `json:"name"`
}

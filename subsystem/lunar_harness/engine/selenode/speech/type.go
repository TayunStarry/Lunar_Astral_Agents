// Package speech 是统一推理引擎的语音合成门面。
//
// 三个语音原生库都通过 ht_speech_* ABI 暴露能力：
//   - selenode_runtime_3 = Qwen3-TTS（音色克隆 / 语音设计）
//   - selenode_runtime_4 = OmniVoice
//   - selenode_runtime_9 = GPT-SoVITS-cpp（ONNX Runtime，参考音频 + 参考文本克隆）
//
// 5 号位不在这里：selenode_runtime_5 是 minimaxmusic.cpp（音乐生成，gpu_generate 槽位）。
//
// 模型路径与默认模型来自 models.yaml 的 kind=tts 条目。上层只按引擎名请求，
// 槽位与卸载由调度器负责。
package speech

// Request 一次语音合成请求（与具体引擎无关）。
type Request struct {
	// Text 要合成的文本（必填）
	Text string
	// Lang 目标文本语言（空表示模型默认）；GPT-SoVITS 同时用作参考音频语言
	Lang string
	// RefLang 参考音频语言（仅 GPT-SoVITS；空则沿用 Lang）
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
	// NoiseScale GPT-SoVITS 噪声比例（0 使用原生默认 0.5）
	NoiseScale float32
	// Speed 语速倍率（仅 GPT-SoVITS，0 使用 1.0）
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
	// SampleRate 采样率（Qwen/OmniVoice 为 24000，GPT-SoVITS 以模型配置为准）
	SampleRate int
}

// Language 引擎支持的语言条目。
type Language struct {
	Id   string `json:"id"`
	Name string `json:"name"`
}

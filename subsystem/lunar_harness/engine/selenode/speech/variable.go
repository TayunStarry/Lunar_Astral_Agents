package speech

// SampleRate 语音引擎缺省输出采样率（原生返回未带采样率时的兜底）。
const SampleRate = 24000

// 引擎名（与 models.yaml 的 engine 字段一致）。
const (
	EngineQwen      = "qwen"
	EngineOmniVoice = "omnivoice"
)

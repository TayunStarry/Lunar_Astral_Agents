package speech

import "sync"

// SampleRate 语音引擎缺省输出采样率（原生返回未带采样率时的兜底）。
// GPT-SoVITS 的实际采样率由其模型配置决定（通常 32000），以原生返回为准。
const SampleRate = 24000

// 引擎名（与 models.yaml 的 engine 字段一致）。
const (
	EngineQwen      = "qwen"
	EngineOmniVoice = "omnivoice"
	EngineGPTSovits = "gpt_sovits"
)

// refSampleCache 参考音频 24kHz 采样缓存：键为 WAV 字节的 SHA256。
var refSampleCache struct {
	mu    sync.Mutex
	items map[string][]float32
}

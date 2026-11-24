package speech

import "sync"

// SampleRate 两种语音引擎的固定输出采样率。
const SampleRate = 24000

// 引擎名（与 models.yaml 的 engine 字段一致）。
const (
	EngineQwen      = "qwen"
	EngineOmniVoice = "omnivoice"
)

// refSampleCache 参考音频 24kHz 采样缓存：键为 WAV 字节的 SHA256。
var refSampleCache struct {
	mu    sync.Mutex
	items map[string][]float32
}

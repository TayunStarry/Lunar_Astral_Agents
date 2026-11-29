package broadcaster

import (
	"sync"
	"sync/atomic"
	"time"
)

// ==== 引擎名（对外请求参数） ====

const (
	// EngineQwen Qwen3-TTS 音色克隆引擎名（默认）
	EngineQwen = "Qwen"
	// EngineQwenDesign Qwen3-TTS 语音设计/情感引擎名
	EngineQwenDesign = "QwenDesign"
	// EngineOmniVoice OmniVoice 引擎名
	EngineOmniVoice = "OmniVoice"
	// EngineGPTSovits GPT-SoVITS 引擎名（ONNX Runtime，参考音频 + 参考文本克隆）
	EngineGPTSovits = "GPTSovits"
)

// logModule 统一日志模块名
const logModule = "Broadcaster"

// ==== 维护态常量 ====

const (
	// maintenanceWait 进入维护态时等待在位合成收尾的最长时间
	maintenanceWait = 30 * time.Second
	// maintenancePoll 维护态等待轮询间隔
	maintenancePoll = 200 * time.Millisecond
	// errMaintenanceMessage 维护态下的统一拒绝信息
	errMaintenanceMessage = "TTS 引擎维护中，暂不支持合成"
)

// ==== 合成缓存（标准内置能力） ====

const (
	// synthCacheCapacity 合成缓存容量上限（条目数）
	synthCacheCapacity = 64
	// logModuleCache 缓存日志子模块名
	logModuleCache = "Cache"
)

// synthCache 全局合成缓存实例（统一入口层共用，与引擎无关）
var synthCache = newSynthCache(synthCacheCapacity)

// ==== 槽位核心状态 ====

var (
	// slotMu 槽位操作互斥锁：全程串行化「加载 / 卸载 / 切换 / 合成」四类槽位操作。
	slotMu sync.Mutex

	// slotStateVal 槽位状态机（原子：/broadcaster/status 零锁观测）
	slotStateVal atomic.Int32

	// slotPaused 维护态：合成请求一律拒绝，槽位不再加载任何引擎
	slotPaused atomic.Bool

	// slotEngineName 当前在位引擎名（原子："" = 空槽；slotMu 写、任意读）
	slotEngineName atomic.Value // string

	// switchCount 槽位切换累计次数（含空槽 → 首次加载）
	switchCount atomic.Int64
)

// 槽位状态枚举（slotStateVal 存储）
const (
	stateUnloaded int32 = iota
	stateLoading
	stateReady
	stateSynthesizing
	stateUnloading
)

// ==== 引擎能力矩阵（静态声明，/broadcaster/capabilities 原样输出） ====

var engineCapabilities = []EngineCapability{
	{
		Engine:        EngineQwen,
		Label:         "Qwen3-TTS 参考音频声音克隆（采样控制精细）",
		RefAudioClone: true,
		Sampling:      true,
		SynthCache:    true,
		SampleRate:    24000,
	},
	{
		Engine:     EngineQwenDesign,
		Label:      "Qwen3-TTS VoiceDesign 情感/风格指令（不支持参考音频克隆）",
		Instruct:   true,
		Sampling:   true,
		SynthCache: true,
		SampleRate: 24000,
	},
	{
		Engine:         EngineOmniVoice,
		Label:          "OmniVoice 属性关键词设计音色 / 参考音频+转写克隆",
		RefAudioClone:  true,
		RefText:        true,
		Lang:           true,
		Instruct:       true,
		Seed:           true,
		PostprocToggle: true,
		SynthCache:     true,
		SampleRate:     24000,
		AuxEndpoints:   []string{"/broadcaster/omnivoice/languages"},
	},
	{
		Engine:        EngineGPTSovits,
		Label:         "GPT-SoVITS 零样本克隆（整段参考音频 + 参考文本，CPU / ONNX）",
		RefAudioClone: true,
		RefText:       true,
		Lang:          true,
		RefLang:       true,
		Noise:         true,
		Speed:         true,
		SynthCache:    true,
		SampleRate:    32000,
	},
}

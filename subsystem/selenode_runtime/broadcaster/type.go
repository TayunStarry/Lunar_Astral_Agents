package broadcaster

import (
	"container/list"
	"sync"
	"sync/atomic"
)

// ==== 统一请求样式（Broadcaster 设计语言 · 唯一请求形态） ====
//
// 全部 TTS 调用（HTTP 端点、JS 运行时 textToSpeech 绑定、LTP9 包工具）收敛到
// /broadcaster 端点族，单一合成入口按请求 engine 参数选择引擎执行。
// 参数层面统一：config/general.yaml「tts」节仅作默认值来源——请求未携带的字段
// 回退配置默认值，请求显式提供的值优先覆写配置。引擎差异由
// speech 包统一适配，模型路径与默认模型来自 models.yaml。

// TTSRequest 统一参数样式：月华语音播报链路的唯一请求形态
type TTSRequest struct {
	// Text 要合成的文本（公共必填）
	Text string `json:"text"`

	// Engine 引擎指定（Qwen/QwenDesign/OmniVoice）；空或非法取值时回退默认 TTS 模型
	Engine string `json:"engine,omitempty"`

	// ==== 声音克隆参数（Qwen / OmniVoice） ====
	// RefAudio 参考音频**文件路径**（可选）：后端会读取为字节后递给引擎。
	RefAudio string `json:"ref_audio,omitempty"`
	// RefAudioData 参考音频**内联数据**：支持 data:audio/...;base64,... 或裸 base64。
	RefAudioData string `json:"ref_audio_data,omitempty"`
	// RefAudioBytes 进程内调用使用的参考音频原始字节（JSON 不传输）。
	RefAudioBytes []byte `json:"-"`
	// resolvedRefAudio 是长文本任务开始时一次性解析出的参考音频，仅内部复用。
	resolvedRefAudio []byte
	// emotionTagsPrepared 表示长文本入口已在完整文本上剥离过情感控制标记。
	emotionTagsPrepared bool
	// RefText 参考音频的转写文本（OmniVoice 声音克隆必填；Qwen 忽略）
	RefText string `json:"ref_text,omitempty"`
	// RefLang 参考音频语言（保留字段；当前 Qwen / OmniVoice 不使用）
	RefLang string `json:"ref_lang,omitempty"`
	// NoiseScale 噪声比例（保留字段；当前引擎不使用）
	NoiseScale float32 `json:"noise_scale,omitempty"`
	// Speed 语速倍率（保留字段；当前引擎不使用）
	Speed float32 `json:"speed,omitempty"`

	// ==== 通用参数 ====
	// Lang 语言提示（OmniVoice / Qwen）
	Lang string `json:"lang,omitempty"`
	// Instruct 音色属性关键词（OmniVoice / QwenDesign）
	Instruct string `json:"instruct,omitempty"`
	// Seed 随机种子（OmniVoice，0 表示库默认；nil 表示使用配置默认值）
	Seed *uint64 `json:"seed,omitempty"`
	// DisablePostproc 关闭输出后处理（静音裁剪/峰值归一/边缘淡出）；nil 表示使用配置默认值
	DisablePostproc *bool `json:"disable_postproc,omitempty"`

	// ==== Qwen 采样控制 ====
	// Mood 当前情绪标签（QwenDesign 时翻译成 instruct 指令）
	Mood string `json:"mood,omitempty"`
	// LanguageID 语言 ID（0 使用引擎默认）
	LanguageID int32 `json:"language_id,omitempty"`
	// Temperature 采样温度
	Temperature float32 `json:"temperature,omitempty"`
	// TopK Top-K 采样
	TopK int32 `json:"top_k,omitempty"`
	// TopP Top-P 采样
	TopP float32 `json:"top_p,omitempty"`
	// MaxTokens 最大音频 token 数
	MaxTokens int32 `json:"max_tokens,omitempty"`
	// RepetitionPenalty 重复惩罚
	RepetitionPenalty float32 `json:"repetition_penalty,omitempty"`
	// Threads 线程数
	Threads int32 `json:"threads,omitempty"`
	// DisableCache 禁用合成缓存
	DisableCache bool `json:"disable_cache,omitempty"`
}

// ==== 槽位状态机（Broadcaster 设计语言 · 引擎槽位语义） ====
//
// 单载：任一时刻至多一个 TTS 模型处于加载状态；
// 切换：请求目标引擎与在位引擎不同时，按「等待在位合成完毕 → 卸载在位模型 →
// 加载目标模型 → 执行本次调用」的固定序列完成热切换。

// SlotState 槽位状态（unloaded → loading → ready ⇄ synthesizing → unloading → unloaded）
type SlotState string

const (
	// SlotUnloaded 空槽：无引擎加载
	SlotUnloaded SlotState = "unloaded"
	// SlotLoading 正在加载引擎（模型权重）
	SlotLoading SlotState = "loading"
	// SlotReady 引擎就绪，可接受合成
	SlotReady SlotState = "ready"
	// SlotSynthesizing 合成进行中
	SlotSynthesizing SlotState = "synthesizing"
	// SlotUnloading 正在卸载在位引擎
	SlotUnloading SlotState = "unloading"
)

// SlotSnapshot 槽位观测快照（/broadcaster/status 与 activate/release 的响应体）
type SlotSnapshot struct {
	// Engine 当前在位引擎名（空串 = 空槽）
	Engine string `json:"engine"`
	// State 槽位状态机取值
	State SlotState `json:"state"`
	// DefaultEngine 默认引擎（models.yaml 的 voice_cloning 用途）
	DefaultEngine string `json:"default_engine"`
	// SwitchCount 进程内槽位切换累计次数（含空槽 → 首次加载）
	SwitchCount int64 `json:"switch_count"`
	// Version 在位引擎构建版本串（OmniVoice 提供，其余为空）
	Version string `json:"version,omitempty"`
}

// EngineCapability 引擎能力声明（设计语言 · 能力矩阵）。
type EngineCapability struct {
	// Engine 引擎名（TTSRequest.engine 取值）
	Engine string `json:"engine"`
	// Label 引擎一句话定位
	Label string `json:"label"`
	// RefAudioClone 支持参考音频声音克隆（ref_audio）
	RefAudioClone bool `json:"ref_audio_clone"`
	// RefText 支持参考音频转写文本（ref_text）
	RefText bool `json:"ref_text"`
	// Lang 支持语言提示（lang）
	Lang bool `json:"lang"`
	// Instruct 支持属性关键词设计音色（instruct）
	Instruct bool `json:"instruct"`
	// Seed 支持随机种子（seed）
	Seed bool `json:"seed"`
	// Sampling 支持采样控制（temperature/top_k/top_p/max_tokens/repetition_penalty/threads）
	Sampling bool `json:"sampling"`
	// PostprocToggle 支持输出后处理开关（disable_postproc）
	PostprocToggle bool `json:"postproc_toggle"`
	// RefLang 支持参考音频语言（ref_lang；保留能力位，当前无引擎声明）
	RefLang bool `json:"ref_lang"`
	// Noise 支持噪声比例（noise_scale；保留能力位，当前无引擎声明）
	Noise bool `json:"noise"`
	// Speed 支持语速倍率（speed；保留能力位，当前无引擎声明）
	Speed bool `json:"speed"`
	// SynthCache 内置合成缓存（disable_cache 可关闭）
	SynthCache bool `json:"synth_cache"`
	// SampleRate 输出采样率（Hz）
	SampleRate int `json:"sample_rate"`
	// AuxEndpoints 引擎专属能力端点（语言表等）
	AuxEndpoints []string `json:"aux_endpoints"`
}

// ==== 合成缓存（Broadcaster 标准内置能力） ====

// synthCacheEntry 一条合成缓存条目（值 + LRU 链表位置）
type synthCacheEntry struct {
	// key 缓存键
	key string
	// audio base64 WAV 音频
	audio string
	// element LRU 链表节点
	element *list.Element
}

// synthInflightCall 单飞调用：并发请求共享同一次合成结果
type synthInflightCall struct {
	// mu 保护 result/err/completed
	mu sync.Mutex
	// result 合成结果（base64 WAV）
	result string
	// err 合成错误
	err error
	// completed 是否已完成
	completed bool
	// done 完成通知
	done chan struct{}
}

// SynthCache 线程安全 LRU 合成缓存（哈希表 + 双向链表 + 单飞）
type SynthCache struct {
	// mu 读写锁
	mu sync.RWMutex
	// capacity 容量上限（条目数）
	capacity int
	// items 键 → 条目
	items map[string]*synthCacheEntry
	// lruList 访问顺序链表（头部最近使用）
	lruList *list.List
	// inflight 进行中的单飞调用
	inflight map[string]*synthInflightCall

	// hits 命中次数
	hits atomic.Int64
	// misses 未命中次数
	misses atomic.Int64
	// evictions LRU 淘汰次数
	evictions atomic.Int64
}

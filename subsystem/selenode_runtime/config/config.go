// Package config 定义 Selenode 统一引擎的 models.yaml 配置。
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"

	"LunarSubsystem/AssetsEmbed"

	"gopkg.in/yaml.v3"
)

// embeddedModelsYAML 内嵌的 models.yaml 模板（与其它配置同一份资源、同一个名字）：
// 隔离环境（无 local_data/config/models.yaml）裸启动时用它落盘并继续初始化。
// 路径全部指向 local_data/models 下的约定文件名，
// 模型文件是否就绪由按需装载决定，不阻断启动。
func embeddedModelsYAML() []byte {
	data, err := assets_embed.ConfigTemplate("models")
	if err != nil {
		panic(err)
	}
	return data
}

// 模型类型
const (
	KindLLM   = "llm"
	KindVLM   = "vlm"
	KindMusic = "music"
	KindImage = "image"
	KindTTS   = "tts"
	// KindAlign 歌词强制对齐（Qwen3-ForcedAligner，CPU）。
	KindAlign = "align"
	// KindTool 先验路由工具模型（Priori Routing Tool，CPU）：单个权重句柄通过
	// 文本/视觉/音频投影与 LoRA 承接嵌入、ASR、人声分离与路由等轻量能力，
	// 取代已移除的独立 embedding / asr / separate 模型类型。
	KindTool = "tool"
)

// 槽位类型
const (
	SlotGPUGenerate = "gpu_generate"
	// SlotCPUTool 先验路由工具模型常驻的 CPU 槽，集中承接嵌入、ASR、人声分离等业务。
	SlotCPUTool = "cpu_tool"
	SlotTTS     = "tts"
	// SlotCPUAlign 强制对齐模型独占的 CPU 槽：常驻内存约 1GB。
	SlotCPUAlign = "cpu_align"
)

// 音乐引擎：MiniMax Music 3（主库内的音乐分支）。
const EngineMiniMaxMusic = "minimax_music3"

// 语音引擎：Qwen3-TTS（克隆与音色设计共用）与 OmniVoice。
const (
	EngineQwenTTS   = "qwen"
	EngineOmniVoice = "omnivoice"
)

// 后端类型
const (
	BackendAuto = "auto"
	BackendCUDA = "cuda"
	BackendCPU  = "cpu"
)

// DefaultCPUThreads 返回当前设备 CPU 推理默认线程数：取最大逻辑线程数的一半，
// 同时不超过总核心数减 1，最低 1 核。显式配置 threads 时以配置为准。
func DefaultCPUThreads() int {
	return defaultCPUThreadsFor(goruntime.NumCPU())
}

func defaultCPUThreadsFor(logical int) int {
	if logical <= 1 {
		return 1
	}
	threads := logical / 2
	if cap := logical - 1; threads > cap {
		threads = cap
	}
	if threads < 1 {
		return 1
	}
	return threads
}

// BackendForSlot 返回槽位隐含的执行后端：CPU 槽位固定 CPU，其余交给引擎按
// ht_init 时的探测结果决定（有 CUDA 用 CUDA，否则回落 CPU）。
func BackendForSlot(slot string) string {
	switch slot {
	case SlotCPUTool, SlotCPUAlign:
		return BackendCPU
	}
	return BackendAuto
}

// DefaultKVCacheHotAgentsTopK 自动维护热点白名单的默认名额。
const DefaultKVCacheHotAgentsTopK = 5

// TTS 长文本切片的默认策略。长度按 Unicode 字符（rune）计算，不按 UTF-8 字节。
const (
	// DefaultTTSSplitThresholdRunes 达到该长度时进入切片流程。
	DefaultTTSSplitThresholdRunes = 200
	// DefaultTTSMaxChunkRunes 单个合成片段的字符上限；无可用标点时按此长度硬切。
	DefaultTTSMaxChunkRunes = 200
	// DefaultTTSChunkTimeoutSeconds 等待单个片段合成结果的最长时间。
	DefaultTTSChunkTimeoutSeconds = 180
)

// TTSPolicy 是 models.yaml 顶层 tts 节的长文本合成策略。
// 运行时只热重读这一组参数，不替换已加载的模型与调度表。
type TTSPolicy struct {
	SplitThresholdRunes int `yaml:"split_threshold_runes"`
	MaxChunkRunes       int `yaml:"max_chunk_runes"`
	ChunkTimeoutSeconds int `yaml:"chunk_timeout_seconds"`
}

// DefaultTTSPolicy 返回全部使用默认值的切片策略。
func DefaultTTSPolicy() TTSPolicy {
	return TTSPolicy{
		SplitThresholdRunes: DefaultTTSSplitThresholdRunes,
		MaxChunkRunes:       DefaultTTSMaxChunkRunes,
		ChunkTimeoutSeconds: DefaultTTSChunkTimeoutSeconds,
	}
}

// NormalizeTTSPolicy 补零默认值并拒绝负数。
func NormalizeTTSPolicy(p TTSPolicy) (TTSPolicy, error) {
	if p.SplitThresholdRunes < 0 || p.MaxChunkRunes < 0 || p.ChunkTimeoutSeconds < 0 {
		return TTSPolicy{}, fmt.Errorf("tts 切片参数不能为负: %+v", p)
	}
	if p.SplitThresholdRunes == 0 {
		p.SplitThresholdRunes = DefaultTTSSplitThresholdRunes
	}
	if p.MaxChunkRunes == 0 {
		p.MaxChunkRunes = DefaultTTSMaxChunkRunes
	}
	if p.ChunkTimeoutSeconds == 0 {
		p.ChunkTimeoutSeconds = DefaultTTSChunkTimeoutSeconds
	}
	return p, nil
}

// LoadTTSPolicy 只读取 models.yaml 顶层 tts 节，供运行期轻量热刷新。
// 模型条目与用途表仍只在启动时加载，避免把热重读误当成模型热切换。
func LoadTTSPolicy(path string) (TTSPolicy, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return TTSPolicy{}, err
	}
	var doc struct {
		TTS TTSPolicy `yaml:"tts"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return TTSPolicy{}, fmt.Errorf("解析 tts 配置失败: %w", err)
	}
	policy, err := NormalizeTTSPolicy(doc.TTS)
	if err != nil {
		return TTSPolicy{}, err
	}
	return policy, nil
}

// 热点智能体白名单的运行时覆盖。
//
// 由装配层按调用频次自动维护（每跨 100 次模型调用重排一次），用户手写的
// yaml 名单只是重排前的兜底：两者都进同一个下发通道，原生层只认一份。
var (
	kvHotMu      sync.RWMutex
	kvHotRuntime []string
)

// SetRuntimeKVCacheHotAgents 覆盖热点白名单（传空切片表示清空覆盖，回落到 yaml）。
func SetRuntimeKVCacheHotAgents(ids []string) {
	cloned := make([]string, 0, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" {
			cloned = append(cloned, id)
		}
	}
	kvHotMu.Lock()
	kvHotRuntime = cloned
	kvHotMu.Unlock()
}

// RuntimeKVCacheHotAgents 当前生效的运行时名单（可能为空）。
func RuntimeKVCacheHotAgents() []string {
	kvHotMu.RLock()
	defer kvHotMu.RUnlock()
	if len(kvHotRuntime) == 0 {
		return nil
	}
	out := make([]string, len(kvHotRuntime))
	copy(out, kvHotRuntime)
	return out
}

// EffectiveKVCacheHotAgents 计算下发给原生层的热点名单：
// 运行时名单优先，没有时用静态名单；两者都按 topK 截断（人格智能体固定保留，
// 不占名额，由调用方在生成名单时排除）。
func EffectiveKVCacheHotAgents(static []string, topK int) []string {
	if topK <= 0 {
		topK = DefaultKVCacheHotAgentsTopK
	}
	list := RuntimeKVCacheHotAgents()
	if len(list) == 0 {
		list = static
	}
	if len(list) > topK {
		list = list[:topK]
	}
	if len(list) == 0 {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, id := range list {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// Sampling 采样默认值。
type Sampling struct {
	Temperature      float64 `yaml:"temperature"`
	TopP             float64 `yaml:"top_p"`
	TopK             int     `yaml:"top_k"`
	MinP             float64 `yaml:"min_p"`
	RepeatPenalty    float64 `yaml:"repeat_penalty"`
	PresencePenalty  float64 `yaml:"presence_penalty"`
	FrequencyPenalty float64 `yaml:"frequency_penalty"`
	Seed             int     `yaml:"seed"`
}

// KVCache KV 缓存量化类型。
type KVCache struct {
	K string `yaml:"k"`
	V string `yaml:"v"`
}

// Batch 批处理规模。
type Batch struct {
	NBatch  int `yaml:"n_batch"`
	NUbatch int `yaml:"n_ubatch"`
}

// VRAM 图像生成的显存策略。
type VRAM struct {
	MaxGiB     int  `yaml:"max_gib"`
	OffloadCPU bool `yaml:"offload_to_cpu"`
	VAEDecode  bool `yaml:"vae_decode"`
}

// Model 单个模型定义。
type Model struct {
	ID   string `yaml:"id"`
	Kind string `yaml:"kind"`
	// Slot 由 kind 推导（见 applyDefaults），不是配置项：槽位表达的是资源互斥关系，
	// 与能力类型一一对应，写进配置只会产生第二份事实。
	Slot string `yaml:"-"`

	Model  string `yaml:"model"`
	MMProj string `yaml:"mmproj"`
	// AudioMMProj 先验路由工具的 ASR 音频塔（Qwen3-ASR mmproj）。与视觉 mmproj
	// 分开声明，使同一个 Qwen3.5 句柄同时具备视觉与语音直接投影能力。
	AudioMMProj string `yaml:"audio_mmproj"`
	Draft       string `yaml:"draft"`
	// AudioAdapter 先验路由工具（kind=tool）的音频投影权重：把 ASR mmproj 塔的
	// 输出直接映射为 Qwen3.5 主干 hidden，不经过「token 转文本再转 token」。
	AudioAdapter string `yaml:"audio_adapter"`

	Ctx int `yaml:"ctx"`
	NGL int `yaml:"ngl"`
	// NCPUMoE 只把前 N 层的 MoE 专家权重留在 CPU，稠密权重仍随 NGL 上卡。
	NCPUMoE int `yaml:"n_cpu_moe"`
	// ExpertProfile 是 STRP v1 外部热度排名；为空时使用顺序排名。
	ExpertProfile string `yaml:"expert_profile"`
	// Engram / 专家池 / MTP 拆分文件：各自只提供张量，装载时并入同一张量表。
	EngramPath   string `yaml:"engram"`
	ExpertsPath  string `yaml:"experts"`
	MTPPath      string `yaml:"mtp"`
	ExpertVRAMMB int    `yaml:"expert_vram_mb"`
	FlashAttn    bool   `yaml:"flash_attn"`

	KVCache KVCache `yaml:"kv_cache"`
	Batch   Batch   `yaml:"batch"`
	Threads int     `yaml:"threads"`

	// KVCacheHotAgents 跨调用保留 KV 快照的子智能体白名单。
	// 这些智能体的系统提示词与工具 Schema 每次相同，快照起点稳定；
	// 未列出的智能体只在本轮连续调用内复用现场 seq，换 key 即丢。
	// 运行时名单（按调用频次自动维护）优先，这里是重排前的静态兜底。
	KVCacheHotAgents []string `yaml:"kv_cache_hot_agents"`

	// KVCacheHotAgentsTopK 自动维护白名单时保留的名额上限；0 表示沿用默认（5）。
	KVCacheHotAgentsTopK int `yaml:"kv_cache_hot_agents_top_k"`

	// SpecDraftMax 每步最多草拟的 token 数；草拟越长单步开销越大，需结合接受率权衡。
	// Qwen3.5/Qwen4Exp：0 关闭，正数为上限。Gemma4：0 沿用原生默认 2，负数关闭。
	// 因此需要明确关闭 Gemma4 投机时应配置负值，不能把 Qwen 系列的 0 语义套用到它。
	SpecDraftMax int `yaml:"spec_draft_max"`
	// SpecSampled 让采样请求也走 MTP 投机（qwen36 引擎 / qwen35moe 模型）：解码快约 1.4 倍，
	// 代价是每轮验收按主模型 argmax 判定，除轮首 token 外不是忠实采样。默认关闭。
	SpecSampled bool     `yaml:"spec_sampled"`
	Sampling    Sampling `yaml:"sampling"`

	Embedding bool   `yaml:"embedding"`
	Pooling   string `yaml:"pooling"`
	// Normalize 嵌入向量是否做 L2 归一化；留空时按 true 处理。
	Normalize *bool `yaml:"normalize"`

	// 图像生成专属
	VAE      string  `yaml:"vae"`
	ClipL    string  `yaml:"clip_l"`
	T5XXL    string  `yaml:"t5xxl"`
	LLM      string  `yaml:"llm"`
	Upscale  string  `yaml:"upscale"`
	VRAM     VRAM    `yaml:"vram"`
	Steps    int     `yaml:"steps"`
	CFGScale float64 `yaml:"cfg_scale"`
	Sampler  string  `yaml:"sampler"`

	// 音乐生成专属（kind=music 且 engine=minimax_music3）。
	// model 为 8B 主干（language_model），其余四件是同一套流水线的组件；
	// 留空的生成参数沿用原生默认（60s / 30 步 / lm_cfg 1.5 / dit_cfg 1.7）。
	Depth    string  `yaml:"depth"`
	Dit      string  `yaml:"dit"`
	Cond     string  `yaml:"cond"`
	Vocoder  string  `yaml:"vocoder"`
	LmCfg    float64 `yaml:"lm_cfg"`
	LmTopK   int     `yaml:"lm_top_k"`
	DitCfg   float64 `yaml:"dit_cfg"`
	Duration float64 `yaml:"duration"`
	PeakClip int     `yaml:"peak_clip"`
	MaxBatch int     `yaml:"max_batch"`
	// KeepLoaded 音乐模型的显存策略：false（默认）严格轮换，AR 组与合成组
	// 不同时驻留；true 两组常驻、省掉每次换组的权重重读，需 16GB 以上显存。
	KeepLoaded bool `yaml:"keep_loaded"`

	// TTS 专属
	Engine      string `yaml:"engine"`
	Codec       string `yaml:"codec"`
	VoiceDesign bool   `yaml:"voice_design"`
	UseFA       bool   `yaml:"use_fa"`
	ClampFP16   bool   `yaml:"clamp_fp16"`
	Language    string `yaml:"language"`
	Instruct    string `yaml:"instruct"`
	// qwen4exp 通道（qwen4 的唯一实现）：引擎编在主库里，这里只给权重包与装载参数。
	// 随附的权重产物：主干 GGUF / *.pack / PLE 分片 / STRP 热度排名。
	Pack string `yaml:"pack"`
	PLE  string `yaml:"ple"`
	// EngramPlacement Engram（PLE）表的驻留方式：ssd 按需从磁盘读（默认，不占内存）、
	// mmap 映射、ram 读进内存并锁页（最快，但占掉整张表的 RAM）。
	EngramPlacement string `yaml:"engram_placement"`
	// EngramRowCache 行缓存条数；0 表示沿用引擎默认。
	EngramRowCache int `yaml:"engram_row_cache"`
	// ExpertCacheMode 热专家槽位策略：auto 交给引擎按显存决定，空则用引擎默认。
	ExpertCacheMode string `yaml:"expert_cache_mode"`
	// PrefillMode 预填充分块：auto 交给引擎按显存决定，空则用引擎默认。
	PrefillMode string `yaml:"prefill_mode"`
	// SpecWindow 投机窗口宽度；0 表示沿用引擎默认。
	SpecWindow int `yaml:"spec_window"`
	// TTS 效果默认值：请求未显式给出时按本条模型配置取值，效果参数跟着模型走。
	// RefText 参考音频转写文本（克隆引擎留空时由 ASR 自动转写）
	RefText string `yaml:"ref_text"`
	Seed    uint64 `yaml:"seed"`
	// DisablePostproc 关闭输出后处理（静音裁剪/峰值归一/边缘淡出）
	DisablePostproc bool `yaml:"disable_postproc"`

	// 人声分离（kind=separate）：model 指向 Spleeter 2stems 的 F16 GGUF，
	// 两个 stem（vocals / accompaniment）在同一个权重文件里。

	IdleUnloadSeconds int `yaml:"idle_unload_seconds"`

	// Role 运行期用途键（解析 mapping 后填）：mapping 里写的用途名，空串表示
	// 该条目未经用途绑定（按物理 id 直接装载）。
	Role string `yaml:"-"`

	// Base 物理模型 id（mapping 绑定的目标）；用途绑定的条目同样填写。
	Base string `yaml:"-"`
}

// Role 用途绑定：把「用途」映射到一个物理模型，并可覆盖该用途的运行策略。
//
// yaml 里可以写成标量（只指定模型）或映射（附带策略覆盖）：
//
//	mapping:
//	  primary_reasoning:
//	    model: gemma-4-12b
//	    kv_cache_hot_agents: [dialogue_bridging]
type Role struct {
	Model string `yaml:"model"`

	KVCacheHotAgents     []string `yaml:"kv_cache_hot_agents"`
	KVCacheHotAgentsTopK *int     `yaml:"kv_cache_hot_agents_top_k"`
	IdleUnloadSeconds    *int     `yaml:"idle_unload_seconds"`
}

// File models.yaml 顶层结构：models 声明物理模型，mapping 声明用途 → 模型。
type File struct {
	Models  []Model
	Mapping map[string]Role
	TTS     TTSPolicy

	// order mapping 的书写顺序（ActiveModels 按它排序，日志稳定）。
	order []string
}

// 语音合成占用三个用途键：克隆（默认）、音色设计、备用克隆引擎。
const (
	RoleVoiceCloning  = "voice_cloning"
	RoleVoiceDesign   = "voice_design"
	RoleVoiceFallback = "voice_fallback"
	// RolePrioriRouting 先验路由工具用途键（模型必须是 kind=tool）。
	RolePrioriRouting = "priori_routing"
)

// IsSpeechRole 报告用途名是否为语音合成的三个用途键之一。
func IsSpeechRole(name string) bool {
	switch name {
	case RoleVoiceCloning, RoleVoiceDesign, RoleVoiceFallback:
		return true
	}
	return false
}

// SpeechModel 返回某语音引擎应使用的模型。
//
// 语义只有一条：三个用途键各绑定一个物理模型——
//   - voice_cloning 是系统默认 TTS（声音克隆）；
//   - voice_design 是音色设计引擎（voice_design: true）；
//   - voice_fallback 是备用克隆引擎（engine: omnivoice）。
//
// 用途未配置时，按引擎特征在 tts 模型里找同类，兼容只声明模型、没写用途的配置；
// 仍找不到即视为未配置。
func (f *File) SpeechModel(engine string, voiceDesign bool) (Model, bool) {
	role := RoleVoiceCloning
	switch {
	case voiceDesign:
		role = RoleVoiceDesign
	case engine == EngineOmniVoice:
		role = RoleVoiceFallback
	}
	if m, ok := f.Resolve(role); ok && m.Kind == KindTTS {
		return m, true
	}
	for _, m := range f.Models {
		if m.Kind != KindTTS || m.VoiceDesign != voiceDesign {
			continue
		}
		if engine == "" || m.Engine == engine {
			return m, true
		}
	}
	return Model{}, false
}

// DefaultTTSModel 返回默认语音合成模型：取 voice_cloning 用途；
// 未绑定时退回第一条 kind=tts 的模型。
func (f *File) DefaultTTSModel() (Model, bool) {
	if m, ok := f.Resolve(RoleVoiceCloning); ok && m.Kind == KindTTS {
		return m, true
	}
	for _, m := range f.ActiveModels() {
		if m.Kind == KindTTS {
			return m, true
		}
	}
	return Model{}, false
}

// byID 按物理 id 索引，Load 后可用。
func (f *File) byID(id string) (Model, bool) {
	for _, m := range f.Models {
		if m.ID == id {
			return m, true
		}
	}
	return Model{}, false
}

// Resolve 解析用途名到生效模型配置（用途级策略覆盖已合并）。
//
// 传物理 id 也能取到条目（Role 为空），但运行期装载只认 ActiveModels 暴露的键，
// 已绑定用途的物理 id 不会重复出现在可装载名单里，避免同一份权重被装两遍。
func (f *File) Resolve(name string) (Model, bool) {
	if role, ok := f.Mapping[name]; ok {
		m, ok := f.byID(role.Model)
		if !ok {
			return Model{}, false
		}
		base := m.ID
		m.Base = base
		m.Role = name
		m.ID = name
		applyRoleOverrides(&m, role)
		return m, true
	}
	m, ok := f.byID(name)
	if !ok {
		return Model{}, false
	}
	m.Base = m.ID
	return m, true
}

// Find 返回指定用途（或物理 id）的生效模型。
func (f *File) Find(id string) (Model, bool) { return f.Resolve(id) }

// ActiveModels 返回运行期可装载的模型名单：先按 mapping 的书写顺序给出用途条目，
// 再补上没有被任何用途引用的物理模型（备用模型，按物理 id 装载）。
func (f *File) ActiveModels() []Model {
	out := make([]Model, 0, len(f.Models))
	used := make(map[string]bool, len(f.Mapping))
	for _, name := range f.order {
		m, ok := f.Resolve(name)
		if !ok {
			continue
		}
		out = append(out, m)
		used[m.Base] = true
	}
	for _, m := range f.Models {
		if used[m.ID] {
			continue
		}
		out = append(out, m)
	}
	return out
}

// RoleNames 返回全部用途名的书写顺序。
func (f *File) RoleNames() []string {
	return append([]string(nil), f.order...)
}

// applyRoleOverrides 把用途级策略覆盖到模型上。
func applyRoleOverrides(m *Model, role Role) {
	if role.KVCacheHotAgents != nil {
		m.KVCacheHotAgents = role.KVCacheHotAgents
	}
	if role.KVCacheHotAgentsTopK != nil && *role.KVCacheHotAgentsTopK > 0 {
		m.KVCacheHotAgentsTopK = *role.KVCacheHotAgentsTopK
	}
	if role.IdleUnloadSeconds != nil && *role.IdleUnloadSeconds > 0 {
		m.IdleUnloadSeconds = *role.IdleUnloadSeconds
	}
}

// BySlot 返回指定槽位的模型。
func (f *File) BySlot(slot string) []Model {
	out := make([]Model, 0, 4)
	for _, m := range f.Models {
		if m.Slot == slot {
			out = append(out, m)
		}
	}
	return out
}

// Load 读取并校验 models.yaml。
func Load(path string) (*File, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取模型配置失败: %w", err)
	}
	return parse(raw, path)
}

// LoadOrCreateDefault 读取 models.yaml；文件缺失或缺少配置项时先经统一机制补齐，再解析。
//
// 「缺失写出 / 已存在补键 / 注释注入」与其他配置文件共用
// assets_embed.EnsureConfigFile 这一份实现，模板也随资源模块发布。
//
// 损坏的清单照常返回错误，不会被静默替换成默认值；写入失败（只读目录等）不阻断
// 启动，直接使用内存里的默认清单。返回 created 表示本次是否新建了文件。
func LoadOrCreateDefault(path string) (f *File, created bool, err error) {
	if name := filepath.Base(path); name != "models.yaml" {
		return nil, false, fmt.Errorf("模型配置文件名必须是 models.yaml: %s", path)
	}
	dir := filepath.Dir(path)

	f, err = Load(path)
	if err == nil {
		// 已存在：先确认它能解析，再交给统一机制补缺失键（补完重读一次）。
		// 顺序很重要——损坏的清单必须在写盘之前就报出来，绝不能被补齐逻辑改写。
		if _, ensureErr := assets_embed.EnsureConfigFile(dir, "models"); ensureErr == nil {
			if refreshed, reloadErr := Load(path); reloadErr == nil {
				f = refreshed
			}
		}
		return f, false, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, false, err
	}

	created, ensureErr := assets_embed.EnsureConfigFile(dir, "models")
	if ensureErr != nil {
		// 落盘失败（只读目录等）：用内存里的默认清单继续，裸启动可用。
		fallback, parseErr := parse(embeddedModelsYAML(), path)
		if parseErr != nil {
			return nil, false, fmt.Errorf("内置默认模型清单无效: %w", parseErr)
		}
		return fallback, false, nil
	}
	f, err = Load(path)
	if err != nil {
		return nil, created, err
	}
	return f, created, nil
}

// parse 解析并校验清单内容（文件与内置默认共用同一套规则）。
//
// 清单由两部分组成：
//   - models：物理模型（权重路径与装载参数），id 是模型自己的名字；
//   - mapping：用途 → 物理模型，决定「什么场景用哪个模型」，可附带用途级策略。
//
// 不再支持条目级参数覆写：换模型就是改 mapping 的一行，不再需要把参数从别的
// 条目搬过来，也不会出现「id 与来源」两套身份。
func parse(raw []byte, path string) (*File, error) {
	var doc struct {
		Models  []yaml.Node `yaml:"models"`
		Mapping yaml.Node   `yaml:"mapping"`
		TTS     TTSPolicy   `yaml:"tts"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("解析模型配置失败: %w", err)
	}
	if len(doc.Models) == 0 {
		return nil, fmt.Errorf("模型配置为空: %s", path)
	}

	ttsPolicy, err := NormalizeTTSPolicy(doc.TTS)
	if err != nil {
		return nil, fmt.Errorf("models.yaml 的 tts 配置无效: %w", err)
	}
	f := &File{
		Models:  make([]Model, 0, len(doc.Models)),
		Mapping: make(map[string]Role),
		TTS:     ttsPolicy,
	}
	seen := make(map[string]bool, len(doc.Models))
	for i := range doc.Models {
		node := &doc.Models[i]
		id := strings.TrimSpace(mappingValue(node, "id"))
		if id == "" {
			return nil, fmt.Errorf("第 %d 个模型缺少 id", i+1)
		}
		if err := validateModelID(id); err != nil {
			return nil, err
		}
		if seen[id] {
			return nil, fmt.Errorf("模型 id 重复: %s", id)
		}
		seen[id] = true
		var m Model
		if err := node.Decode(&m); err != nil {
			return nil, fmt.Errorf("解析模型 %s 失败: %w", id, err)
		}
		m.ID = id
		m.Base = id
		applyDefaults(&m, samplingPresenceOf(node))
		if err := validate(&m); err != nil {
			return nil, fmt.Errorf("模型 %s 配置无效: %w", id, err)
		}
		f.Models = append(f.Models, m)
	}

	if err := f.parseMapping(&doc.Mapping); err != nil {
		return nil, err
	}
	if len(f.Mapping) == 0 {
		return nil, fmt.Errorf("模型配置缺少 mapping（用途 → 模型）: %s", path)
	}
	return f, nil
}

// validateModelID 校验物理模型 id 的命名风格：小写字母/数字起头，只含
// 小写字母、数字、点与连字符（与 mapping 表里的写法一致，如 gemma-4-12b）。
func validateModelID(id string) error {
	for i, r := range id {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '.'
		if !ok {
			return fmt.Errorf("模型 id %q 不符合命名风格（小写字母、数字、点、连字符）", id)
		}
		if i == 0 && (r == '-' || r == '.') {
			return fmt.Errorf("模型 id %q 不能以 %q 起头", id, string(r))
		}
	}
	return nil
}

// parseMapping 解析用途表：值可以是标量（模型 id）或映射（带策略覆盖）。
func (f *File) parseMapping(node *yaml.Node) error {
	if node == nil || node.Kind == 0 {
		return nil
	}
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("mapping 必须是「用途: 模型 id」的映射")
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		name := strings.TrimSpace(node.Content[i].Value)
		if name == "" {
			return fmt.Errorf("mapping 存在空用途名")
		}
		if _, dup := f.Mapping[name]; dup {
			return fmt.Errorf("mapping 用途重复: %s", name)
		}
		value := node.Content[i+1]
		var role Role
		switch value.Kind {
		case yaml.ScalarNode:
			role.Model = strings.TrimSpace(value.Value)
		case yaml.MappingNode:
			if err := value.Decode(&role); err != nil {
				return fmt.Errorf("解析 mapping.%s 失败: %w", name, err)
			}
			role.Model = strings.TrimSpace(role.Model)
		default:
			return fmt.Errorf("mapping.%s 必须是模型 id 或包含 model 的映射", name)
		}
		if role.Model == "" {
			return fmt.Errorf("mapping.%s 缺少 model", name)
		}
		m, ok := f.byID(role.Model)
		if !ok {
			return fmt.Errorf("mapping.%s 指向的模型不存在: %s", name, role.Model)
		}
		if err := validateRoleKind(name, m.Kind); err != nil {
			return err
		}
		if err := validateSpeechRoleTarget(name, m); err != nil {
			return err
		}
		f.Mapping[name] = role
		f.order = append(f.order, name)
	}
	return nil
}

// validateSpeechRoleTarget 校验语音用途与模型形态一致：
// voice_design 必须指向音色设计模型，voice_fallback 必须指向 OmniVoice 模型，
// voice_cloning 不能指向音色设计模型。绑错形态会让合成在运行期才失败。
func validateSpeechRoleTarget(name string, m Model) error {
	switch name {
	case RoleVoiceDesign:
		if !m.VoiceDesign {
			return fmt.Errorf("mapping.%s 指向 %s，但该模型没有 voice_design: true", name, m.ID)
		}
	case RoleVoiceFallback:
		if m.Engine != EngineOmniVoice {
			return fmt.Errorf("mapping.%s 指向 %s，但该模型的 engine 不是 %s", name, m.ID, EngineOmniVoice)
		}
	case RoleVoiceCloning:
		if m.VoiceDesign {
			return fmt.Errorf("mapping.%s 指向 %s，但该模型是音色设计模型", name, m.ID)
		}
	}
	return nil
}

// validateRoleKind 校验用途与模型类型的对应关系：用途是系统的能力位，
// 绑错类型会让装载在运行期才失败，这里提前拦住。
func validateRoleKind(name, kind string) error {
	switch {
	case name == "primary_reasoning":
		if kind != KindLLM && kind != KindVLM {
			return fmt.Errorf("mapping.%s 需要 llm/vlm 模型，实际是 %s", name, kind)
		}
	case name == RolePrioriRouting:
		if kind != KindTool {
			return fmt.Errorf("mapping.%s 需要 tool 模型，实际是 %s", name, kind)
		}
	case name == "image_generation":
		if kind != KindImage {
			return fmt.Errorf("mapping.%s 需要 image 模型，实际是 %s", name, kind)
		}
	case name == "music_generation":
		if kind != KindMusic {
			return fmt.Errorf("mapping.%s 需要 music 模型，实际是 %s", name, kind)
		}
	case name == "lyrics_aligner":
		if kind != KindAlign {
			return fmt.Errorf("mapping.%s 需要 align 模型，实际是 %s", name, kind)
		}
	case IsSpeechRole(name):
		if kind != KindTTS {
			return fmt.Errorf("mapping.%s 需要 tts 模型，实际是 %s", name, kind)
		}
	}
	return nil
}

// mappingValue 取映射节点里某个键的标量值。
func mappingValue(node *yaml.Node, key string) string {
	child := mappingChild(node, key)
	if child == nil {
		return ""
	}
	return strings.TrimSpace(child.Value)
}

// mappingChild 返回映射节点里某个键对应的值节点（不存在时返回 nil）。
func mappingChild(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

// samplingPresence 记录 sampling 下哪些键在配置里显式出现。显式写 0 是用户的
// 真实意图（例如 temperature: 0 走确定性采样），不能被默认值覆盖。
type samplingPresence struct {
	temperature   bool
	topP          bool
	topK          bool
	repeatPenalty bool
}

func samplingPresenceOf(node *yaml.Node) samplingPresence {
	sampling := mappingChild(node, "sampling")
	return samplingPresence{
		temperature:   mappingChild(sampling, "temperature") != nil,
		topP:          mappingChild(sampling, "top_p") != nil,
		topK:          mappingChild(sampling, "top_k") != nil,
		repeatPenalty: mappingChild(sampling, "repeat_penalty") != nil,
	}
}

func applyDefaults(m *Model, present samplingPresence) {
	if m.Slot == "" {
		switch m.Kind {
		case KindTool:
			m.Slot = SlotCPUTool
		case KindImage, KindLLM, KindVLM, KindMusic:
			m.Slot = SlotGPUGenerate
		case KindTTS:
			m.Slot = SlotTTS
		case KindAlign:
			m.Slot = SlotCPUAlign
		}
	}
	if m.Ctx <= 0 {
		m.Ctx = 4096
	}
	if m.NGL == 0 {
		if m.Slot == SlotCPUTool || m.Slot == SlotCPUAlign {
			m.NGL = 0
		} else if m.Kind != KindImage && m.Kind != KindTTS {
			m.NGL = 99
		}
	}
	if m.Batch.NBatch <= 0 {
		m.Batch.NBatch = 2048
	}
	if m.Batch.NUbatch <= 0 {
		m.Batch.NUbatch = 512
	}
	if m.KVCache.K == "" {
		m.KVCache.K = "f16"
	}
	if m.KVCache.V == "" {
		m.KVCache.V = "f16"
	}
	if m.KVCacheHotAgentsTopK <= 0 {
		m.KVCacheHotAgentsTopK = DefaultKVCacheHotAgentsTopK
	}
	if !present.temperature && m.Sampling.Temperature == 0 {
		m.Sampling.Temperature = 0.7
	}
	if !present.topP && m.Sampling.TopP == 0 {
		m.Sampling.TopP = 0.95
	}
	if !present.topK && m.Sampling.TopK == 0 {
		m.Sampling.TopK = 64
	}
	if !present.repeatPenalty && m.Sampling.RepeatPenalty == 0 {
		m.Sampling.RepeatPenalty = 1.0
	}
	if m.Pooling == "" {
		m.Pooling = "mean"
	}
	if m.Normalize == nil {
		def := true
		m.Normalize = &def
	}
	if m.Kind == KindMusic && m.Engine == EngineMiniMaxMusic {
		if m.Steps == 0 {
			m.Steps = 30
		}
		if m.Duration == 0 {
			m.Duration = 60
		}
		if m.LmCfg == 0 {
			m.LmCfg = 1.5
		}
		if m.LmTopK == 0 {
			m.LmTopK = 50
		}
		if m.DitCfg == 0 {
			m.DitCfg = 1.7
		}
		if m.PeakClip == 0 {
			m.PeakClip = 10
		}
		if m.MaxBatch == 0 {
			m.MaxBatch = 1
		}
	}
	if m.IdleUnloadSeconds == 0 {
		if m.Kind == KindTTS {
			m.IdleUnloadSeconds = 300
		} else if m.Slot == SlotGPUGenerate || m.Kind == KindAlign {
			// 生成槽与对齐器（常驻约 1GB 内存）空闲 15 分钟后卸载。
			m.IdleUnloadSeconds = 900
		}
	}
	if m.Model != "" {
		m.Model = filepath.ToSlash(m.Model)
	}
	if m.AudioMMProj != "" {
		m.AudioMMProj = filepath.ToSlash(m.AudioMMProj)
	}
	if m.AudioAdapter != "" {
		m.AudioAdapter = filepath.ToSlash(m.AudioAdapter)
	}
}

func validate(m *Model) error {
	switch m.Kind {
	case KindLLM, KindVLM, KindMusic, KindImage, KindTTS, KindAlign, KindTool:
	default:
		return fmt.Errorf("未知 kind: %s", m.Kind)
	}
	switch m.Slot {
	case SlotGPUGenerate, SlotCPUTool, SlotTTS, SlotCPUAlign:
	default:
		return fmt.Errorf("未知 slot: %s", m.Slot)
	}
	if m.Kind == KindTool {
		// 工具模型始终以嵌入模式装载：同一个句柄同时提供 ht_embedding 与 ht_chat。
		m.Embedding = true
		if m.Slot != SlotCPUTool {
			return fmt.Errorf("tool 模型只能占用 %s 槽位，实际是 %s", SlotCPUTool, m.Slot)
		}
		if m.NGL != 0 {
			return fmt.Errorf("tool 模型只允许 CPU 推理，ngl 必须为 0")
		}
		if m.AudioAdapter != "" && m.AudioMMProj == "" {
			return fmt.Errorf("audio_adapter 需要同时配置 audio_mmproj（ASR 音频塔）")
		}
		if m.AudioMMProj != "" && m.AudioAdapter == "" {
			return fmt.Errorf("audio_mmproj 需要同时配置 audio_adapter")
		}
	}
	if m.Kind != KindTTS && m.Model == "" {
		return fmt.Errorf("缺少 model 路径")
	}
	if m.KVCacheHotAgentsTopK < 0 {
		return fmt.Errorf("kv_cache_hot_agents_top_k 不能为负")
	}
	if m.Kind == KindTTS {
		if m.Model == "" {
			return fmt.Errorf("缺少模型权重")
		}
		switch m.Engine {
		case "qwen", "omnivoice":
		default:
			return fmt.Errorf("未知 tts engine: %s（允许 qwen/omnivoice）", m.Engine)
		}
		if m.Engine == "omnivoice" && m.Codec == "" {
			return fmt.Errorf("OmniVoice 缺少 codec")
		}
		// 语音权重与附属文件（tokenizer / vocoder / codec）必须同目录：
		// 原生层只从 model 的目录名解析附属文件。
		if m.Codec != "" && filepath.Dir(m.Codec) != filepath.Dir(m.Model) {
			return fmt.Errorf("codec 必须与 model 同目录: %s", m.Codec)
		}
		if m.Threads <= 0 {
			m.Threads = 8
		}
	}
	if m.Kind == KindMusic && m.Engine == EngineMiniMaxMusic {
		// 五件 GGUF：主干 + RVQ 深度解码 + 条件编码 + flow DiT + flow VAE。
		required := []struct {
			name  string
			value string
		}{
			{"language_model", m.Model},
			{"rvq_depth_decoder", m.Depth},
			{"condition_encoder", m.Cond},
			{"transformer", m.Dit},
			{"vocoder", m.Vocoder},
		}
		for _, r := range required {
			if r.value == "" {
				return fmt.Errorf("MiniMax Music 3 缺少 %s 权重", r.name)
			}
		}
		// 组件与主干同目录，配置里只写文件名，目录由 model 派生。
		for _, name := range []string{m.Depth, m.Cond, m.Dit, m.Vocoder} {
			if filepath.Dir(name) != "." {
				return fmt.Errorf("音乐组件只写文件名（与 model 同目录）: %s", name)
			}
		}
		if m.Steps < 1 || m.Steps > 200 {
			return fmt.Errorf("steps 超出范围 1~200: %d", m.Steps)
		}
		if m.Duration <= 0 || m.Duration > 360 {
			return fmt.Errorf("duration 超出范围 1~360 秒: %g", m.Duration)
		}
		if m.MaxBatch < 1 {
			return fmt.Errorf("max_batch 必须 ≥ 1")
		}
	}
	// qwen4exp 通道（同进程引擎）：权重包与主干 GGUF 缺一不可，两个 auto 开关留空时按引擎默认。
	if m.Pack != "" {
		if m.EngramPlacement == "" {
			m.EngramPlacement = "ssd"
		}
		switch m.EngramPlacement {
		case "ssd", "mmap", "ram":
		default:
			return fmt.Errorf("engram_placement 只能是 ssd、mmap 或 ram: %s", m.EngramPlacement)
		}
		if m.EngramRowCache < 0 {
			return fmt.Errorf("engram_row_cache 不能为负: %d", m.EngramRowCache)
		}
		if m.ExpertCacheMode == "" {
			m.ExpertCacheMode = "auto"
		}
		if m.PrefillMode == "" {
			m.PrefillMode = "auto"
		}
		if m.SpecWindow == 0 {
			m.SpecWindow = 2
		}
	}
	if m.Kind == KindAlign && m.Threads <= 0 {
		m.Threads = DefaultCPUThreads()
	}
	if m.Kind == KindTool && m.Threads <= 0 {
		m.Threads = DefaultCPUThreads()
	}
	// CPU 槽位强制不走 GPU
	if m.Slot == SlotCPUTool || m.Slot == SlotCPUAlign {
		m.NGL = 0
	}
	return nil
}

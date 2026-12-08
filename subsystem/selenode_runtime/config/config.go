// Package config 定义 Selenode 统一引擎的 models.yaml 配置。
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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
	KindLLM       = "llm"
	KindVLM       = "vlm"
	KindEmbedding = "embedding"
	KindASR       = "asr"
	KindMusic     = "music"
	KindImage     = "image"
	KindTTS       = "tts"
	// KindAlign 歌词强制对齐（Qwen3-ForcedAligner，CPU）。
	KindAlign = "align"
	// KindSeparate 人声分离（Spleeter 2stems，CPU）。
	KindSeparate = "separate"
)

// 槽位类型
const (
	SlotGPUGenerate = "gpu_generate"
	SlotCPUEmbed    = "cpu_embed"
	SlotCPUASR      = "cpu_asr"
	SlotTTS         = "tts"
	// SlotCPUAlign 强制对齐模型独占的 CPU 槽：常驻内存约 1GB，
	// 与 ASR 分开，避免对齐时把转写模型挤掉。
	SlotCPUAlign = "cpu_align"
	// SlotCPUSeparate 人声分离模型独占的 CPU 槽。
	SlotCPUSeparate = "cpu_separate"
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

// DefaultKVPrefixCacheMB 按智能体保存的完整上下文快照默认内存上限（MiB）。
const DefaultKVPrefixCacheMB = 1024

// DefaultKVCacheHotAgentsTopK 自动维护热点白名单的默认名额。
const DefaultKVCacheHotAgentsTopK = 5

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
	ID      string `yaml:"id"`
	Kind    string `yaml:"kind"`
	Slot    string `yaml:"slot"`
	Backend string `yaml:"backend"`

	Model     string `yaml:"model"`
	MMProj    string `yaml:"mmproj"`
	Draft     string `yaml:"draft"`

	Ctx int `yaml:"ctx"`
	NGL int `yaml:"ngl"`
	// NCPUMoE 只把前 N 层的 MoE 专家权重留在 CPU，稠密权重仍随 NGL 上卡。
	NCPUMoE int `yaml:"n_cpu_moe"`
	// ExpertProfile 是 STRP v1 外部热度排名；为空时使用顺序排名。
	ExpertProfile string `yaml:"expert_profile"`
	// Engram / 专家池 / MTP 拆分文件：各自只提供张量，装载时并入同一张量表。
	EngramPath  string `yaml:"engram"`
	ExpertsPath string `yaml:"experts"`
	MTPPath     string `yaml:"mtp"`
	// ExpertCache 是热专家 pair 槽位上限；-1 按排名与 VRAM 预算自动，0 关闭。
	ExpertCache  int  `yaml:"expert_cache"`
	ExpertVRAMMB int  `yaml:"expert_vram_mb"`
	FlashAttn    bool `yaml:"flash_attn"`

	KVCache KVCache `yaml:"kv_cache"`
	Batch   Batch   `yaml:"batch"`
	Threads int     `yaml:"threads"`

	// KVPrefixCacheMB 按智能体标识保存完整上下文 KV 快照的内存上限（MiB）。
	// 快照包含提示词与已生成 token，并在模型卸载后寄存，供跨模型切换恢复。
	// 缺省取 DefaultKVPrefixCacheMB，显式写 0 表示关闭上下文缓存。
	KVPrefixCacheMB *int `yaml:"kv_prefix_cache_mb"`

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
	SpecDraftMax int      `yaml:"spec_draft_max"`
	Sampling     Sampling `yaml:"sampling"`

	// NoPageCache 普通权重按无缓冲读装载：不建整模型映射，读完的字节不主动留在
	// 系统页缓存里。Engram/PLE 等按行随机访问的大表仍单独映射并批量预取，
	// 不复制进权重池；映射不可用时回退为按行读文件。
	NoPageCache bool `yaml:"no_page_cache"`

	// OpOffload 是否允许把 CPU 权重的算子提升到 GPU：nil/-1 自动，0 关闭，1 开启。
	// Qwen4Exp 混合 CPU/GPU 放置时自动关闭，防止 prefill 反复复制主机权重。
	OpOffload *int `yaml:"op_offload"`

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
	ModelDir    string `yaml:"model_dir"`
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
	// KvSnapshotDir 按智能体标识保存会话快照的目录（每个 cache_key 一个文件）；
	// 空表示用 local_data/engine/kv_snapshots。快照的保留/淘汰由主库快照表统一管理。
	KvSnapshotDir string `yaml:"kv_snapshot_dir"`
	// KvSnapshotTotalMB 快照目录的总预算（MiB）：超出时按最旧优先删除；0 表示不限制。
	KvSnapshotTotalMB int `yaml:"kv_snapshot_total_mb"`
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
//	  light_reasoning: qwen-3-0.6b
//	  primary_reasoning:
//	    model: gemma-4-12b
//	    kv_prefix_cache_mb: 4096
//
// 语音只占一个用途键（speech_generation）：model 是系统默认 TTS，
// 同一用途的其它引擎用字段声明，不再各占一个用途名。
type Role struct {
	Model string `yaml:"model"`

	// VoiceDesignModel 音色设计引擎使用的模型（tts，voice_design: true）。
	VoiceDesignModel string `yaml:"voice_design_model"`
	// OmniVoiceModel OmniVoice 克隆引擎使用的模型（tts，engine: omnivoice）。
	OmniVoiceModel string `yaml:"omnivoice_model"`

	KVPrefixCacheMB      *int     `yaml:"kv_prefix_cache_mb"`
	KVCacheHotAgents     []string `yaml:"kv_cache_hot_agents"`
	KVCacheHotAgentsTopK *int     `yaml:"kv_cache_hot_agents_top_k"`
	IdleUnloadSeconds    *int     `yaml:"idle_unload_seconds"`
}

// File models.yaml 顶层结构：models 声明物理模型，mapping 声明用途 → 模型。
type File struct {
	Models  []Model
	Mapping map[string]Role

	// order mapping 的书写顺序（ActiveModels 按它排序，日志稳定）。
	order []string
}

// SpeechRole 语音合成的唯一用途键：系统默认 TTS 用的就是它绑定的 model，
// 音色设计与 OmniVoice 作为该条目的字段存在。
const SpeechRole = "speech_generation"

// SpeechModel 返回某语音引擎应使用的模型。
//
// 语义只有一条：speech_generation 绑定系统默认 TTS（声音克隆），同一用途的
// 其它引擎由字段指向各自的物理模型：
//   - voiceDesign 为真时取 voice_design_model；
//   - engine 为 omnivoice 时取 omnivoice_model；
//   - 其余取 model。
//
// 字段留空或配置里没有该用途时，按引擎特征在 tts 模型里找同类，兼容只声明
// 模型、没写全字段的配置；仍找不到即视为未配置。
func (f *File) SpeechModel(engine string, voiceDesign bool) (Model, bool) {
	role, hasRole := f.Mapping[SpeechRole]
	if hasRole {
		switch {
		case voiceDesign && role.VoiceDesignModel != "":
			if m, ok := f.Resolve(role.VoiceDesignModel); ok {
				return m, true
			}
		case !voiceDesign && engine == EngineOmniVoice && role.OmniVoiceModel != "":
			if m, ok := f.Resolve(role.OmniVoiceModel); ok {
				return m, true
			}
		case !voiceDesign && engine != EngineOmniVoice:
			if m, ok := f.Resolve(SpeechRole); ok && m.Kind == KindTTS {
				return m, true
			}
		}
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

// DefaultTTSModel 返回默认语音合成模型：取 speech_generation 用途；
// 未绑定时退回第一条 kind=tts 的模型。
func (f *File) DefaultTTSModel() (Model, bool) {
	if m, ok := f.Resolve(SpeechRole); ok && m.Kind == KindTTS {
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
	if role.KVPrefixCacheMB != nil {
		v := *role.KVPrefixCacheMB
		m.KVPrefixCacheMB = &v
	}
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
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("解析模型配置失败: %w", err)
	}
	if len(doc.Models) == 0 {
		return nil, fmt.Errorf("模型配置为空: %s", path)
	}

	f := &File{Models: make([]Model, 0, len(doc.Models)), Mapping: make(map[string]Role)}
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
		applyDefaults(&m)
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
		if err := f.validateRoleTargets(name, role); err != nil {
			return err
		}
		f.Mapping[name] = role
		f.order = append(f.order, name)
	}
	return nil
}

// validateRoleTargets 校验用途条目上以字段形式引用的附加模型。
//
// 目前只有语音用字段：speech_generation 的 voice_design_model / omnivoice_model
// 必须指向 tts 模型，且引擎形态与字段名一致；别的用途写这两个字段属于配置错误，
// 否则会被静默忽略、排查时看不到任何提示。
func (f *File) validateRoleTargets(name string, role Role) error {
	if name != SpeechRole {
		if role.VoiceDesignModel != "" || role.OmniVoiceModel != "" {
			return fmt.Errorf("mapping.%s 不是语音用途，不能写 voice_design_model / omnivoice_model", name)
		}
		return nil
	}
	for _, field := range []struct {
		key   string
		id    string
		check func(Model) error
	}{
		{"voice_design_model", role.VoiceDesignModel, func(m Model) error {
			if !m.VoiceDesign {
				return fmt.Errorf("mapping.%s.voice_design_model 指向 %s，但该模型没有 voice_design: true", name, m.ID)
			}
			return nil
		}},
		{"omnivoice_model", role.OmniVoiceModel, func(m Model) error {
			if m.Engine != EngineOmniVoice {
				return fmt.Errorf("mapping.%s.omnivoice_model 指向 %s，但该模型的 engine 不是 %s", name, m.ID, EngineOmniVoice)
			}
			return nil
		}},
	} {
		if field.id == "" {
			continue
		}
		m, ok := f.byID(field.id)
		if !ok {
			return fmt.Errorf("mapping.%s.%s 指向的模型不存在: %s", name, field.key, field.id)
		}
		if m.Kind != KindTTS {
			return fmt.Errorf("mapping.%s.%s 需要 tts 模型，实际是 %s", name, field.key, m.Kind)
		}
		if err := field.check(m); err != nil {
			return err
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
	case name == "light_reasoning":
		if kind != KindLLM {
			return fmt.Errorf("mapping.%s 需要 llm 模型，实际是 %s", name, kind)
		}
	case name == "text_embedding":
		if kind != KindEmbedding {
			return fmt.Errorf("mapping.%s 需要 embedding 模型，实际是 %s", name, kind)
		}
	case name == "audio_transcriber":
		if kind != KindASR {
			return fmt.Errorf("mapping.%s 需要 asr 模型，实际是 %s", name, kind)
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
	case name == "vocal_separator":
		if kind != KindSeparate {
			return fmt.Errorf("mapping.%s 需要 separate 模型，实际是 %s", name, kind)
		}
	case strings.HasPrefix(name, "speech_generation_"):
		return fmt.Errorf("mapping.%s 已废弃：语音只占 %s 一个用途，其它引擎写在 voice_design_model / omnivoice_model 字段", name, SpeechRole)
	case name == SpeechRole:
		if kind != KindTTS {
			return fmt.Errorf("mapping.%s 需要 tts 模型，实际是 %s", name, kind)
		}
	}
	return nil
}

// mappingValue 取映射节点里某个键的标量值。
func mappingValue(node *yaml.Node, key string) string {
	if node == nil || node.Kind != yaml.MappingNode {
		return ""
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return strings.TrimSpace(node.Content[i+1].Value)
		}
	}
	return ""
}

func applyDefaults(m *Model) {
	if m.Slot == "" {
		switch m.Kind {
		case KindEmbedding:
			m.Slot = SlotCPUEmbed
		case KindASR:
			m.Slot = SlotCPUASR
		case KindImage, KindLLM, KindVLM, KindMusic:
			m.Slot = SlotGPUGenerate
		case KindTTS:
			m.Slot = SlotTTS
		case KindAlign:
			m.Slot = SlotCPUAlign
		case KindSeparate:
			m.Slot = SlotCPUSeparate
		}
	}
	if m.Backend == "" {
		m.Backend = BackendAuto
	}
	if m.Ctx <= 0 {
		m.Ctx = 4096
	}
	if m.NGL == 0 {
		if m.Slot == SlotCPUEmbed || m.Slot == SlotCPUASR ||
			m.Slot == SlotCPUAlign || m.Slot == SlotCPUSeparate {
			m.NGL = 0
		} else if m.Kind != KindImage && m.Kind != KindTTS {
			m.NGL = 99
		}
	}
	if m.OpOffload == nil {
		autoOffload := -1
		m.OpOffload = &autoOffload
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
	if m.KVPrefixCacheMB == nil {
		def := DefaultKVPrefixCacheMB
		m.KVPrefixCacheMB = &def
	}
	if m.KVCacheHotAgentsTopK <= 0 {
		m.KVCacheHotAgentsTopK = DefaultKVCacheHotAgentsTopK
	}
	if m.Sampling.Temperature == 0 {
		m.Sampling.Temperature = 0.7
	}
	if m.Sampling.TopP == 0 {
		m.Sampling.TopP = 0.95
	}
	if m.Sampling.TopK == 0 {
		m.Sampling.TopK = 64
	}
	if m.Sampling.RepeatPenalty == 0 {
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
		} else if m.Slot == SlotGPUGenerate {
			m.IdleUnloadSeconds = 900
		} else if m.Kind == KindAlign || m.Kind == KindSeparate {
			// 对齐器常驻约 1GB 内存，空闲 15 分钟后卸载。
			m.IdleUnloadSeconds = 900
		} else if m.Kind == KindASR {
			// ASR 只在接入音频时使用，纯 CPU 不占显存：空闲 2 分钟后回收。
			m.IdleUnloadSeconds = 120
		}
	}
	if m.Model != "" {
		m.Model = filepath.ToSlash(m.Model)
	}
}

func validate(m *Model) error {
	switch m.Kind {
	case KindLLM, KindVLM, KindEmbedding, KindASR, KindMusic, KindImage, KindTTS,
		KindAlign, KindSeparate:
	default:
		return fmt.Errorf("未知 kind: %s", m.Kind)
	}
	switch m.Slot {
	case SlotGPUGenerate, SlotCPUEmbed, SlotCPUASR, SlotTTS, SlotCPUAlign, SlotCPUSeparate:
	default:
		return fmt.Errorf("未知 slot: %s", m.Slot)
	}
	switch m.Backend {
	case BackendAuto, BackendCUDA, BackendCPU:
	default:
		return fmt.Errorf("未知 backend: %s", m.Backend)
	}
	if m.Kind != KindTTS && m.Model == "" {
		return fmt.Errorf("缺少 model 路径")
	}
	if m.KVPrefixCacheMB != nil && *m.KVPrefixCacheMB < 0 {
		return fmt.Errorf("kv_prefix_cache_mb 不能为负")
	}
	if m.KVCacheHotAgentsTopK < 0 {
		return fmt.Errorf("kv_cache_hot_agents_top_k 不能为负")
	}
	if m.Kind == KindTTS {
		if m.ModelDir == "" {
			return fmt.Errorf("缺少 model_dir")
		}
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
		if m.Threads <= 0 {
			m.Threads = 8
		}
	}
	if m.Kind == KindMusic && m.Engine == EngineMiniMaxMusic {
		if m.ModelDir == "" {
			return fmt.Errorf("缺少 model_dir")
		}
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
		if m.KvSnapshotTotalMB < 0 {
			return fmt.Errorf("kv_snapshot_total_mb 不能为负: %d", m.KvSnapshotTotalMB)
		}
		if m.KvSnapshotTotalMB == 0 {
			m.KvSnapshotTotalMB = 4096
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
	if m.Kind == KindSeparate && strings.TrimSpace(m.Model) == "" {
		return fmt.Errorf("缺少 model 权重（Spleeter GGUF）")
	}
	if m.Kind == KindAlign || m.Kind == KindSeparate {
		if m.Threads <= 0 {
			m.Threads = 4
		}
	}
	// CPU 槽位强制不走 GPU
	if m.Slot == SlotCPUEmbed || m.Slot == SlotCPUASR ||
		m.Slot == SlotCPUAlign || m.Slot == SlotCPUSeparate {
		m.NGL = 0
		if m.Backend == BackendAuto {
			m.Backend = BackendCPU
		}
	}
	return nil
}

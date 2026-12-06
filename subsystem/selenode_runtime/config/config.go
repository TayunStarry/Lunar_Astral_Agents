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

// defaultModelsYAML 随二进制内嵌的标准模型清单（由 subsystem/assets_embed 的 config 域提供）：
// 隔离环境（无 local_data/config/models.yaml）裸启动时用它落盘并继续初始化。
// 路径全部指向 local_data/models 下的约定文件名，
// 模型文件是否就绪由按需装载决定，不阻断启动。
func defaultModelsYAML() []byte {
	return assets_embed.DefaultModelsYAML()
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

	Model  string `yaml:"model"`
	MMProj string `yaml:"mmproj"`
	Draft  string `yaml:"draft"`

	Ctx       int  `yaml:"ctx"`
	NGL       int  `yaml:"ngl"`
	FlashAttn bool `yaml:"flash_attn"`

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
	// TTS 效果默认值：请求未显式给出时按本条模型配置取值，效果参数跟着模型走。
	// RefText 参考音频转写文本（克隆引擎留空时由 ASR 自动转写）
	RefText string `yaml:"ref_text"`
	Seed    uint64 `yaml:"seed"`
	// DisablePostproc 关闭输出后处理（静音裁剪/峰值归一/边缘淡出）
	DisablePostproc bool `yaml:"disable_postproc"`

	// 人声分离专属（kind=separate）：model 为人声模型，accompaniment 为伴奏模型，
	// 两者都是 Spleeter 2stems 的 ONNX 导出。
	Accompaniment string `yaml:"accompaniment"`

	IdleUnloadSeconds int `yaml:"idle_unload_seconds"`

	// Overrides 本条目的参数来源（yaml 键：overrides）。解析期已把来源的参数并进本条目，
	// 这里只保留来源 id 供日志与排查使用。
	Overrides string `yaml:"-"`
}

// File models.yaml 顶层结构。
type File struct {
	// DefaultTTS 默认语音合成模型 id（留空时取第一条 kind=tts 条目）。
	DefaultTTS string  `yaml:"default_tts"`
	Models     []Model `yaml:"models"`
}

// DefaultTTSModel 返回默认语音合成模型；未配置时取第一条 kind=tts 条目。
func (f *File) DefaultTTSModel() (Model, bool) {
	if f.DefaultTTS != "" {
		return f.byID(f.DefaultTTS)
	}
	for _, m := range f.Models {
		if m.Kind == KindTTS {
			return m, true
		}
	}
	return Model{}, false
}

// byID 按 id 索引，Load 后可用。
func (f *File) byID(id string) (Model, bool) {
	for _, m := range f.Models {
		if m.ID == id {
			return m, true
		}
	}
	return Model{}, false
}

// Find 返回指定 id 的模型。
func (f *File) Find(id string) (Model, bool) { return f.byID(id) }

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

// LoadOrCreateDefault 读取 models.yaml；文件不存在时把内置默认清单写入该路径再解析。
//
// 只兜底「文件缺失」：清单存在但损坏、为空或校验不通过时照常返回错误，
// 避免把用户的错误配置静默替换成默认值。写入失败（只读目录等）不阻断启动，
// 直接使用内存里的默认清单。
//
// 返回 created 表示本次是否新建了文件，供上层记一条启动日志。
func LoadOrCreateDefault(path string) (f *File, created bool, err error) {
	f, err = Load(path)
	if err == nil {
		return f, false, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, false, err
	}

	if mkErr := os.MkdirAll(filepath.Dir(path), 0o755); mkErr == nil {
		if writeErr := os.WriteFile(path, defaultModelsYAML(), 0o644); writeErr == nil {
			created = true
		}
	}

	f, parseErr := parse(defaultModelsYAML(), path)
	if parseErr != nil {
		return nil, created, fmt.Errorf("内置默认模型清单无效: %w", parseErr)
	}
	return f, created, nil
}

// parse 解析并校验清单内容（文件与内置默认共用同一套规则）。
//
// 支持参数覆写：条目写 `overrides: <来源 id>` 时，它的生效配置 = 本条目原始 YAML +
// 来源条目写出的键，来源优先；id 仍是本条目自己，来源条目照常作为独立模型存在。
// 合并发生在默认值填充之前，所以来源里显式写的 0/false/空串同样会生效。
func parse(raw []byte, path string) (*File, error) {
	var doc struct {
		DefaultTTS string      `yaml:"default_tts"`
		Models     []yaml.Node `yaml:"models"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("解析模型配置失败: %w", err)
	}
	if len(doc.Models) == 0 {
		return nil, fmt.Errorf("模型配置为空: %s", path)
	}

	nodes := make(map[string]*yaml.Node, len(doc.Models))
	order := make([]string, 0, len(doc.Models))
	for i := range doc.Models {
		node := &doc.Models[i]
		id := strings.TrimSpace(mappingValue(node, "id"))
		if id == "" {
			return nil, fmt.Errorf("第 %d 个模型缺少 id", i+1)
		}
		if _, dup := nodes[id]; dup {
			return nil, fmt.Errorf("模型 id 重复: %s", id)
		}
		nodes[id] = node
		order = append(order, id)
	}

	// overrideSrc：本条目 -> 参数来源 id。
	overrideSrc := make(map[string]string, 2)
	for _, id := range order {
		src := strings.TrimSpace(mappingValue(nodes[id], overlayKey))
		if src == "" {
			continue
		}
		if src == id {
			return nil, fmt.Errorf("模型 %s 不能以自己为覆写来源", id)
		}
		if _, ok := nodes[src]; !ok {
			return nil, fmt.Errorf("模型 %s 的覆写来源不存在: %s", id, src)
		}
		overrideSrc[id] = src
	}
	for id, src := range overrideSrc {
		if _, chained := overrideSrc[src]; chained {
			return nil, fmt.Errorf("模型 %s 的覆写来源 %s 自身也在覆写，不支持链式覆写", id, src)
		}
	}

	f := &File{DefaultTTS: doc.DefaultTTS, Models: make([]Model, 0, len(order))}
	for _, id := range order {
		node := nodes[id]
		src := overrideSrc[id]
		if src != "" {
			node = mergeMapping(node, nodes[src])
		}
		var m Model
		if err := node.Decode(&m); err != nil {
			return nil, fmt.Errorf("解析模型 %s 失败: %w", id, err)
		}
		m.ID = id
		m.Overrides = src
		applyDefaults(&m)
		if err := validate(&m); err != nil {
			return nil, fmt.Errorf("模型 %s 配置无效: %w", id, err)
		}
		f.Models = append(f.Models, m)
	}
	return f, nil
}

// overlayKey 声明本条目的参数取自哪个模型 id 的 yaml 键。
const overlayKey = "overrides"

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

// mergeMapping 把覆写条目叠在目标条目上：同名键由覆写条目替换，其余键沿用目标。
// 覆写声明键与覆写条目自己的 id 不进结果——生效模型的 id 始终是目标 id。
func mergeMapping(base, overlay *yaml.Node) *yaml.Node {
	merged := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	if base != nil && base.Kind == yaml.MappingNode {
		merged.Content = append(merged.Content, base.Content...)
	}
	if overlay == nil || overlay.Kind != yaml.MappingNode {
		return merged
	}
	for i := 0; i+1 < len(overlay.Content); i += 2 {
		key := overlay.Content[i]
		if key.Value == overlayKey || key.Value == "id" {
			continue
		}
		replaced := false
		for j := 0; j+1 < len(merged.Content); j += 2 {
			if merged.Content[j].Value == key.Value {
				merged.Content[j+1] = overlay.Content[i+1]
				replaced = true
				break
			}
		}
		if !replaced {
			merged.Content = append(merged.Content, key, overlay.Content[i+1])
		}
	}
	return merged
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
	if m.Kind == KindSeparate {
		if m.Accompaniment == "" {
			return fmt.Errorf("缺少 accompaniment 权重")
		}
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

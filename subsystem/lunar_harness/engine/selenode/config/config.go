// Package config 定义 Selenode 统一引擎的 models.yaml 配置。
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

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

// 音乐引擎：minimaxmusic.cpp（MiniMax Music 3 / GGML，selenode_runtime_5.dll）。
const EngineMiniMaxMusic = "minimax_music3"

// 后端类型
const (
	BackendAuto   = "auto"
	BackendCUDA   = "cuda"
	BackendVulkan = "vulkan"
	BackendCPU    = "cpu"
)

// DefaultKVPrefixCacheMB 按智能体保存的完整上下文快照默认内存上限（MiB）。
const DefaultKVPrefixCacheMB = 1024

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
	// Mmap 留空时不表态，沿用原生默认（开启 mmap）；显式写 false 才关闭。
	Mmap *bool `yaml:"mmap"`

	KVCache KVCache `yaml:"kv_cache"`
	Batch   Batch   `yaml:"batch"`
	Threads int     `yaml:"threads"`

	// KVPrefixCacheMB 按智能体标识保存完整上下文 KV 快照的内存上限（MiB）。
	// 快照包含提示词与已生成 token，并在模型卸载后寄存，供跨模型切换恢复。
	// 缺省取 DefaultKVPrefixCacheMB，显式写 0 表示关闭上下文缓存。
	KVPrefixCacheMB *int `yaml:"kv_prefix_cache_mb"`

	// SpecDraftMax MTP 每步最多草拟的 token 数。0 表示沿用原生默认值（2）。
	// 草拟越长单步开销越大，需与接受率一起权衡。
	SpecDraftMax int `yaml:"spec_draft_max"`

	Sampling  Sampling `yaml:"sampling"`
	Reasoning string   `yaml:"reasoning"`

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
	Resources   string `yaml:"resources"`
	VoiceDesign bool   `yaml:"voice_design"`
	UseFA       bool   `yaml:"use_fa"`
	ClampFP16   bool   `yaml:"clamp_fp16"`
	Language    string `yaml:"language"`
	Instruct    string `yaml:"instruct"`

	// 人声分离专属（kind=separate）：model 为人声模型，accompaniment 为伴奏模型，
	// 两者都是 Spleeter 2stems 的 ONNX 导出。
	Accompaniment string `yaml:"accompaniment"`

	IdleUnloadSeconds int `yaml:"idle_unload_seconds"`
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
	var f File
	if err := yaml.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("解析模型配置失败: %w", err)
	}
	if len(f.Models) == 0 {
		return nil, fmt.Errorf("模型配置为空: %s", path)
	}
	seen := map[string]struct{}{}
	for i := range f.Models {
		m := &f.Models[i]
		if strings.TrimSpace(m.ID) == "" {
			return nil, fmt.Errorf("第 %d 个模型缺少 id", i+1)
		}
		if _, dup := seen[m.ID]; dup {
			return nil, fmt.Errorf("模型 id 重复: %s", m.ID)
		}
		seen[m.ID] = struct{}{}
		applyDefaults(m)
		if err := validate(m); err != nil {
			return nil, fmt.Errorf("模型 %s 配置无效: %w", m.ID, err)
		}
	}
	return &f, nil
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
	case BackendAuto, BackendCUDA, BackendVulkan, BackendCPU:
	default:
		return fmt.Errorf("未知 backend: %s", m.Backend)
	}
	if m.Kind != KindTTS && m.Model == "" {
		return fmt.Errorf("缺少 model 路径")
	}
	if m.KVPrefixCacheMB != nil && *m.KVPrefixCacheMB < 0 {
		return fmt.Errorf("kv_prefix_cache_mb 不能为负")
	}
	if m.Kind == KindTTS {
		if m.ModelDir == "" {
			return fmt.Errorf("缺少 model_dir")
		}
		if m.Engine != "gpt_sovits" && m.Model == "" {
			return fmt.Errorf("缺少模型权重")
		}
		switch m.Engine {
		case "qwen", "omnivoice", "gpt_sovits":
		default:
			return fmt.Errorf("未知 tts engine: %s（允许 qwen/omnivoice/gpt_sovits）", m.Engine)
		}
		if m.Engine == "omnivoice" && m.Codec == "" {
			return fmt.Errorf("OmniVoice 缺少 codec")
		}
		if m.Engine == "gpt_sovits" {
			// GPT-SoVITS 的权重是一组 ONNX + config.json，model 只记配置文件名。
			if m.Model == "" {
				m.Model = filepath.ToSlash(filepath.Join(m.ModelDir, "config.json"))
			}
			if m.Resources == "" {
				m.Resources = filepath.ToSlash(filepath.Join(m.ModelDir, "res"))
			}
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

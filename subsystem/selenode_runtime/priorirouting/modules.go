package priorirouting

// modules.go PR08v2 重置版标准模块注册表与能力目录。
//
// 标准模块共 10 个（kind 固定为 backbone / perception / bridge / adapter / tool）：
//   core / vision / audio / bridge.audio /
//   adapter.asr / adapter.abstract / adapter.route / adapter.reverse /
//   tool.spleeter / tool.ngram
//
// 已移除 out-of-scope 的 adapter.tool 及 1.0 的所有临时补丁模块；能力目录严格限定为
// asr / embed / abstract / spleeter / reverse 五项。运行时与打包器共享同一份命名。

// ModuleID PR08v2 重置版标准模块名。
type ModuleID string

const (
	// ModuleCore 文本主干（backbone）。
	ModuleCore ModuleID = "core"
	// ModuleVision 视觉投影（perception）。
	ModuleVision ModuleID = "vision"
	// ModuleAudio ASR 音频塔与自带投影（perception）。
	ModuleAudio ModuleID = "audio"
	// ModuleBridgeAudio 音频单层线性桥接（bridge）。
	ModuleBridgeAudio ModuleID = "bridge.audio"
	// ModuleAdapterASR 语音转写能力适配器（adapter，role=asr）。
	ModuleAdapterASR ModuleID = "adapter.asr"
	// ModuleAdapterAbstract 长文摘要能力适配器（adapter，role=abstract）。
	ModuleAdapterAbstract ModuleID = "adapter.abstract"
	// ModuleAdapterRoute 自动路由能力适配器（adapter，role=route）。
	ModuleAdapterRoute ModuleID = "adapter.route"
	// ModuleAdapterReverse 嵌入向量反向理解适配器（adapter，role=reverse）：
	// 装载反向投影器与图文跨模态对齐器，输出 soft token 前缀。
	ModuleAdapterReverse ModuleID = "adapter.reverse"
	// ModuleToolSpleeter 人声提取工具（tool）。
	ModuleToolSpleeter ModuleID = "tool.spleeter"
	// ModuleToolNgram n-gram 先验表（tool），仅服务 abstract 与 route。
	ModuleToolNgram ModuleID = "tool.ngram"
)

// ModuleKind 模块类别。
type ModuleKind string

const (
	ModuleKindBackbone   ModuleKind = "backbone"
	ModuleKindPerception ModuleKind = "perception"
	ModuleKindBridge     ModuleKind = "bridge"
	ModuleKindAdapter    ModuleKind = "adapter"
	ModuleKindTool       ModuleKind = "tool"
)

// ModuleSpec 一个标准模块的静态定义。
type ModuleSpec struct {
	ID          ModuleID   `json:"module"`
	Kind        ModuleKind `json:"kind"`
	Role        string     `json:"role,omitempty"`
	Contract    string     `json:"contract"`
	Required    bool       `json:"required"`
	Description string     `json:"description"`
}

// StandardModules PR08v2 重置版标准模块目录（顺序即 GGUF 与打包清单顺序）。
var StandardModules = []ModuleSpec{
	{ID: ModuleCore, Kind: ModuleKindBackbone, Contract: "llm.qwen35", Required: true,
		Description: "Qwen3.5 0.8B 文本主干（MiniLunar GramLoRA 权重）"},
	{ID: ModuleVision, Kind: ModuleKindPerception, Contract: "clip.vision", Required: true,
		Description: "视觉 mmproj 投影"},
	{ID: ModuleAudio, Kind: ModuleKindPerception, Contract: "clip.audio", Required: true,
		Description: "Qwen3-ASR 0.6B 音频塔与自带投影"},
	{ID: ModuleBridgeAudio, Kind: ModuleKindBridge, Contract: "audio_adapter.linear", Required: true,
		Description: "音频到文本主干的单层线性桥接"},
	{ID: ModuleAdapterASR, Kind: ModuleKindAdapter, Role: "asr", Contract: "lora.qwen35", Required: true,
		Description: "语音转写适配器"},
	{ID: ModuleAdapterAbstract, Kind: ModuleKindAdapter, Role: "abstract", Contract: "lora.qwen35", Required: true,
		Description: "长文有损摘要适配器"},
	{ID: ModuleAdapterRoute, Kind: ModuleKindAdapter, Role: "route", Contract: "lora.qwen35", Required: true,
		Description: "自动路由适配器（五类能力判定）"},
	{ID: ModuleAdapterReverse, Kind: ModuleKindAdapter, Role: "reverse", Contract: "reverse.pr08v2", Required: true,
		Description: "嵌入向量反向理解投影器与图文对齐器（soft token 前缀）"},
	{ID: ModuleToolSpleeter, Kind: ModuleKindTool, Contract: "spleeter.v1", Required: true,
		Description: "人声提取工具（selenode_spleeter）"},
	{ID: ModuleToolNgram, Kind: ModuleKindTool, Contract: "ngram.q35eng1", Required: true,
		Description: "n-gram 先验表，仅用于摘要生成与路由匹配增强"},
}

// StandardModule 按 ID 查模块定义。
func StandardModule(id ModuleID) (ModuleSpec, bool) {
	for _, m := range StandardModules {
		if m.ID == id {
			return m, true
		}
	}
	return ModuleSpec{}, false
}

// StandardModuleIDs 返回全部标准模块 ID（按标准顺序）。
func StandardModuleIDs() []ModuleID {
	out := make([]ModuleID, 0, len(StandardModules))
	for _, m := range StandardModules {
		out = append(out, m.ID)
	}
	return out
}

// NgramMode 能力对 n-gram 先验机制的许可等级。
type NgramMode string

const (
	// NgramForbidden 完全不触发 n-gram；显式开启返回 ERR_NGRAM_NOT_APPLICABLE。
	NgramForbidden NgramMode = "forbidden"
	// NgramAllowed 允许 n-gram 引导增强（仅 abstract 与 route 模块）。
	NgramAllowed NgramMode = "allowed"
)

// PreprocessImageMaxEdge 引擎层图片预处理边长上限（PR08v2 契约）。
const PreprocessImageMaxEdge = 768

// PreprocessImageMaxEdgeTag 能力目录中声明引擎层预处理需求的稳定标签。
const PreprocessImageMaxEdgeTag = "image_max_edge=768"

// CapabilitySpec 一个能力的完整静态定义。
type CapabilitySpec struct {
	Capability   Capability `json:"capability"`
	Title        string     `json:"title"`
	Modules      []ModuleID `json:"modules"`
	LoRAKey      string     `json:"lora_key,omitempty"` // Config.Loras 的角色键：asr/abstract
	RequireLoRA  bool       `json:"require_lora,omitempty"`
	Ngram        NgramMode  `json:"ngram"`
	DefaultNgram bool       `json:"default_ngram,omitempty"`
	Preprocess   []string   `json:"preprocess,omitempty"`
	Reason       string     `json:"reason"`
	Layer        string     `json:"layer"` // model | engine
}

// capabilitySpecs PR08v2 重置版能力目录（五项能力）。
var capabilitySpecs = map[Capability]CapabilitySpec{
	CapASR: {
		Capability:  CapASR,
		Title:       "语音转写",
		Modules:     []ModuleID{ModuleCore, ModuleAudio, ModuleBridgeAudio, ModuleAdapterASR},
		LoRAKey:     "asr",
		RequireLoRA: true,
		Ngram:       NgramForbidden,
		Reason:      "audio 音频塔经 bridge.audio 单层线性桥接映射为 token，挂 adapter.asr；声学转写不启用 n-gram",
		Layer:       "model",
	},
	CapEmbed: {
		Capability: CapEmbed,
		Title:      "文本与图片嵌入",
		Modules:    []ModuleID{ModuleCore, ModuleVision},
		Ngram:      NgramForbidden,
		Reason:     "文本嵌入使用 core，图片嵌入使用 core + vision；两种模态共享同一 1024 维语义空间，不挂适配器、不启用 n-gram",
		Layer:      "model",
	},
	CapAbstract: {
		Capability:   CapAbstract,
		Title:        "长文有损摘要",
		Modules:      []ModuleID{ModuleCore, ModuleAdapterAbstract, ModuleToolNgram},
		LoRAKey:      "abstract",
		RequireLoRA:  true,
		Ngram:        NgramAllowed,
		DefaultNgram: true,
		Reason:       "语义分窗 → 逐窗嵌入 → 查询嵌入 → TopK 筛选 → core + adapter.abstract 生成；n-gram 仅服务摘要生成",
		Layer:        "model",
	},
	CapSpleeter: {
		Capability: CapSpleeter,
		Title:      "人声提取",
		Modules:    []ModuleID{ModuleToolSpleeter},
		Ngram:      NgramForbidden,
		Reason:     "人声提取由 tool.spleeter 模块执行，不挂适配器、不启用 n-gram",
		Layer:      "model",
	},
	CapReverse: {
		Capability:  CapReverse,
		Title:       "嵌入向量反向理解",
		Modules:     []ModuleID{ModuleCore, ModuleAdapterAbstract, ModuleAdapterReverse},
		LoRAKey:     "abstract",
		RequireLoRA: true,
		Ngram:       NgramForbidden,
		Reason:      "adapter.reverse 将文本窗口或图片嵌入向量投影为 soft token 前缀，core + adapter.abstract 生成粗粒度全局印象；不启用 n-gram",
		Layer:       "model",
	},
}

// CapabilitySpecOf 返回能力定义。
func CapabilitySpecOf(capability Capability) (CapabilitySpec, bool) {
	spec, ok := capabilitySpecs[capability]
	return spec, ok
}

// Capabilities 返回 PR08v2 重置版能力清单（稳定顺序，严格五项）。
func Capabilities() []Capability {
	return []Capability{CapASR, CapEmbed, CapAbstract, CapSpleeter, CapReverse}
}

// moduleStrings 把模块 ID 列表转成响应里的字符串列表。
func moduleStrings(ids []ModuleID) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, string(id))
	}
	return out
}

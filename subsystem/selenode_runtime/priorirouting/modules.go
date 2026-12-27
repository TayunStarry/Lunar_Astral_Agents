package priorirouting

// modules.go PR09（Lunar-UniTool）标准模块注册表与显式能力目录。
//
// 八个标准模块，分为三层：
//   主干/感知层：core / vision / audio / bridge.audio
//   语义适配层：adapter.asr / adapter.abstract（共享印象生成器） / adapter.reverse（对齐器 + 反向投影器）
//   信号工具层：tool.spleeter
//
// 自动路由适配器 adapter.route 与 n-gram 表 tool.ngram 已从架构中彻底移除；
// 运行时与打包器共享同一份模块与能力命名，任何不匹配都 fail-closed。

// ModuleID PR09 标准模块名。
type ModuleID string

const (
	ModuleCore            ModuleID = "core"
	ModuleVision          ModuleID = "vision"
	ModuleAudio           ModuleID = "audio"
	ModuleBridgeAudio     ModuleID = "bridge.audio"
	ModuleAdapterASR      ModuleID = "adapter.asr"
	ModuleAdapterAbstract ModuleID = "adapter.abstract"
	ModuleAdapterReverse  ModuleID = "adapter.reverse"
	ModuleToolSpleeter    ModuleID = "tool.spleeter"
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

// StandardModules PR09 标准模块目录（顺序即 GGUF 与打包清单顺序）。
var StandardModules = []ModuleSpec{
	{ID: ModuleCore, Kind: ModuleKindBackbone, Contract: "llm.qwen35", Required: true,
		Description: "Qwen3.5 0.8B 文本主干（Q4_K_S 基座权重）"},
	{ID: ModuleVision, Kind: ModuleKindPerception, Contract: "clip.vision", Required: true,
		Description: "视觉 mmproj 投影"},
	{ID: ModuleAudio, Kind: ModuleKindPerception, Contract: "clip.audio", Required: true,
		Description: "Qwen3-ASR 0.6B 音频塔与自带投影"},
	{ID: ModuleBridgeAudio, Kind: ModuleKindBridge, Contract: "audio_adapter.linear", Required: true,
		Description: "音频到文本主干的单层线性桥接"},
	{ID: ModuleAdapterASR, Kind: ModuleKindAdapter, Role: "asr", Contract: "lora.qwen35", Required: true,
		Description: "语音转写适配器"},
	{ID: ModuleAdapterAbstract, Kind: ModuleKindAdapter, Role: "abstract", Contract: "lora.qwen35", Required: true,
		Description: "共享中文印象/摘要生成适配器"},
	{ID: ModuleAdapterReverse, Kind: ModuleKindAdapter, Role: "reverse", Contract: "reverse.unitool", Required: true,
		Description: "图文跨模态对齐器 + 嵌入向量反向投影器（soft token 前缀）"},
	{ID: ModuleToolSpleeter, Kind: ModuleKindTool, Contract: "spleeter.v1", Required: true,
		Description: "人声提取工具（selenode_spleeter）"},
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

// PreprocessImageMaxEdge 引擎层图片预处理边长上限。
const PreprocessImageMaxEdge = 768

// PreprocessImageMaxEdgeTag 能力目录中声明引擎层预处理需求的稳定标签。
const PreprocessImageMaxEdgeTag = "image_max_edge=768"

// CapabilitySpec 一个能力的完整静态定义。
type CapabilitySpec struct {
	Capability  Capability `json:"capability"`
	Title       string     `json:"title"`
	Modules     []ModuleID `json:"modules"`
	LoRAKey     string     `json:"lora_key,omitempty"`
	RequireLoRA bool       `json:"require_lora,omitempty"`
	Preprocess  []string   `json:"preprocess,omitempty"`
	Reason      string     `json:"reason"`
	Layer       string     `json:"layer"` // model | engine
}

// capabilitySpecs PR09 能力目录（四项核心能力 + 摘要兼容能力）。
var capabilitySpecs = map[Capability]CapabilitySpec{
	CapASR: {
		Capability:  CapASR,
		Title:       "语音转写",
		Modules:     []ModuleID{ModuleCore, ModuleAudio, ModuleBridgeAudio, ModuleAdapterASR},
		LoRAKey:     "asr",
		RequireLoRA: true,
		Reason:      "audio 音频塔经 bridge.audio 单层线性桥接映射为 token，挂 adapter.asr",
		Layer:       "model",
	},
	CapEmbed: {
		Capability: CapEmbed,
		Title:      "文本与图片嵌入",
		Modules:    []ModuleID{ModuleCore, ModuleVision},
		Reason:     "文本嵌入使用 core；图片/多帧序列嵌入使用 core + vision + adapter.reverse 内的图文对齐器，输出同一 1024 维语义空间向量",
		Layer:      "model",
	},
	CapAbstract: {
		Capability:  CapAbstract,
		Title:       "长文有损摘要（兼容）",
		Modules:     []ModuleID{ModuleCore, ModuleAdapterAbstract},
		LoRAKey:     "abstract",
		RequireLoRA: true,
		Reason:      "语义分窗 → 逐窗嵌入 → 查询嵌入 → TopK 筛选 → core + adapter.abstract 生成；无 n-gram",
		Layer:       "model",
	},
	CapSpleeter: {
		Capability: CapSpleeter,
		Title:      "人声提取",
		Modules:    []ModuleID{ModuleToolSpleeter},
		Reason:     "人声提取由 tool.spleeter 模块执行",
		Layer:      "model",
	},
	CapReverse: {
		Capability:  CapReverse,
		Title:       "嵌入向量反向理解",
		Modules:     []ModuleID{ModuleCore, ModuleAdapterAbstract, ModuleAdapterReverse},
		LoRAKey:     "abstract",
		RequireLoRA: true,
		Reason:      "adapter.reverse 将文本窗口或图片嵌入向量投影为 soft token 前缀，core + adapter.abstract 生成粗粒度全局印象",
		Layer:       "model",
	},
}

// CapabilitySpecOf 返回能力定义。
func CapabilitySpecOf(capability Capability) (CapabilitySpec, bool) {
	spec, ok := capabilitySpecs[capability]
	return spec, ok
}

// Capabilities 返回 PR09 能力清单（稳定顺序）。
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
package priorirouting

// modules.go PR11（Lunar-QuadCore 0.8B）标准模块注册表与显式能力目录。
//
// 四个核心能力模块（ASR / 图文嵌入 / 反向理解 / 人声分离）由九个物理分区承载：
//   共享基础：core / vision / audio / bridge.audio
//   能力适配：adapter.asr（仅 ASR LoRA） / embed.text / embed.image
//   反向理解：reverse.concept（模态概念头 + 486 词典 + 同模态语义记忆库）
//   信号工具：tool.spleeter
//
// PR11 架构中不存在 adapter.abstract、adapter.reverse（soft-token）、adapter.route、
// tool.ngram / Engram 或自动路由模块；任何模块缺失或不匹配都 fail-closed。

// ModuleID PR11 标准模块名。
type ModuleID string

const (
	ModuleCore            ModuleID = "core"
	ModuleVision          ModuleID = "vision"
	ModuleAudio           ModuleID = "audio"
	ModuleBridgeAudio     ModuleID = "bridge.audio"
	ModuleAdapterASR      ModuleID = "adapter.asr"
	ModuleEmbedText       ModuleID = "embed.text"
	ModuleEmbedImage      ModuleID = "embed.image"
	ModuleReverseConcept  ModuleID = "reverse.concept"
	ModuleToolSpleeter    ModuleID = "tool.spleeter"
)

// ModuleKind 模块类别。
type ModuleKind string

const (
	ModuleKindBackbone   ModuleKind = "backbone"
	ModuleKindPerception ModuleKind = "perception"
	ModuleKindBridge     ModuleKind = "bridge"
	ModuleKindAdapter    ModuleKind = "adapter"
	ModuleKindEmbed      ModuleKind = "embed"
	ModuleKindReverse    ModuleKind = "reverse"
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

// StandardModules PR11 标准模块目录（顺序即 GGUF 与打包清单顺序）。
var StandardModules = []ModuleSpec{
	{ID: ModuleCore, Kind: ModuleKindBackbone, Contract: "llm.qwen35", Required: true,
		Description: "冻结 Qwen3.5 0.8B 文本主干（Q4_K_S 基座权重）"},
	{ID: ModuleVision, Kind: ModuleKindPerception, Contract: "clip.vision", Required: true,
		Description: "冻结 Qwen3.5-VL 视觉 mmproj 投影"},
	{ID: ModuleAudio, Kind: ModuleKindPerception, Contract: "clip.audio", Required: true,
		Description: "ASR-opt v2 音频塔（Qwen3-ASR 0.6B 末两层 + 卷积尾）"},
	{ID: ModuleBridgeAudio, Kind: ModuleKindBridge, Contract: "audio_adapter.linear", Required: true,
		Description: "ASR-opt v2 音频到文本主干的桥接层"},
	{ID: ModuleAdapterASR, Kind: ModuleKindAdapter, Role: "asr", Contract: "lora.qwen35", Required: true,
		Description: "ASR-opt v2 语音转写适配器（rank 32，layers 16–23）"},
	{ID: ModuleEmbedText, Kind: ModuleKindEmbed, Role: "text", Contract: "embed.residual", Required: true,
		Description: "PR10 文本残差投影器（文本 mean-pool 特征 → 统一 1024 维 L2 语义空间）"},
	{ID: ModuleEmbedImage, Kind: ModuleKindEmbed, Role: "image", Contract: "embed.residual", Required: true,
		Description: "PR10 图像残差对齐器（视觉 token mean-pool 特征 → 统一 1024 维 L2 语义空间）"},
	{ID: ModuleReverseConcept, Kind: ModuleKindReverse, Role: "concept", Contract: "reverse.concept", Required: true,
		Description: "PR10 逐向量反向概念模块（模态概念头 + 486 概念词典 + 同模态语义记忆库）"},
	{ID: ModuleToolSpleeter, Kind: ModuleKindTool, Contract: "spleeter.v1", Required: true,
		Description: "独立人声分离工具（2 stems Spleeter，16 kHz 单声道人声）"},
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

// capabilitySpecs PR11 四项核心能力目录。
var capabilitySpecs = map[Capability]CapabilitySpec{
	CapASR: {
		Capability:  CapASR,
		Title:       "语音转写",
		Modules:     []ModuleID{ModuleCore, ModuleAudio, ModuleBridgeAudio, ModuleAdapterASR},
		LoRAKey:     "asr",
		RequireLoRA: true,
		Reason:      "audio 音频塔经 bridge.audio 桥接映射为 token，挂 adapter.asr（ASR-opt v2）",
		Layer:       "model",
	},
	CapEmbed: {
		Capability: CapEmbed,
		Title:      "图文语义嵌入",
		Modules:    []ModuleID{ModuleCore, ModuleVision, ModuleEmbedText, ModuleEmbedImage},
		Reason:     "文本：core mean-pool → embed.text；图片/多帧：vision token mean-pool → embed.image；两者共享 1024 维 L2 语义空间，逐输入输出向量数组；向量字段自动清洗忽略",
		Layer:      "model",
	},
	CapReverse: {
		Capability: CapReverse,
		Title:      "逐向量反向语义理解",
		Modules:    []ModuleID{ModuleCore, ModuleEmbedText, ModuleEmbedImage, ModuleReverseConcept},
		Reason:     "对每个输入向量独立运行 reverse.concept 概念头与同模态 top1 记忆检索，再由 core 按固定提示词逐条语言化为自然语言“印象”；不对多个向量做均值融合",
		Layer:      "model",
	},
	CapSpleeter: {
		Capability: CapSpleeter,
		Title:      "人声分离",
		Modules:    []ModuleID{ModuleToolSpleeter},
		Reason:     "人声分离由 tool.spleeter 模块独立执行",
		Layer:      "model",
	},
}

// CapabilitySpecOf 返回能力定义。
func CapabilitySpecOf(capability Capability) (CapabilitySpec, bool) {
	spec, ok := capabilitySpecs[capability]
	return spec, ok
}

// Capabilities 返回 PR11 能力清单（稳定顺序）。
func Capabilities() []Capability {
	return []Capability{CapASR, CapEmbed, CapReverse, CapSpleeter}
}

// moduleStrings 把模块 ID 列表转成响应里的字符串列表。
func moduleStrings(ids []ModuleID) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, string(id))
	}
	return out
}
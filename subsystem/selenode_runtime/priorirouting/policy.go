package priorirouting

import (
	"encoding/json"
	"strings"
)

// Config 工具模型服务配置。
// Config 工具服务配置。拆分工具槽（embeddinggemma-2 + ASR + spleeter）时，
// ASRModel/SpleeterModel 指向各自用途键，禁止 LoRA 且反向印象走确定性模板。
type Config struct {
	// Model 嵌入/反向理解模型在 models.yaml 中的用途键（默认 default_tool）。
	Model string
	// ASRModel 语音转写用途键；空时回落到 Model（旧版统一工具模型）。
	ASRModel string
	// SpleeterModel 人声分离用途键；空时回落到 Model。
	SpleeterModel string
	// Loras 能力角色（仅 asr）→ 已注册的 LoRA ID；拆分槽为空。
	Loras map[string]string
	// NoLoRA 拆分槽没有 LoRA，ASR 不要求 adapter 元数据。
	NoLoRA bool
	// DisableChat 模型不是生成主干（如 EmbeddingGemma 2）：反向印象用概念+记忆模板。
	DisableChat bool
	// TextEmbedStyle 文本嵌入预处理风格："gemma" 时按 Purpose 拼装 EmbeddingGemma 2 指令。
	TextEmbedStyle string
}

// LoRARoles PR11 标准适配器角色（与 GGUF 模块 adapter.<role> 一一对应）。
// PR11 仅保留 ASR 的 adapter.asr；abstract / route / reverse soft-token 适配器已移除。
var LoRARoles = []string{"asr"}

func (c Config) normalized() Config {
	if strings.TrimSpace(c.Model) == "" {
		c.Model = "default_tool"
	}
	if strings.TrimSpace(c.ASRModel) == "" {
		c.ASRModel = c.Model
	}
	if strings.TrimSpace(c.SpleeterModel) == "" {
		c.SpleeterModel = c.Model
	}
	if c.Loras == nil {
		c.Loras = map[string]string{}
	}
	return c
}

// validateBackend 工具模型只允许 CPU 推理。
func validateBackend(options Options, stage string) error {
	backend := strings.ToLower(strings.TrimSpace(options.Backend))
	if backend != "" && backend != "cpu" {
		return NewProtocolError(ErrorCodeCPUOnly, stage, ErrCPUOnly, nil,
			map[string]any{"backend": options.Backend}, "Lunar-QuadCore 工具模型只允许 CPU 推理，拒绝 backend=%q", options.Backend)
	}
	return nil
}

// Plan 根据显式能力定义与调用选项计算执行计划；不存在任何自动路由分支。
func (s *Service) Plan(req InvokeRequest) (RoutePlan, error) {
	requested := RequestType(strings.TrimSpace(string(req.Type)))
	capability, ok := requested.Capability()
	if !ok {
		return RoutePlan{}, InvalidRequest("type", "缺少或非法 type（可选值：%s）", AllowedTypeList())
	}
	return s.planCapability(req, capability)
}

// planCapability 计算显式能力的模块组合、适配器与引擎预处理。
func (s *Service) planCapability(req InvokeRequest, capability Capability) (RoutePlan, error) {
	spec, ok := capabilitySpecs[capability]
	if !ok {
		return RoutePlan{}, NewProtocolError(ErrorCodeUnsupportedType, "type", ErrUnsupportedType, nil,
			map[string]any{"type": string(capability), "allowed": ValidTypes()},
			"不支持的 type %q；可选值严格限定为 %s", capability, AllowedTypeList())
	}
	if err := validateBackend(req.Options, "plan"); err != nil {
		return RoutePlan{}, err
	}
	modules := append([]ModuleID(nil), spec.Modules...)
	preprocess := append([]string(nil), spec.Preprocess...)
	reason := spec.Reason

	switch capability {
	case CapEmbed:
		hasText := embedHasText(req)
		hasImage := embedHasImage(req)
		modality := strings.ToLower(strings.TrimSpace(embedParamsOf(req).Modality))
		if modality == "" || modality == "auto" {
			switch {
			case hasText && hasImage:
				modules = []ModuleID{ModuleCore, ModuleVision, ModuleEmbedText, ModuleEmbedImage}
				reason = "文本+图片混合嵌入：文本走 core+embed.text，图片/多帧走 core+vision+embed.image；向量输入自动清洗忽略；按输入顺序输出向量数组"
			case hasImage:
				modules = []ModuleID{ModuleCore, ModuleVision, ModuleEmbedImage}
				reason = "图片/多帧嵌入：vision 输出视觉 token 特征 mean-pool → embed.image 残差对齐到 1024 维 L2 语义空间；向量输入自动清洗忽略"
			default:
				modules = []ModuleID{ModuleCore, ModuleEmbedText}
				reason = "文本嵌入：core 主干 hidden mean-pool → embed.text 残差投影到 1024 维 L2 语义空间；向量输入自动清洗忽略"
			}
		} else if modality == "text" {
			modules = []ModuleID{ModuleCore, ModuleEmbedText}
			reason = "文本嵌入（params.modality=text）：core + embed.text"
		} else if modality == "image" {
			modules = []ModuleID{ModuleCore, ModuleVision, ModuleEmbedImage}
			reason = "图片/多帧嵌入（params.modality=image）：core + vision + embed.image"
		} else {
			return RoutePlan{}, InvalidRequest("params.modality", "embed.modality 仅支持 auto/text/image，实得 %q", modality)
		}
	case CapReverse:
		modality := strings.ToLower(strings.TrimSpace(reverseParamsOf(req).Modality))
		if modality == "" {
			modality = "auto"
		}
		if modality != "auto" && modality != "text" && modality != "image" {
			return RoutePlan{}, InvalidRequest("params.modality", "reverse.modality 仅支持 auto/text/image，实得 %q", modality)
		}
		reason = "逐向量反向理解（modality=" + modality + "）：对每个输入向量独立运行 reverse.concept 概念头 + 同模态 top1 语义记忆检索，再由 core 按固定提示词逐条语言化；向量之间不融合"
	}

	plan := RoutePlan{
		Model:      s.cfg.Model,
		Tier:       "explicit",
		Modules:    moduleStrings(modules),
		Backend:    "cpu",
		Preprocess: preprocess,
		Reason:     reason,
	}
	// 工具槽拆分后，不同能力由槽位内不同模型承接。
	switch capability {
	case CapASR:
		plan.Model = s.cfg.ASRModel
	case CapSpleeter:
		plan.Model = s.cfg.SpleeterModel
	}

	choice := strings.TrimSpace(req.Options.LoRA)
	lower := strings.ToLower(choice)
	if spec.LoRAKey == "" {
		if lower != "" && lower != "auto" && lower != "none" {
			return RoutePlan{}, NewProtocolError(ErrorCodeLoRANotAvailable, "plan.lora", ErrLoRANotAvailable, nil,
				map[string]any{"type": string(capability), "lora": choice},
				"能力 %s 不挂载适配器，拒绝跨模块指定 options.lora=%q", capability, choice)
		}
		return plan, nil
	}

	if s.cfg.NoLoRA {
		if lower != "" && lower != "auto" && lower != "none" {
			return RoutePlan{}, NewProtocolError(ErrorCodeLoRANotAvailable, "plan.lora", ErrLoRANotAvailable, nil,
				map[string]any{"type": string(capability), "lora": choice},
				"当前工具槽使用独立 ASR 模型，不提供 LoRA %q", choice)
		}
		return plan, nil
	}
	configuredID := strings.TrimSpace(s.cfg.Loras[spec.LoRAKey])
	switch lower {
	case "", "auto":
		if configuredID == "" {
			if spec.RequireLoRA {
				return RoutePlan{}, NewProtocolError(ErrorCodeLoRANotAvailable, "plan.lora", ErrLoRANotAvailable, nil,
					map[string]any{"type": string(capability), "role": spec.LoRAKey},
					"能力 %s 需要 %s 专项适配器，但未配置", capability, spec.LoRAKey)
			}
		} else {
			plan.LoRA = configuredID
		}
	case "none":
		if spec.RequireLoRA {
			return RoutePlan{}, NewProtocolError(ErrorCodeLoRANotAvailable, "plan.lora", ErrLoRANotAvailable, nil,
				map[string]any{"type": string(capability), "role": spec.LoRAKey},
				"能力 %s 必须使用 %s 专项适配器，不允许 options.lora=none", capability, spec.LoRAKey)
		}
		plan.LoRA = ""
		plan.Reason = "调用方显式关闭适配器，使用基座主干"
	default:
		if configuredID == "" || (choice != spec.LoRAKey && choice != configuredID) {
			return RoutePlan{}, NewProtocolError(ErrorCodeLoRANotAvailable, "plan.lora", ErrLoRANotAvailable, nil,
				map[string]any{"type": string(capability), "lora": choice, "expected_role": spec.LoRAKey},
				"能力 %s 只能使用 %s 角色适配器，拒绝 options.lora=%q", capability, spec.LoRAKey, choice)
		}
		plan.LoRA = configuredID
		plan.Reason = "调用方显式确认本能力适配器"
	}
	return plan, nil
}

func embedParamsOf(req InvokeRequest) EmbedParams {
	var p EmbedParams
	if len(req.Params) > 0 {
		_ = json.Unmarshal(req.Params, &p)
	}
	return p
}

func reverseParamsOf(req InvokeRequest) ReverseParams {
	var p ReverseParams
	if len(req.Params) > 0 {
		_ = json.Unmarshal(req.Params, &p)
	}
	return p
}

func inputHasText(req InvokeRequest) bool {
	if strings.TrimSpace(req.Input.Text) != "" {
		return true
	}
	for _, t := range req.Input.Texts {
		if strings.TrimSpace(t) != "" {
			return true
		}
	}
	return false
}

func inputHasImage(req InvokeRequest) bool {
	if strings.TrimSpace(req.Input.ImageBase64) != "" {
		return true
	}
	for _, im := range req.Input.Images {
		if strings.TrimSpace(im) != "" {
			return true
		}
	}
	return false
}

func embedHasText(req InvokeRequest) bool { return inputHasText(req) }

func embedHasImage(req InvokeRequest) bool { return inputHasImage(req) }
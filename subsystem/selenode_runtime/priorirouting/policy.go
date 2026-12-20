package priorirouting

import (
	"encoding/json"
	"strings"
)

// Config 先验路由服务配置。
type Config struct {
	// Model 工具模型在 models.yaml 中的用途键（默认 priori_routing）。
	Model string
	// Loras 能力角色（asr / abstract / route）→ 已注册的 LoRA ID。
	Loras map[string]string
}

// LoRARoles PR08v2 重置版标准适配器角色（与 GGUF 模块 adapter.<role> 一一对应）。
var LoRARoles = []string{"asr", "abstract", "route"}

func (c Config) normalized() Config {
	if strings.TrimSpace(c.Model) == "" {
		c.Model = "priori_routing"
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
			map[string]any{"backend": options.Backend}, "先验路由工具只允许 CPU 推理，拒绝 backend=%q", options.Backend)
	}
	return nil
}

// Plan 根据显式能力定义与调用选项计算路由；type=auto 须先经 resolveRequestType 解析。
func (s *Service) Plan(req InvokeRequest) (RoutePlan, error) {
	requested := RequestType(strings.TrimSpace(string(req.Type)))
	if requested == TypeAuto {
		return RoutePlan{}, InvalidRequest("plan", "type=auto 不能直接规划，必须先完成三级路由解析")
	}
	capability, ok := requested.Capability()
	if !ok {
		return RoutePlan{}, InvalidRequest("type", "缺少或非法 type（可选值：%s）", AllowedTypeList())
	}
	return s.planCapability(req, capability)
}

// planCapability 计算显式能力的模块组合、适配器、n-gram 门禁与引擎预处理。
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
	// embed 按输入模态收敛模块组合：文本只挂 core，图片才挂 vision 与预处理契约。
	if capability == CapEmbed {
		if embedUsesImage(req) {
			modules = []ModuleID{ModuleCore, ModuleVision}
			preprocess = []string{PreprocessImageMaxEdgeTag}
			reason = "图片嵌入：core + vision 输出与文本同一空间向量；引擎层先按 768 边长上限预处理图片，不启用 n-gram"
		} else {
			modules = []ModuleID{ModuleCore}
			preprocess = nil
			reason = "文本嵌入：core 主干 hidden mean pooling；不挂适配器、不启用 n-gram"
		}
	}
	if capability == CapReverse {
		hasImage := strings.TrimSpace(req.Input.ImageBase64) != ""
		hasEmbeddings := len(req.Input.Embedding) > 0 || len(req.Input.Embeddings) > 0
		imageModality := reverseUsesImage(req)
		if hasImage || (!hasEmbeddings && imageModality) {
			modules = []ModuleID{ModuleCore, ModuleVision, ModuleAdapterAbstract, ModuleAdapterReverse}
			preprocess = []string{PreprocessImageMaxEdgeTag}
			reason = "图片反向理解：vision 输出图片嵌入 → adapter.reverse 跨模态对齐并投影为 soft token 前缀 → core + adapter.abstract 生成全局印象；不启用 n-gram"
		} else {
			modules = []ModuleID{ModuleCore, ModuleAdapterAbstract, ModuleAdapterReverse}
			preprocess = nil
			reason = "文本/向量反向理解：adapter.reverse 将窗口嵌入投影为 soft token 前缀 → core + adapter.abstract 生成粗粒度全局印象；不启用 n-gram"
		}
	}
	plan := RoutePlan{
		Model:      s.cfg.Model,
		Tier:       "explicit",
		Confidence: 1,
		Modules:    moduleStrings(modules),
		Ngram:      spec.Ngram == NgramAllowed && spec.DefaultNgram,
		Backend:    "cpu",
		Preprocess: preprocess,
		Reason:     reason,
	}
	if req.Options.Ngram != nil {
		if *req.Options.Ngram && spec.Ngram != NgramAllowed {
			return RoutePlan{}, NewProtocolError(ErrorCodeNgramNotApplicable, "plan.ngram", ErrNgramNotApplicable, nil,
				map[string]any{"type": string(capability), "ngram_allowed_for": []string{string(CapAbstract), "auto.route_module"}},
				"n-gram 先验机制不适用于能力 %s（仅 abstract 与 auto 的 route 判定允许）", capability)
		}
		plan.Ngram = *req.Options.Ngram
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

// reverseUsesImage 从输入字段或 params.modality 判断 reverse 是否按图片模态处理。
func reverseUsesImage(req InvokeRequest) bool {
	if strings.TrimSpace(req.Input.ImageBase64) != "" {
		return true
	}
	if len(req.Params) > 0 {
		var p struct {
			Modality string `json:"modality"`
		}
		if json.Unmarshal(req.Params, &p) == nil && strings.EqualFold(strings.TrimSpace(p.Modality), "image") {
			return true
		}
	}
	return false
}

// embedUsesImage 从输入字段或 params.modality 判断 embed 是否走视觉路径。
func embedUsesImage(req InvokeRequest) bool {
	if strings.TrimSpace(req.Input.ImageBase64) != "" {
		return true
	}
	if len(req.Params) > 0 {
		var p struct {
			Modality string `json:"modality"`
		}
		if json.Unmarshal(req.Params, &p) == nil && strings.EqualFold(strings.TrimSpace(p.Modality), "image") {
			return true
		}
	}
	return false
}

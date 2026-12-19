package priorirouting

import (
	"encoding/json"
	"fmt"
	"strings"
)

// capabilityPolicy 一类任务的静态路由策略。
type capabilityPolicy struct {
	// Weight 使用的权重集合："tool"（工具模型基座）或 "spleeter"（内置人声提取）。
	Weight string
	// Adapter 需要挂载的投影/子能力："text" / "vision" / "audio" / "spleeter"。
	Adapter string
	// LoRAKey 该能力需要的专项 LoRA 别名（router / tool / search）；
	// 为空表示直接走基座权重，路由层不启用 LoRA。
	LoRAKey string
	// RequireLoRA 为 true 时，缺少对应 LoRA 必须报错而不是回落基座。
	RequireLoRA bool
	// Engram 该能力默认是否启用 Engram 检索增强。
	Engram bool
	Reason string
}

var capabilityPolicies = map[Capability]capabilityPolicy{
	CapVocalSeparate: {
		Weight:  "spleeter",
		Adapter: "spleeter",
		Reason:  "人声提取由工具模型句柄内的 selenode_spleeter 子能力执行，不挂 LoRA",
	},
	CapTextEmbed: {
		Weight:  "tool",
		Adapter: "text",
		Reason:  "文本嵌入复用文本主干 hidden 做 mean pooling，不挂 LoRA",
	},
	CapVisionEmbed: {
		Weight:  "tool",
		Adapter: "vision",
		Reason:  "视觉投影直接进入同一文本主干输出向量，不挂 LoRA",
	},
	CapASRTranscribe: {
		Weight:  "tool",
		Adapter: "audio",
		LoRAKey: "asr",
		Engram:  false,
		Reason:  "ASR mmproj 尾部经单层线性桥接直接映射为 Qwen3.5 token，按需挂载 asr LoRA；声学转写不启用文本 n-gram Engram",
	},
	CapVisionChat: {
		Weight:  "tool",
		Adapter: "vision",
		Reason:  "图片内容转写与图片指令复用视觉投影与文本主干，不挂 LoRA",
	},
	CapEngramChat: {
		Weight:  "tool",
		Adapter: "text",
		LoRAKey: "tool",
		Engram:  true,
		Reason:  "轻量生成启用 Engram 检索增强，并按需挂载工具专项 LoRA",
	},
	CapSearchRoute: {
		Weight:  "tool",
		Adapter: "text",
		LoRAKey: "router",
		Reason:  "搜索路由判定在规则低置信度时使用 router LoRA 复核",
	},
	CapSearchDigest: {
		Weight:  "tool",
		Adapter: "text",
		LoRAKey: "search",
		Reason:  "生成式摘要按需挂载 search LoRA；提取式摘要只使用嵌入向量",
	},
	CapWatchImpression: {
		Weight:  "tool",
		Adapter: "text",
		LoRAKey: "tool",
		Engram:  true,
		Reason:  "视频印象使用工具模型文本主干与 tool LoRA，启用 Engram 增强",
	},
	CapWatchSelect: {
		Weight:  "tool",
		Adapter: "text",
		Reason:  "观影选片使用工具模型基座权重输出结构化 JSON，不挂 tool LoRA，不启用 Engram",
	},
	CapWatchKeywords: {
		Weight:  "tool",
		Adapter: "text",
		LoRAKey: "tool",
		Reason:  "观影关键词使用工具模型生成短文本，不启用 Engram",
	},
}

// Config 先验路由服务配置。
type Config struct {
	// Model 工具模型在 models.yaml 中的用途键（默认 priori_routing，即工具模型
	// 占用原嵌入模型 CPU 槽位后的角色名）。
	Model string
	// Loras 能力别名（router/tool/search）→ 已注册到工具模型的 LoRA ID。
	Loras map[string]string
}

func (c Config) normalized() Config {
	if strings.TrimSpace(c.Model) == "" {
		c.Model = "priori_routing"
	}
	if c.Loras == nil {
		c.Loras = map[string]string{}
	}
	return c
}

// registeredLoRAIDs 返回可被 options.lora 显式指定的集合（别名与 ID 都接受）。
func (c Config) resolveExplicitLoRA(name string) (string, bool) {
	if id, ok := c.Loras[name]; ok && id != "" {
		return id, true
	}
	for _, id := range c.Loras {
		if id == name && id != "" {
			return id, true
		}
	}
	return "", false
}

// Plan 根据任务类型与调用选项计算路由；任何非 CPU 后端请求都会被拒绝。
func (s *Service) Plan(req InvokeRequest) (RoutePlan, error) {
	if !req.Task.Valid() {
		return RoutePlan{}, fmt.Errorf("%w: %q", ErrUnsupportedTask, req.Task)
	}
	backend := strings.ToLower(strings.TrimSpace(req.Options.Backend))
	if backend != "" && backend != "cpu" {
		return RoutePlan{}, fmt.Errorf("%w: backend=%q", ErrCPUOnly, req.Options.Backend)
	}
	policy := capabilityPolicies[req.Task]
	plan := RoutePlan{
		Model:   s.cfg.Model,
		Weight:  policy.Weight,
		Adapter: policy.Adapter,
		Engram:  policy.Engram,
		Backend: "cpu",
		Reason:  policy.Reason,
	}
	if req.Options.Engram != nil {
		plan.Engram = *req.Options.Engram
	}

	// 提取式搜索摘要只走嵌入向量，不需要专项 LoRA；规划阶段就应反映实际路径。
	if req.Task == CapSearchDigest {
		var params SearchDigestParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return RoutePlan{}, fmt.Errorf("%w: params 解析失败: %v", ErrInvalidRequest, err)
			}
		}
		strategy, err := ResolveDigestStrategy(params.Strategy, params.Origin)
		if err != nil {
			return RoutePlan{}, err
		}
		if strategy == DigestExtractive {
			plan.LoRA = ""
			plan.Reason = "提取式摘要：仅用嵌入向量选句，不挂 LoRA、不调用生成"
			return plan, nil
		}
	}
	if plan.Weight == "spleeter" {
		return plan, nil
	}

	choice := strings.TrimSpace(req.Options.LoRA)
	switch strings.ToLower(choice) {
	case "", "auto":
		if policy.LoRAKey != "" {
			if id, ok := s.cfg.Loras[policy.LoRAKey]; ok && id != "" {
				plan.LoRA = id
			} else if policy.RequireLoRA {
				return RoutePlan{}, fmt.Errorf("%w: 需要 %s 专项 LoRA", ErrLoRANotAvailable, policy.LoRAKey)
			} else {
				plan.LoRA = ""
				plan.Reason += "（未配置专项 LoRA，回落基座）"
			}
		}
	case "none":
		if policy.RequireLoRA {
			return RoutePlan{}, fmt.Errorf("%w: 任务 %s 必须使用专项 LoRA", ErrLoRANotAvailable, req.Task)
		}
		plan.LoRA = ""
		plan.Reason = "调用方显式关闭 LoRA，使用基座权重"
	default:
		id, ok := s.cfg.resolveExplicitLoRA(choice)
		if !ok {
			return RoutePlan{}, fmt.Errorf("%w: %s", ErrLoRANotAvailable, choice)
		}
		plan.LoRA = id
		plan.Reason = "调用方显式指定 LoRA"
	}
	return plan, nil
}

// ResolveDigestStrategy 解析摘要策略：auto 时人格发起走提取式（速度优先），
// 交互式请求走生成式（质量优先）。
const (
	DigestAuto        = "auto"
	DigestExtractive  = "extractive"
	DigestAbstractive = "abstractive"
)

func ResolveDigestStrategy(strategy, origin string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(strategy))
	o := strings.ToLower(strings.TrimSpace(origin))
	switch s {
	case "", DigestAuto:
		if o == "persona" {
			return DigestExtractive, nil
		}
		return DigestAbstractive, nil
	case DigestExtractive, DigestAbstractive:
		return s, nil
	default:
		return "", fmt.Errorf("%w: 未知摘要策略 %q", ErrInvalidRequest, strategy)
	}
}

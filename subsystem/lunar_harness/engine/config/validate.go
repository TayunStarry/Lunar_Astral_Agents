package config

// validate.go 配置文件写回前的结构校验。
//
// 启动加载走的是「非法值告警并保留默认」的宽松口径；但写回磁盘必须严格：
// 拼错的键、越界的值、旧版嵌套结构一旦落盘，下次启动只会静默回退默认值，
// 等于把配置悄悄改坏。这里按当前 model.go / painter.go 的实际结构校验，
// 结构改动时两处必须同步。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// generalSectionFields general.yaml 各配置节允许出现的字段（与 ModelConfig 一致）。
var generalSectionFields = map[string]map[string]bool{
	"system": fieldSet(
		"developer", "allow_lan", "auto_https_proxy",
		"chat_vram_guard", "chat_vram_guard_mib", "chat_vram_guard_interval",
		"character_renderer",
		"loop_node_runes", "loop_segment_runes", "loop_similarity",
	),
	"agent": fieldSet(
		"image_input", "vision_max_side", "vision_cache_cap_mb", "append_settings",
	),
	"tts": fieldSet(
		"engine", "ref_text", "voice", "mix", "speed", "lang",
		"instruct", "seed", "disable_postproc", "idle_unload_minutes",
	),
	"web_search": fieldSet(
		"max_pages", "max_results", "summary_max_chars", "max_run_seconds",
		"cache_enabled", "cache_ttl_days", "text_total_chars",
		"scroll_settle_ms", "scroll_max_steps",
	),
	"document_reader": fieldSet(
		"swap_model", "scan_threshold", "scan_max_chunks", "scan_chunk_runes",
	),
}

// painterDiffusionKeys painter.yaml 顶层扩散参数键（与 isPainterDiffusionKey 同源）。
var painterDiffusionKeys = fieldSet(
	"allow_diffusion",
	"image_vram_guard", "image_vram_guard_mib",
	"sd_offload_to_cpu", "sd_te_on_cpu",
	"sd_vae_tiling", "sd_vae_tile_size", "sd_vae_tile_overlap",
	"sd_vae_backend", "sd_vae_conv_direct",
	"sd_max_vram", "sd_sampler", "sd_scheduler", "sd_flow_shift", "sd_diffusion_fa",
	"sd_steps", "sd_image_size",
	"pixel_budget_mp", "img2img_cfg",
)

// painterSchemeFields painter.yaml 方案对象允许出现的字段（与 ModelScheme 一致）。
var painterSchemeFields = fieldSet(
	"label", "diffusion_model", "variational_model", "prompt_analysis_model",
	"prompt_mmproj_model", "real_esrgan_model", "steps",
)

func fieldSet(names ...string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

// decodeObject 把 JSON 解析为对象字段表；非对象内容返回错误。
func decodeObject(raw []byte) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("内容为空")
	}
	if trimmed[0] != '{' {
		return nil, fmt.Errorf("不是 JSON 对象")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return nil, err
	}
	return fields, nil
}

// ValidateGeneral 校验 general.yaml 是否符合当前结构并检查取值边界。
func ValidateGeneral(raw []byte) error {
	fields, err := decodeObject(raw)
	if err != nil {
		return fmt.Errorf("general.yaml 不是合法 JSON 对象: %w", err)
	}
	for key := range fields {
		if _, ok := generalSectionFields[key]; !ok {
			return fmt.Errorf("general.yaml 含未知配置节 %q（允许：system / agent / tts / web_search / document_reader）", key)
		}
	}
	for section, allowed := range generalSectionFields {
		sectionRaw, ok := fields[section]
		if !ok {
			continue
		}
		sectionFields, err := decodeObject(sectionRaw)
		if err != nil {
			return fmt.Errorf("general.yaml 的 %s %w", section, err)
		}
		for field := range sectionFields {
			if !allowed[field] {
				return fmt.Errorf("general.yaml 的 %s 含未知字段 %q", section, field)
			}
		}
	}
	var cfg ModelConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return fmt.Errorf("general.yaml 字段类型不正确: %w", err)
	}
	return validateGeneralValues(&cfg)
}

// validateGeneralValues 检查枚举与数值边界；与 applyConfig 的接受范围保持一致。
func validateGeneralValues(cfg *ModelConfig) error {
	switch cfg.System.CharacterRenderer {
	case "", "atlas", "bedrock", "live2d", "gif":
	default:
		return fmt.Errorf("system.character_renderer 只能是 atlas / bedrock / live2d / gif，当前 %q", cfg.System.CharacterRenderer)
	}
	switch cfg.Agent.ImageInput {
	case "", "url", "base64":
	default:
		return fmt.Errorf("agent.image_input 只能是 url / base64，当前 %q", cfg.Agent.ImageInput)
	}
	switch cfg.TTS.Engine {
	case "", "Qwen", "Kokoro", "OmniVoice":
	default:
		return fmt.Errorf("tts.engine 只能是 Qwen / Kokoro / OmniVoice，当前 %q", cfg.TTS.Engine)
	}
	if cfg.TTS.Speed != nil && (*cfg.TTS.Speed < 0.5 || *cfg.TTS.Speed > 2.0) {
		return fmt.Errorf("tts.speed 必须在 0.5~2.0 之间，当前 %v", *cfg.TTS.Speed)
	}
	if cfg.TTS.IdleUnloadMinutes != nil && *cfg.TTS.IdleUnloadMinutes <= 0 {
		return fmt.Errorf("tts.idle_unload_minutes 必须大于 0，当前 %d", *cfg.TTS.IdleUnloadMinutes)
	}
	if cfg.System.ChatVRAMGuardMiB != nil && *cfg.System.ChatVRAMGuardMiB <= 0 {
		return fmt.Errorf("system.chat_vram_guard_mib 必须大于 0，当前 %d", *cfg.System.ChatVRAMGuardMiB)
	}
	if cfg.System.ChatVRAMGuardInterval != nil && *cfg.System.ChatVRAMGuardInterval <= 0 {
		return fmt.Errorf("system.chat_vram_guard_interval 必须大于 0，当前 %d", *cfg.System.ChatVRAMGuardInterval)
	}
	if cfg.System.LoopNodeRunes != nil && *cfg.System.LoopNodeRunes <= 0 {
		return fmt.Errorf("system.loop_node_runes 必须大于 0，当前 %d", *cfg.System.LoopNodeRunes)
	}
	if cfg.System.LoopSegmentRunes != nil && *cfg.System.LoopSegmentRunes <= 0 {
		return fmt.Errorf("system.loop_segment_runes 必须大于 0，当前 %d", *cfg.System.LoopSegmentRunes)
	}
	if cfg.System.LoopSimilarity != nil && (*cfg.System.LoopSimilarity <= 0 || *cfg.System.LoopSimilarity >= 1) {
		return fmt.Errorf("system.loop_similarity 必须在 (0,1) 之间，当前 %v", *cfg.System.LoopSimilarity)
	}
	if cfg.Agent.VisionMaxSide < 0 || cfg.Agent.VisionCacheCapMB < 0 {
		return fmt.Errorf("agent.vision_max_side / vision_cache_cap_mb 不能为负数")
	}
	for name, value := range map[string]int{
		"web_search.max_pages":           cfg.WebSearch.MaxPages,
		"web_search.max_results":         cfg.WebSearch.MaxResults,
		"web_search.summary_max_chars":   cfg.WebSearch.SummaryMaxChars,
		"web_search.max_run_seconds":     cfg.WebSearch.MaxRunSeconds,
		"web_search.cache_ttl_days":      cfg.WebSearch.CacheTTLDays,
		"web_search.text_total_chars":    cfg.WebSearch.TextTotalChars,
		"web_search.scroll_settle_ms":    cfg.WebSearch.ScrollSettleMS,
		"web_search.scroll_max_steps":    cfg.WebSearch.ScrollMaxSteps,
		"document_reader.scan_threshold": cfg.DocumentReader.ScanThreshold,
		"document_reader.scan_chunks":    cfg.DocumentReader.ScanMaxChunks,
		"document_reader.chunk_runes":    cfg.DocumentReader.ScanChunkRunes,
	} {
		if value < 0 {
			return fmt.Errorf("%s 不能为负数，当前 %d", name, value)
		}
	}
	if cfg.DocumentReader.ScanThreshold > 0 && cfg.DocumentReader.ScanThreshold < 10000 {
		return fmt.Errorf("document_reader.scan_threshold 不能小于 10000，当前 %d", cfg.DocumentReader.ScanThreshold)
	}
	if cfg.DocumentReader.ScanMaxChunks > 200 {
		return fmt.Errorf("document_reader.scan_max_chunks 不能大于 200，当前 %d", cfg.DocumentReader.ScanMaxChunks)
	}
	if cfg.DocumentReader.ScanChunkRunes > 16000 {
		return fmt.Errorf("document_reader.scan_chunk_runes 不能大于 16000，当前 %d", cfg.DocumentReader.ScanChunkRunes)
	}
	for i, entry := range cfg.TTS.Mix {
		if entry.Weight < 0 {
			return fmt.Errorf("tts.mix[%d].weight 不能为负数，当前 %v", i, entry.Weight)
		}
	}
	return nil
}

// ValidatePainter 校验 painter.yaml 是否符合当前扁平结构并检查取值边界。
func ValidatePainter(raw []byte) error {
	fields, err := decodeObject(raw)
	if err != nil {
		return fmt.Errorf("painter.yaml 不是合法 JSON 对象: %w", err)
	}
	schemeNames := make([]string, 0, len(fields))
	for key, value := range fields {
		switch {
		case key == "default_scheme":
			var name string
			if err := json.Unmarshal(value, &name); err != nil {
				return fmt.Errorf("painter.yaml default_scheme 必须是字符串: %w", err)
			}
		case painterDiffusionKeys[key]:
			continue
		case isLegacyPainterSection(key):
			return fmt.Errorf("painter.yaml 不允许旧版嵌套节 %q，请使用扁平格式（方案名直接作为顶层键）", key)
		default:
			schemeFields, err := decodeObject(value)
			if err != nil {
				return fmt.Errorf("painter.yaml 的 %q 既不是扩散参数也不是方案对象", key)
			}
			for field := range schemeFields {
				if !painterSchemeFields[field] {
					return fmt.Errorf("painter.yaml 方案 %q 含未知字段 %q", key, field)
				}
			}
			var scheme ModelScheme
			if err := json.Unmarshal(value, &scheme); err != nil {
				return fmt.Errorf("painter.yaml 方案 %q 字段类型不正确: %w", key, err)
			}
			for field, v := range map[string]string{
				"diffusion_model":       scheme.DiffusionModel,
				"variational_model":     scheme.VariationalModel,
				"prompt_analysis_model": scheme.PromptAnalysisModel,
			} {
				if strings.TrimSpace(v) == "" {
					return fmt.Errorf("painter.yaml 方案 %q 缺少 %s", key, field)
				}
			}
			if scheme.Steps < 0 {
				return fmt.Errorf("painter.yaml 方案 %q 的 steps 不能为负数", key)
			}
			schemeNames = append(schemeNames, key)
		}
	}
	var cfg PainterConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return fmt.Errorf("painter.yaml 字段类型不正确: %w", err)
	}
	if cfg.DefaultScheme != "" && len(cfg.Schemes) > 0 {
		want := normalizeSchemeName(cfg.DefaultScheme)
		found := false
		for name := range cfg.Schemes {
			if normalizeSchemeName(name) == want {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("painter.yaml default_scheme=%q 不是已定义的方案（可选：%s）", cfg.DefaultScheme, strings.Join(schemeNames, "、"))
		}
	}
	d := cfg.Diffusion
	if d.ImageVRAMGuardMiB != nil && *d.ImageVRAMGuardMiB <= 0 {
		return fmt.Errorf("painter.yaml image_vram_guard_mib 必须大于 0")
	}
	if d.SDVaeTileOverlap != nil && (*d.SDVaeTileOverlap < 0 || *d.SDVaeTileOverlap >= 1) {
		return fmt.Errorf("painter.yaml sd_vae_tile_overlap 必须在 [0,1) 之间，当前 %v", *d.SDVaeTileOverlap)
	}
	if d.SDFlowShift != nil && *d.SDFlowShift < 0 {
		return fmt.Errorf("painter.yaml sd_flow_shift 不能为负数")
	}
	if d.SDSteps != nil && *d.SDSteps <= 0 {
		return fmt.Errorf("painter.yaml sd_steps 必须大于 0")
	}
	if d.SDImageSize != nil && *d.SDImageSize <= 0 {
		return fmt.Errorf("painter.yaml sd_image_size 必须大于 0")
	}
	if d.PixelBudgetMP != nil && *d.PixelBudgetMP <= 0 {
		return fmt.Errorf("painter.yaml pixel_budget_mp 必须大于 0")
	}
	if err := checkEnum("painter.yaml sd_offload_to_cpu", d.SDOffloadToCPU, "auto", "always", "off"); err != nil {
		return err
	}
	if err := checkEnum("painter.yaml sd_vae_tiling", d.SDVaeTiling, "off", "always", "auto"); err != nil {
		return err
	}
	if err := checkEnum("painter.yaml sd_vae_backend", d.SDVaeBackend, "auto", "gpu", "cpu"); err != nil {
		return err
	}
	return nil
}

// checkEnum 校验可选字符串枚举：未配置或空串视为沿用默认值。
func checkEnum(name string, value *string, allowed ...string) error {
	if value == nil || *value == "" {
		return nil
	}
	for _, item := range allowed {
		if *value == item {
			return nil
		}
	}
	return fmt.Errorf("%s 只能取 %s，当前 %q", name, strings.Join(allowed, " / "), *value)
}

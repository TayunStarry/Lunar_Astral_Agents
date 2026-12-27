package config

// validate.go 配置文件写回前的结构校验。
//
// 启动加载走的是「非法值告警并保留默认」的宽松口径；但写回磁盘必须严格：
// 拼错的键、越界的值一旦落盘，下次启动只会静默回退默认值，
// 等于把配置悄悄改坏。这里按当前 ModelConfig 的实际结构校验，结构改动时两处必须同步。

import (
	"bytes"
	"encoding/json"
	"fmt"
)

func fieldSet(names ...string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

// generalSectionFields general.yaml 各配置节允许出现的字段（与 ModelConfig 一致）。
var generalSectionFields = map[string]map[string]bool{
	"system": fieldSet(
		"developer", "allow_lan", "auto_https_proxy", "pure_server_mode",
		"loop_node_runes", "loop_segment_runes", "loop_similarity",
	),
	"agent": fieldSet(
		"append_settings", "disable_thinking",
	),
	"web_search": fieldSet(
		"max_pages", "max_results", "max_run_seconds",
		"cache_enabled", "cache_ttl_days", "text_total_chars",
		"scroll_settle_ms", "scroll_max_steps",
	),
	"document_reader": fieldSet(
		"section_threshold",
	),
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
			return fmt.Errorf("general.yaml 含未知配置节 %q（允许：system / agent / web_search / document_reader；语音合成配置在 models.yaml）", key)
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
	if cfg.System.LoopNodeRunes != nil && *cfg.System.LoopNodeRunes <= 0 {
		return fmt.Errorf("system.loop_node_runes 必须大于 0，当前 %d", *cfg.System.LoopNodeRunes)
	}
	if cfg.System.LoopSegmentRunes != nil && *cfg.System.LoopSegmentRunes <= 0 {
		return fmt.Errorf("system.loop_segment_runes 必须大于 0，当前 %d", *cfg.System.LoopSegmentRunes)
	}
	if cfg.System.LoopSimilarity != nil && (*cfg.System.LoopSimilarity <= 0 || *cfg.System.LoopSimilarity >= 1) {
		return fmt.Errorf("system.loop_similarity 必须在 (0,1) 之间，当前 %v", *cfg.System.LoopSimilarity)
	}
	for name, value := range map[string]int{
		"web_search.max_pages":              cfg.WebSearch.MaxPages,
		"web_search.max_results":            cfg.WebSearch.MaxResults,
		"web_search.max_run_seconds":        cfg.WebSearch.MaxRunSeconds,
		"web_search.cache_ttl_days":         cfg.WebSearch.CacheTTLDays,
		"web_search.text_total_chars":       cfg.WebSearch.TextTotalChars,
		"web_search.scroll_settle_ms":       cfg.WebSearch.ScrollSettleMS,
		"web_search.scroll_max_steps":       cfg.WebSearch.ScrollMaxSteps,
		"document_reader.section_threshold": cfg.DocumentReader.SectionThreshold,
	} {
		if value < 0 {
			return fmt.Errorf("%s 不能为负数，当前 %d", name, value)
		}
	}
	// 与 WebCrawler 运行期夹取范围保持一致，避免配置看似写入、运行时被静默改值。
	if v := cfg.WebSearch.MaxPages; v != 0 && (v < 1 || v > 10) {
		return fmt.Errorf("web_search.max_pages 必须在 1~10 之间，当前 %d", v)
	}
	if v := cfg.WebSearch.TextTotalChars; v != 0 && (v < 6000 || v > 48000) {
		return fmt.Errorf("web_search.text_total_chars 必须在 6000~48000 之间，当前 %d", v)
	}
	if v := cfg.WebSearch.ScrollSettleMS; v != 0 && (v < 100 || v > 2000) {
		return fmt.Errorf("web_search.scroll_settle_ms 必须在 100~2000 之间，当前 %d", v)
	}
	if v := cfg.WebSearch.ScrollMaxSteps; v != 0 && (v < 5 || v > 120) {
		return fmt.Errorf("web_search.scroll_max_steps 必须在 5~120 之间，当前 %d", v)
	}
	if cfg.DocumentReader.SectionThreshold > 0 && cfg.DocumentReader.SectionThreshold < 10000 {
		return fmt.Errorf("document_reader.section_threshold 不能小于 10000，当前 %d", cfg.DocumentReader.SectionThreshold)
	}
	return nil
}

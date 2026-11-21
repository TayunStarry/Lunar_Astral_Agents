package llm

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"YaraFlow/internal/logger"
)

// ── 本地模型自动发现与注册 ──
//
// 启动时递归扫描整个模型目录（默认 YaraFlow/models），把所有可被 llama-server 加载的
// .gguf 注册进模型池。注册只负责"可用"，不自动塞进任何任务池，避免把云端模型池冲掉。

// ScanLocalModels 递归扫描并同步本地模型注册。
// 返回新增、移除的模型名；配置有变化时才写盘。
func ScanLocalModels(modelDir string) (added, removed []string, err error) {
	if strings.TrimSpace(modelDir) == "" {
		modelDir = LocalServerConfig().ModelsDir
	}
	root := absPath(modelDir)
	if _, statErr := os.Stat(root); statErr != nil {
		return nil, nil, nil // 目录不存在不算错误
	}

	localProviders := localProviderSet()

	walkErr := filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if isIgnoredModelDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(strings.ToLower(name), ".gguf") || isIgnoredModelFile(name) {
			return nil
		}

		registeredName, isNew, regErr := registerModelFile(path)
		if regErr != nil {
			logger.Sugar.Warnw("[本地模型扫描] 注册失败", "file", path, "error", regErr)
			return nil
		}
		if isNew {
			added = append(added, registeredName)
		}
		return nil
	})
	if walkErr != nil {
		return nil, nil, fmt.Errorf("扫描模型目录失败: %w", walkErr)
	}

	// 清理已被删除的本地模型（只清理带 model_path 的本地条目，不碰云端模型）
	for name, raw := range GlobalLLMConfig.YaraFlow.Models {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		provider, _ := m["api_provider"].(string)
		if !localProviders[provider] {
			continue
		}
		modelPath, _ := m["model_path"].(string)
		if modelPath == "" {
			continue
		}
		// 以前被误注册的附件文件（mmproj / MTP 草稿 / TTS 配套）一并清理
		if isIgnoredModelFile(filepath.Base(modelPath)) {
			delete(GlobalLLMConfig.YaraFlow.Models, name)
			removeModelFromTaskLists(name)
			removed = append(removed, name)
			continue
		}
		if _, statErr := os.Stat(absPath(modelPath)); statErr == nil {
			continue
		}
		delete(GlobalLLMConfig.YaraFlow.Models, name)
		removeModelFromTaskLists(name)
		removed = append(removed, name)
	}

	if len(added) > 0 || len(removed) > 0 {
		if saveErr := SaveRegisteredModels(); saveErr != nil {
			return added, removed, fmt.Errorf("保存本地模型配置失败: %w", saveErr)
		}
		RefreshLocalPreset()
	}
	sort.Strings(added)
	sort.Strings(removed)
	return added, removed, nil
}

// registerModelFile 把单个文件注册进模型池；已注册返回 isNew=false。
// 与已有云端模型重名时自动改用 "<名字>-local" 系列，避免覆盖用户配置。
func registerModelFile(filePath string) (string, bool, error) {
	abs := absPath(filePath)
	base := strings.TrimSuffix(filepath.Base(abs), filepath.Ext(abs))

	if name, ok := findRegisteredLocalByPath(abs); ok {
		// 已注册模型补齐新字段（mmproj / MTP 草稿 / 多模态类型），避免旧版本注册后不再更新
		entry, _ := GlobalLLMConfig.YaraFlow.Models[name].(map[string]any)
		if entry == nil {
			return name, false, nil
		}
		changed := false
		mmproj := findMmprojFor(abs)
		if mmproj != "" && entry["mmproj_path"] != mmproj {
			entry["mmproj_path"] = mmproj
			changed = true
		}
		draft := findDraftFor(abs)
		if draft != "" && entry["draft_path"] != draft {
			entry["draft_path"] = draft
			changed = true
		}
		kind := detectModelType(abs)
		if mmproj != "" {
			kind = "multimodal"
		}
		if kind != "llm" && entry["model_type"] != kind {
			entry["model_type"] = kind
			changed = true
		}
		return name, changed, nil
	}

	ensureLocalProvider()

	name := base
	if _, exists := GlobalLLMConfig.YaraFlow.Models[name]; exists {
		name = uniqueModelName(base + "-local")
	}

	if GlobalLLMConfig.YaraFlow.Models == nil {
		GlobalLLMConfig.YaraFlow.Models = make(map[string]any)
	}
	kind := detectModelType(abs)
	mmproj := findMmprojFor(abs)
	if mmproj != "" && kind == "llm" {
		kind = "multimodal"
	}
	entry := map[string]any{
		"name":             name,
		"model_identifier": name,
		"api_provider":     localProviderName,
		"model_path":       abs,
		"model_type":       kind,
		"price_in":         0.0,
		"price_out":        0.0,
	}
	if mmproj != "" {
		entry["mmproj_path"] = mmproj
	}
	if draft := findDraftFor(abs); draft != "" {
		entry["draft_path"] = draft
	}
	GlobalLLMConfig.YaraFlow.Models[name] = entry
	return name, true, nil
}

func findRegisteredLocalByPath(path string) (string, bool) {
	for name, raw := range GlobalLLMConfig.YaraFlow.Models {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		modelPath, _ := m["model_path"].(string)
		if modelPath != "" && absPath(modelPath) == path {
			return name, true
		}
	}
	return "", false
}

func uniqueModelName(base string) string {
	if _, exists := GlobalLLMConfig.YaraFlow.Models[base]; !exists {
		return base
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s%d", base, i)
		if _, exists := GlobalLLMConfig.YaraFlow.Models[candidate]; !exists {
			return candidate
		}
	}
}

func localProviderSet() map[string]bool {
	set := make(map[string]bool)
	for _, p := range GlobalLLMConfig.YaraFlow.APIProviders {
		if strings.EqualFold(p.ClientType, "local") {
			set[p.Name] = true
		}
	}
	return set
}

// isIgnoredModelDir 跳过引擎自身与明显不属于 llama-server 的目录。
func isIgnoredModelDir(name string) bool {
	switch strings.ToLower(name) {
	case "llama.cpp", "stable_diffusion.cpp", "stable-diffusion.cpp", "live2d", "bedrock", "document":
		return true
	}
	return false
}

// isIgnoredModelFile 跳过投影文件、MTP 草稿模型与 TTS 配套文件（它们不是独立可加载模型）。
func isIgnoredModelFile(name string) bool {
	l := strings.ToLower(name)
	if strings.Contains(l, "mmproj") {
		return true
	}
	// MTP / 草稿模型是主模型的推测解码附件，不能单独注册
	if strings.HasPrefix(l, "mtp-") || strings.Contains(l, "-mtp-") || strings.HasSuffix(l, "-mtp") {
		return true
	}
	if strings.Contains(l, "tokenizer") || strings.Contains(l, "vocoder") || strings.Contains(l, "codec") {
		return true
	}
	return detectModelType(name) == "tts"
}

// removeModelFromTaskLists 从所有任务池移除模型。
func removeModelFromTaskLists(name string) {
	lists := []*[]string{
		&GlobalLLMConfig.YaraFlow.ModelTaskConfig.Replyer.ModelList,
		&GlobalLLMConfig.YaraFlow.ModelTaskConfig.Planner.ModelList,
		&GlobalLLMConfig.YaraFlow.ModelTaskConfig.ToolUse.ModelList,
		&GlobalLLMConfig.YaraFlow.ModelTaskConfig.Omni.ModelList,
		&GlobalLLMConfig.YaraFlow.ModelTaskConfig.Office.ModelList,
		&GlobalLLMConfig.YaraFlow.ModelTaskConfig.VLM.ModelList,
		&GlobalLLMConfig.YaraFlow.ModelTaskConfig.Voice.ModelList,
		&GlobalLLMConfig.YaraFlow.ModelTaskConfig.Translate.ModelList,
		&GlobalLLMConfig.YaraFlow.ModelTaskConfig.Embedding.ModelList,
		&GlobalLLMConfig.YaraFlow.ModelTaskConfig.Rerank.ModelList,
	}
	for _, list := range lists {
		*list = removeString(*list, name)
	}
}

// ── 模型类型自动识别 ──

// detectModelType 根据文件名识别模型类型。
func detectModelType(filename string) string {
	name := strings.ToLower(filename)
	switch {
	case strings.Contains(name, "reranker"):
		return "reranker"
	case strings.Contains(name, "embedding") || strings.Contains(name, "embed"):
		return "embedding"
	case strings.Contains(name, "asr") || strings.Contains(name, "whisper"):
		return "asr"
	case strings.Contains(name, "tts"):
		return "tts"
	default:
		return "llm"
	}
}

// ── 工具函数 ──

func removeString(slice []string, s string) []string {
	result := make([]string, 0, len(slice))
	for _, item := range slice {
		if item != s {
			result = append(result, item)
		}
	}
	return result
}

// ── 配置持久化 ──

// SaveRegisteredModels 将当前内存中的模型配置（含自注册的本地模型）持久化到配置文件
func SaveRegisteredModels() error {
	yaraFlowMap := map[string]any{
		"api_providers":     apiProvidersToMap(GlobalLLMConfig.YaraFlow.APIProviders),
		"models":            GlobalLLMConfig.YaraFlow.Models,
		"model_task_config": taskConfigToMap(GlobalLLMConfig.YaraFlow.ModelTaskConfig),
		"local_models":      LocalServerConfig(),
	}

	return SaveYaraFlowConfig(yaraFlowMap)
}

// LocalModelConfigFingerprint 返回"本地模型条目 + 本地服务配置"的指纹。
// 前端保存 LLM 配置后用它判断：只改了云端模型时没必要动本地推理服务；
// 本地模型的上下文/思考/缓存等改了就重建预设并停掉旧进程，下次请求按新配置启动。
func LocalModelConfigFingerprint() string {
	providers := localProviderSet()
	models := map[string]any{}
	for name, raw := range GlobalLLMConfig.YaraFlow.Models {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		provider, _ := m["api_provider"].(string)
		if providers[provider] {
			models[name] = m
		}
	}
	raw, err := json.Marshal(map[string]any{
		"models": models,
		"local":  LocalServerConfig(),
	})
	if err != nil {
		return ""
	}
	return string(raw)
}

func apiProvidersToMap(providers []APIProvider) []map[string]any {
	result := make([]map[string]any, len(providers))
	for i, p := range providers {
		result[i] = map[string]any{
			"name":           p.Name,
			"base_url":       p.BaseURL,
			"api_key":        p.APIKey,
			"client_type":    p.ClientType,
			"max_retry":      p.MaxRetry,
			"timeout":        p.Timeout,
			"retry_interval": p.RetryInterval,
		}
	}
	return result
}

func taskConfigToMap(cfg ModelTaskConfig) map[string]any {
	taskToMap := func(t TaskConfig) map[string]any {
		return map[string]any{
			"model_list":         t.ModelList,
			"temperature":        t.Temperature,
			"max_tokens":         t.MaxTokens,
			"slow_threshold":     t.SlowThreshold,
			"selection_strategy": t.SelectionStrategy,
		}
	}

	return map[string]any{
		"replyer":   taskToMap(cfg.Replyer),
		"planner":   taskToMap(cfg.Planner),
		"tool_use":  taskToMap(cfg.ToolUse),
		"omni":      taskToMap(cfg.Omni),
		"office":    taskToMap(cfg.Office),
		"vlm":       taskToMap(cfg.VLM),
		"voice":     taskToMap(cfg.Voice),
		"translate": taskToMap(cfg.Translate),
		"embedding": taskToMap(cfg.Embedding),
		"rerank":    taskToMap(cfg.Rerank),
	}
}

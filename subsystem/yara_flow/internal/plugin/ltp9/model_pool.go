package ltp9

// ==== 模型池：选择策略 + 熔断编排 + 群白名单 + 调用记录 ====
// engine.llm.chat 在 opts.taskType 且该任务配了 model_list 时走本模块。

import (
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"time"

	"YaraFlow/internal/logger"
)

// poolTaskModelList 返回任务模型的 (候选模型名列表, 任务配置, 是否可用)。
// 不可用（未配置池 / 该任务未配模型）返回 false，调用方回退单模型路径。
func poolTaskModelList(taskType string) ([]string, *ltmpTaskConfig, bool) {
	cfg := ensurePoolConfig()
	if cfg == nil {
		return nil, nil, false
	}
	taskCfg := poolTaskConfig(cfg, taskType)
	if len(taskCfg.ModelList) == 0 {
		return nil, nil, false
	}
	return taskCfg.ModelList, taskCfg, true
}

// poolGetModelByName 按模型名解析模型配置与 API 提供商。
func poolGetModelByName(modelName string, taskCfg *ltmpTaskConfig) (*ltmpModel, *ltmpAPIProvider) {
	cfg := ensurePoolConfig()
	if cfg == nil {
		return nil, nil
	}
	entry, exists := cfg.Models[modelName]
	if !exists {
		return nil, nil
	}
	model := poolParseModel(entry)
	if model == nil {
		return nil, nil
	}
	if taskCfg != nil {
		if model.Temperature == nil {
			t := taskCfg.Temperature
			model.Temperature = &t
		}
		// 插件链路的 max_tokens 是真实生效的输出上限：调用方显式传值优先
		//（见 ltmpProviderChat），未传时才继承任务级配置，这里补的是兜底值。
		// 主对话链路不走这段代码，因此不受任务级 max_tokens 影响。
		if model.MaxTokens == nil && taskCfg.MaxTokens > 0 {
			n := taskCfg.MaxTokens
			model.MaxTokens = &n
		}
	}
	return model, poolFindProvider(cfg.APIProviders, model.APIProvider)
}

// poolParseModel 把配置 Models 里单个 entry 解析为 ltmpModel。
func poolParseModel(entry any) *ltmpModel {
	m, ok := entry.(map[string]any)
	if !ok {
		return nil
	}
	mm := &ltmpModel{}
	if v, ok := m["model_identifier"].(string); ok {
		mm.ModelIdentifier = v
	}
	if v, ok := m["name"].(string); ok {
		mm.Name = v
	}
	if v, ok := m["api_provider"].(string); ok {
		mm.APIProvider = v
	}
	if v, ok := m["temperature"].(float64); ok {
		t := float32(v)
		mm.Temperature = &t
	}
	if v, ok := m["max_tokens"].(float64); ok {
		n := int(v)
		mm.MaxTokens = &n
	} else if v, ok := m["max_tokens"].(int64); ok {
		n := int(v)
		mm.MaxTokens = &n
	}
	if v, ok := m["timeout"].(float64); ok {
		n := int(v)
		mm.Timeout = &n
	} else if v, ok := m["timeout"].(int64); ok {
		n := int(v)
		mm.Timeout = &n
	}
	if v, ok := m["thinking"].(string); ok {
		mm.Thinking = v
	}
	if v, ok := m["visible_groups"].([]any); ok {
		for _, g := range v {
			if s, ok := g.(string); ok && s != "" {
				mm.VisibleGroups = append(mm.VisibleGroups, s)
			}
		}
	}
	return mm
}

// poolFindProvider 按名称查找 API 提供商。
func poolFindProvider(providers []ltmpAPIProvider, name string) *ltmpAPIProvider {
	for i := range providers {
		if providers[i].Name == name {
			return &providers[i]
		}
	}
	return nil
}

// poolProviderConfig 组装单个模型的运行配置（模型级超时/温度优先于任务级）。
func poolProviderConfig(model *ltmpModel, provider *ltmpAPIProvider, taskType string, taskCfg *ltmpTaskConfig) ltmpProviderConfig {
	temperature := float32(0.7)
	if taskCfg != nil && taskCfg.Temperature != 0 {
		temperature = taskCfg.Temperature
	}
	if model.Temperature != nil {
		temperature = *model.Temperature
	}
	timeout := provider.Timeout
	if model.Timeout != nil && *model.Timeout > 0 {
		timeout = *model.Timeout
	}
	name := model.Name
	if name == "" {
		name = model.ModelIdentifier
	}
	return ltmpProviderConfig{
		BaseURL:       provider.BaseURL,
		APIKey:        provider.APIKey,
		Model:         model.ModelIdentifier,
		ModelName:     name,
		ProviderName:  provider.Name,
		TaskType:      taskType,
		Temperature:   temperature,
		Timeout:       timeout,
		MaxRetries:    provider.MaxRetry,
		RetryInterval: provider.RetryInterval,
		Thinking:      model.Thinking,
	}
}

// poolVisible 判断模型是否对指定群可见。groupId 为空或模型未配 visible_groups 时一律可见。
func poolVisible(model *ltmpModel, groupID string) bool {
	if groupID == "" || len(model.VisibleGroups) == 0 {
		return true
	}
	for _, g := range model.VisibleGroups {
		if g == groupID {
			return true
		}
	}
	return false
}

// poolOrderModels 按选择策略排序候选模型：random / balance / first(默认保序)。
func poolOrderModels(modelList []string, strategy string) []string {
	ordered := make([]string, len(modelList))
	copy(ordered, modelList)
	switch strings.ToLower(strings.TrimSpace(strategy)) {
	case "random":
		for i := len(ordered) - 1; i > 0; i-- {
			j := rand.Intn(i + 1)
			ordered[i], ordered[j] = ordered[j], ordered[i]
		}
	case "balance":
		modelUsageMu.Lock()
		sort.SliceStable(ordered, func(i, j int) bool {
			return modelUsageCounts[ordered[i]] < modelUsageCounts[ordered[j]]
		})
		modelUsageMu.Unlock()
	default:
		// "first" 或未设置：保持原顺序
	}
	return ordered
}

// poolModelChat 使用任务模型池做一次对话补全：按策略逐步尝试候选模型，
// 经熔断器放行 + 群白名单过滤，成功即返回，全部失败返回错误（交由调用方回退）。
func poolModelChat(taskType string, messages []any, opts map[string]any) (*ltmpChatResponse, error) {
	modelList, taskCfg, ok := poolTaskModelList(taskType)
	if !ok {
		return nil, fmt.Errorf("task %s 未配置模型池", taskType)
	}
	groupID, _ := opts["groupId"].(string)
	strategy := taskCfg.SelectionStrategy
	if s, has := opts["selectionStrategy"].(string); has && s != "" {
		strategy = s
	}

	// 预筛：解析成功的模型 + 群白名单过滤
	type cand struct {
		name     string
		model    *ltmpModel
		provider *ltmpAPIProvider
	}
	var candidates []cand
	for _, name := range modelList {
		model, provider := poolGetModelByName(name, taskCfg)
		if provider == nil {
			logger.Sugar.Infow("[模型池] 模型未找到，跳过", "service", ServiceName, "model", name, "task", taskType)
			continue
		}
		if !poolVisible(model, groupID) {
			logger.Sugar.Infow("[模型池] 模型对群不可见，跳过", "service", ServiceName, "model", name, "group_id", groupID)
			continue
		}
		candidates = append(candidates, cand{name: name, model: model, provider: provider})
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("task %s 没有可用模型（配置缺失或群白名单过滤为空）", taskType)
	}

	// 排序（在过滤后的可解析候选上做策略排序）
	names := make([]string, 0, len(candidates))
	byName := map[string]cand{}
	for _, c := range candidates {
		names = append(names, c.name)
		byName[c.name] = c
	}
	ordered := poolOrderModels(names, strategy)

	var lastErr error
	for _, name := range ordered {
		c := byName[name]
		cb := getCircuitBreaker(c.name)
		if aerr := cb.allow(); aerr != nil {
			logger.Sugar.Infow("[模型池] 模型熔断中，跳过", "service", ServiceName, "model", c.name)
			continue
		}
		pc := poolProviderConfig(c.model, c.provider, taskType, taskCfg)
		resp, rerr := poolCallWithRetry(pc, messages, opts)
		if rerr != nil {
			if isRetryableError(rerr) {
				cb.recordFailure(true)
			} else {
				cb.recordFailure(false)
			}
			downstreamRecord(pc.ModelName, pc.ProviderName, taskType, 0, 0, 0, 0, false)
			lastErr = rerr
			logger.Sugar.Infow("[模型池] 模型调用失败，尝试下一个", "service", ServiceName, "model", c.name, "err", rerr)
			continue
		}
		cb.recordSuccess()
		modelUsageMu.Lock()
		modelUsageCounts[c.name]++
		modelUsageMu.Unlock()
		downstreamRecord(pc.ModelName, pc.ProviderName, taskType,
			resp.PromptTokens, resp.CompletionTokens, resp.LatencyMs, resp.TokensPerSecond, true)
		return resp, nil
	}
	return nil, fmt.Errorf("task %s 所有 %d 个可用模型均失败: %w", taskType, len(ordered), lastErr)
}

// poolCallWithRetry 带重试的模型调用（provider.MaxRetries 次内重调）。
func poolCallWithRetry(pc ltmpProviderConfig, messages []any, opts map[string]any) (*ltmpChatResponse, error) {
	retries := pc.MaxRetries
	if retries < 0 {
		retries = 0
	}
	var lastErr error
	for attempt := 0; attempt <= retries; attempt++ {
		if attempt > 0 && pc.RetryInterval > 0 {
			time.Sleep(time.Duration(pc.RetryInterval) * time.Second)
		}
		resp, err := ltmpProviderChat(pc, messages, opts)
		if err == nil {
			return resp, nil
		}
		lastErr = err
		if !isRetryableError(err) {
			break
		}
	}
	return nil, lastErr
}

// ==== 查询类（engine.llm.getConfig/getAllConfigs/listTasks/getAvailableModels/chatWithTools） ====

// poolListTasks 返回 LTP9 支持的模型池任务类型。
func poolListTasks() any {
	return []string{"replyer", "planner", "tool_use", "vlm", "voice"}
}

// poolGetConfig 返回指定任务的模型池配置概要。
// 其中的 max_tokens 不是展示字段：插件拿到后会按该值发请求，属于真实生效的上限。
func poolGetConfig(taskType string) any {
	cfg := ensurePoolConfig()
	if cfg == nil {
		return map[string]any{"task_type": taskType, "error": "未配置模型池"}
	}
	taskCfg := poolTaskConfig(cfg, taskType)
	out := map[string]any{
		"task_type":          taskType,
		"selection_strategy": taskCfg.SelectionStrategy,
		"temperature":        taskCfg.Temperature,
		"max_tokens":         taskCfg.MaxTokens,
	}
	models := []any{}
	for _, name := range taskCfg.ModelList {
		model, provider := poolGetModelByName(name, taskCfg)
		if provider == nil {
			continue
		}
		models = append(models, map[string]any{
			"model_identifier": model.ModelIdentifier,
			"name":             model.Name,
			"api_provider":     provider.Name,
			"base_url":         provider.BaseURL,
			"visible_groups":   model.VisibleGroups,
		})
	}
	out["models"] = models
	return out
}

// poolGetAllConfigs 返回全部任务类型的模型池配置概要。
func poolGetAllConfigs() any {
	tasks := []string{"replyer", "planner", "tool_use", "vlm", "voice"}
	out := map[string]any{}
	for _, t := range tasks {
		out[t] = poolGetConfig(t)
	}
	return out
}

// poolGetAvailableModels 返回全部任务去重后的可用模型名（名称或标识）。
func poolGetAvailableModels() any {
	cfg := ensurePoolConfig()
	if cfg == nil {
		return []string{}
	}
	seen := map[string]bool{}
	out := []string{}
	for _, tc := range []*ltmpTaskConfig{
		&cfg.TaskConfig.Replyer, &cfg.TaskConfig.Planner, &cfg.TaskConfig.ToolUse,
		&cfg.TaskConfig.VLM, &cfg.TaskConfig.Voice, &cfg.TaskConfig.Embedding,
	} {
		for _, name := range tc.ModelList {
			if seen[name] {
				continue
			}
			model, _ := poolGetModelByName(name, tc)
			if model == nil {
				continue
			}
			seen[name] = true
			label := model.Name
			if label == "" {
				label = model.ModelIdentifier
			}
			out = append(out, label)
		}
	}
	return out
}

// poolCircuitStatus 返回全部模型熔断器状态（engine.llm 查询用）。
func poolCircuitStatus() any {
	return getAllCircuitBreakers()
}

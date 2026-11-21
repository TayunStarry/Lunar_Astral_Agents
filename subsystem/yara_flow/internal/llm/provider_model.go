package llm

import (
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/logger"
)

// 包初始化时设置随机种子（确保全局生效）
func init() {
	rand.Seed(time.Now().UnixNano())
}

// ── 模型选择 ──

func GetProviderConfig() ProviderConfig {
	return ProviderConfig{
		BaseURL:       GlobalLLMConfig.Cloud.CloudModelURL,
		APIKey:        GlobalLLMConfig.Cloud.CloudModelKey,
		Model:         GlobalLLMConfig.Cloud.MultimodalModelName,
		Temperature:   0.7,
		Timeout:       30,
		MaxRetries:    3,
		VisionModel:   GlobalLLMConfig.Cloud.MultimodalModelName,
		VisionBaseURL: GlobalLLMConfig.Cloud.CloudModelURL,
		VisionAPIKey:  GlobalLLMConfig.Cloud.CloudModelKey,
	}
}

func GetModelConfig(taskType string) (*ModelConfig, *APIProvider, error) {
	var taskConfig TaskConfig
	switch taskType {
	case "replyer":
		taskConfig = GlobalLLMConfig.YaraFlow.ModelTaskConfig.Replyer
	case "planner":
		taskConfig = GlobalLLMConfig.YaraFlow.ModelTaskConfig.Planner
	case "tool_use":
		taskConfig = GlobalLLMConfig.YaraFlow.ModelTaskConfig.ToolUse
	case "omni":
		taskConfig = GlobalLLMConfig.YaraFlow.ModelTaskConfig.Omni
	case "office":
		taskConfig = GlobalLLMConfig.YaraFlow.ModelTaskConfig.Office
	case "vlm":
		taskConfig = GlobalLLMConfig.YaraFlow.ModelTaskConfig.VLM
	case "voice":
		taskConfig = GlobalLLMConfig.YaraFlow.ModelTaskConfig.Voice
	case "translate":
		taskConfig = GlobalLLMConfig.YaraFlow.ModelTaskConfig.Translate
	case "embedding":
		taskConfig = GlobalLLMConfig.YaraFlow.ModelTaskConfig.Embedding
	case "rerank":
		taskConfig = GlobalLLMConfig.YaraFlow.ModelTaskConfig.Rerank
	case "memory":
		// 记忆抽取不再单独建池，统一走工具调用池。
		taskConfig = GlobalLLMConfig.YaraFlow.ModelTaskConfig.ToolUse
	default:
		taskConfig = GlobalLLMConfig.YaraFlow.ModelTaskConfig.Replyer
	}

	if len(taskConfig.ModelList) == 0 {
		return nil, nil, fmt.Errorf("no models configured for task type: %s", taskType)
	}

	// embedding / rerank 为单模型语义：无视 selection_strategy，强制用首个模型（无选择策略）。
	var modelName string
	if taskType == "embedding" || taskType == "rerank" {
		modelName = taskConfig.ModelList[0]
	} else {
		modelName = selectModel(taskConfig.ModelList, taskConfig.SelectionStrategy)
	}

	modelEntry, exists := GlobalLLMConfig.YaraFlow.Models[modelName]
	if !exists {
		return nil, nil, fmt.Errorf("model not found in models map: %s (task=%s)", modelName, taskType)
	}

	modelConfig := parseModelConfig(modelEntry, &taskConfig)

	provider := findProviderByName(GlobalLLMConfig.YaraFlow.APIProviders, modelConfig.APIProvider)
	if provider == nil {
		return nil, nil, fmt.Errorf("api provider not found: %s (model=%s, task=%s)", modelConfig.APIProvider, modelName, taskType)
	}

	// 本地模型：确保托管服务在线，并统一改写为服务实际地址
	if strings.EqualFold(provider.ClientType, "local") {
		if err := EnsureLocalServer(); err != nil {
			return nil, nil, fmt.Errorf("本地模型服务不可用: %w", err)
		}
		cp := *provider
		if u := LocalServerBaseURL(); u != "" {
			cp.BaseURL = u
		}
		provider = &cp
	}

	logger.Sugar.Debugw("[模型选择]", "task", taskType, "strategy", taskConfig.SelectionStrategy, "model", modelName, "identifier", modelConfig.ModelIdentifier, "provider", provider.Name)

	recordLastModelSelection(taskType, modelName, modelConfig.ModelIdentifier, provider.Name)

	return modelConfig, provider, nil
}

// OfficeMinContextWindow 是办公池模型建议的最低上下文窗口。
// 办公每轮固定带 20+ 个工具定义（约 6k tokens），再叠加系统提示和工具输出，
// 上下文太小的模型几轮就会爆。
const OfficeMinContextWindow = 32768

// EffectiveLocalContextWindow 返回本地模型实际启动时的上下文窗口。
// 只对声明了 model_path 的本地模型有效：窗口由本程序生成的 llama-server 预设决定，
// 规则与 localModelCtxSize 完全一致。远程模型的窗口只能靠配置里的 context_window。
func EffectiveLocalContextWindow(cfg *ModelConfig) int {
	if cfg == nil || strings.TrimSpace(cfg.ModelPath) == "" {
		return 0
	}
	kind := strings.TrimSpace(cfg.ModelType)
	if strings.TrimSpace(cfg.MmprojPath) != "" && (kind == "" || kind == "llm") {
		kind = "multimodal"
	}
	return localModelCtxSize(LocalServerConfig(), kind, cfg.CtxSize)
}

// OfficeContextWindow 返回办公池模型的最小上下文窗口。
// 优先用配置里显式声明的 context_window；本地模型没写时，按 llama-server
// 实际启动的 ctx-size 计算（不是按模型名猜），避免"窗口未知就按 20 万额度跑"。
func OfficeContextWindow() int {
	office := GlobalLLMConfig.YaraFlow.ModelTaskConfig.Office
	if len(office.ModelList) == 0 {
		return 0
	}
	minWindow := 0
	for _, name := range office.ModelList {
		cfg, _ := getModelByName(name, &office)
		if cfg == nil {
			continue
		}
		win := cfg.ContextWindow
		if win <= 0 {
			win = EffectiveLocalContextWindow(cfg)
		}
		if win <= 0 {
			continue
		}
		if minWindow == 0 || win < minWindow {
			minWindow = win
		}
	}
	return minWindow
}

// OfficeMaxOutputTokens 返回办公池单次请求预留的输出 token（池配置 max_tokens）。
// 压缩预算要把这部分从窗口里扣掉，否则压缩后仍可能撞输出上限。
func OfficeMaxOutputTokens() int {
	office := GlobalLLMConfig.YaraFlow.ModelTaskConfig.Office
	if office.MaxTokens > 0 {
		return office.MaxTokens
	}
	return 8192
}

// OfficePoolWarnings 返回办公池模型的配置风险（已知上下文窗口小于建议值）。
func OfficePoolWarnings() []string {
	office := GlobalLLMConfig.YaraFlow.ModelTaskConfig.Office
	if len(office.ModelList) == 0 {
		return nil
	}
	var out []string
	for _, name := range office.ModelList {
		cfg, _ := getModelByName(name, &office)
		if cfg == nil {
			continue
		}
		win := cfg.ContextWindow
		if win <= 0 {
			win = EffectiveLocalContextWindow(cfg)
		}
		if win > 0 && win < OfficeMinContextWindow {
			out = append(out, fmt.Sprintf(
				"模型「%s」上下文只有 %d tokens；办公每轮固定约 6k 工具定义，建议 ≥%d（最好 ≥128k）",
				name, win, OfficeMinContextWindow))
		}
	}
	return out
}

// ── 模型使用统计 ──

var (
	modelUsageMu     sync.Mutex
	modelUsageCounts = make(map[string]int64)
)

func recordModelUsage(modelName string) {
	modelUsageMu.Lock()
	modelUsageCounts[modelName]++
	modelUsageMu.Unlock()
}

// LastModelSelection 记录最近一次模型选择信息，供前端展示
type LastModelSelection struct {
	TaskType   string `json:"task_type"`
	ModelName  string `json:"model_name"`
	Identifier string `json:"identifier"`
	Provider   string `json:"provider"`
	Time       int64  `json:"time"`
}

var (
	lastSelectionMu sync.Mutex
	lastSelections  = make(map[string]*LastModelSelection)
)

func recordLastModelSelection(taskType, modelName, identifier, provider string) {
	lastSelectionMu.Lock()
	lastSelections[taskType] = &LastModelSelection{
		TaskType:   taskType,
		ModelName:  modelName,
		Identifier: identifier,
		Provider:   provider,
		Time:       time.Now().Unix(),
	}
	lastSelectionMu.Unlock()
}

// GetLastModelSelections 返回所有任务类型的最近一次模型选择
func GetLastModelSelections() map[string]*LastModelSelection {
	lastSelectionMu.Lock()
	defer lastSelectionMu.Unlock()
	result := make(map[string]*LastModelSelection, len(lastSelections))
	for k, v := range lastSelections {
		result[k] = v
	}
	return result
}

// ── 模型选择策略 ──

func selectModel(modelList []string, strategy string) string {
	if len(modelList) == 0 {
		return ""
	}
	if len(modelList) == 1 {
		recordModelUsage(modelList[0])
		return modelList[0]
	}

	switch strings.ToLower(strings.TrimSpace(strategy)) {
	case "random":
		modelName := modelList[rand.Intn(len(modelList))]
		recordModelUsage(modelName)
		return modelName
	case "balance":
		modelName := selectLeastUsedModel(modelList)
		recordModelUsage(modelName)
		return modelName
	default:
		modelName := modelList[0]
		recordModelUsage(modelName)
		return modelName
	}
}

func selectLeastUsedModel(modelList []string) string {
	modelUsageMu.Lock()
	defer modelUsageMu.Unlock()

	var leastModel string
	var leastCount int64 = -1

	for _, model := range modelList {
		count := modelUsageCounts[model]
		if leastCount == -1 || count < leastCount {
			leastCount = count
			leastModel = model
		}
	}

	if leastModel == "" {
		leastModel = modelList[0]
	}

	return leastModel
}

// ── 模型配置解析 ──

func parseModelConfig(entry any, taskConfig *TaskConfig) *ModelConfig {
	entryMap, ok := entry.(map[string]any)
	if !ok {
		return &ModelConfig{}
	}

	config := &ModelConfig{}

	if v, ok := entryMap["model_identifier"].(string); ok {
		config.ModelIdentifier = v
	}
	if v, ok := entryMap["name"].(string); ok {
		config.Name = v
	}
	if v, ok := entryMap["api_provider"].(string); ok {
		config.APIProvider = v
	}
	if v, ok := entryMap["price_in"].(float64); ok {
		config.PriceIn = v
	}
	if v, ok := entryMap["price_out"].(float64); ok {
		config.PriceOut = v
	}
	if v, ok := entryMap["force_stream_mode"].(bool); ok {
		config.ForceStreamMode = v
	}
	if v, ok := entryMap["temperature"].(float64); ok {
		t := float32(v)
		config.Temperature = &t
	}
	if v, ok := entryMap["max_tokens"].(float64); ok {
		n := int(v)
		config.MaxTokens = &n
	}
	if v, ok := entryMap["timeout"].(float64); ok {
		t := int(v)
		config.Timeout = &t
	}
	if v, ok := entryMap["thinking"].(string); ok {
		config.Thinking = v
	}
	if v, ok := entryMap["unsupported_params"].([]any); ok {
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				config.UnsupportedParams = append(config.UnsupportedParams, s)
			}
		}
	} else if v, ok := entryMap["unsupported_params"].([]string); ok {
		config.UnsupportedParams = append(config.UnsupportedParams, v...)
	}
	if v, ok := entryMap["extra_params"].(map[string]any); ok {
		config.ExtraParams = v
	}
	if v, ok := entryMap["model_path"].(string); ok {
		config.ModelPath = v
	}
	if v, ok := entryMap["mmproj_path"].(string); ok {
		config.MmprojPath = v
	}
	if v, ok := entryMap["model_type"].(string); ok {
		config.ModelType = v
	}
	if v, ok := entryMap["ctx_size"].(float64); ok && v > 0 {
		config.CtxSize = int(v)
	}
	if v, ok := entryMap["context_window"].(float64); ok && v > 0 {
		config.ContextWindow = int(v)
	}

	if config.Temperature == nil {
		t := taskConfig.Temperature
		config.Temperature = &t
	}
	if config.MaxTokens == nil && taskConfig.MaxTokens > 0 {
		n := taskConfig.MaxTokens
		config.MaxTokens = &n
	}

	return config
}

func findProviderByName(providers []APIProvider, name string) *APIProvider {
	if name == "" {
		return nil
	}
	for i := range providers {
		if providers[i].Name == name {
			return &providers[i]
		}
	}
	return nil
}

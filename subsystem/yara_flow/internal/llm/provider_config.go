package llm

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/paths"
)

// ── 配置结构体 ──

type LLMConfig struct {
	Cloud     CloudConfig     `json:"cloud"`
	QQAdapter QQAdapterConfig `json:"qq_adapter"`
	YaraFlow  YaraFlowConfig  `json:"yara_flow"`
}

type CloudConfig struct {
	CloudModelURL       string `json:"cloud_model_url"`
	CloudModelKey       string `json:"cloud_model_key"`
	MultimodalModelName string `json:"multimodal_model_name"`
	EmbeddingModelName  string `json:"embedding_model_name"`
}

type QQAdapterConfig struct {
	NapcatWsServer string        `json:"napcat_ws_server"`
	NapcatWsToken  string        `json:"napcat_ws_token"`
	LunarCoreURL   string        `json:"lunar_core_url"`
	LunarWsServer  string        `json:"lunar_ws_server"`
	ListenGroupIDs []any `json:"listen_group_ids"`
	PollInterval   int           `json:"poll_interval"`
	LogLevel       string        `json:"log_level"` // "debug" | "info" | "warn" | "error"，默认 info
}

type YaraFlowConfig struct {
	APIProviders    []APIProvider          `json:"api_providers"`
	Models          map[string]any `json:"models"`
	ModelTaskConfig ModelTaskConfig        `json:"model_task_config"`
	LocalModels     LocalModelsConfig      `json:"local_models"`
}

// LocalModelsConfig 本地推理服务（llama.cpp 路由模式）配置。
// 服务只负责托管模型清单，模型权重在首次请求时按需加载，空闲后自动卸载。
type LocalModelsConfig struct {
	Enabled         bool     `json:"enabled"`
	EnginePath      string   `json:"engine_path"`       // llama-server 可执行文件
	ModelsDir       string   `json:"models_dir"`        // gguf 模型目录
	PresetFile      string   `json:"preset_file"`       // 模型预设 INI；为空或不存在时自动生成
	Port            int      `json:"port"`              // 本地服务端口
	MaxLoaded       int      `json:"max_loaded"`        // 同时驻留模型上限
	IdleUnloadSec   int      `json:"idle_unload_sec"`   // 空闲卸载秒数，<=0 表示不自动卸载
	StartTimeoutSec int      `json:"start_timeout_sec"` // 服务启动等待超时
	CtxSize         int      `json:"ctx_size"`          // 生成预设时的默认上下文
	NGpuLayers      int      `json:"n_gpu_layers"`      // 生成预设时默认卸载到 GPU 的层数
	CacheTypeK      string   `json:"cache_type_k"`      // KV 缓存类型
	CacheTypeV      string   `json:"cache_type_v"`
	SpecDraftNMax   int      `json:"spec_draft_n_max"` // MTP 投机解码草稿 token 数：0 用默认 2，-1 关闭 MTP
	Device          string   `json:"device"`           // 推理设备（如 Vulkan1 / CUDA0），留空自动优先独显
	ExtraArgs       []string `json:"extra_args"`       // 追加给 llama-server 的参数
}

// DefaultLocalModelsConfig 返回本地模型服务的默认配置（全部位于 YaraFlow 自己的目录下）。
func DefaultLocalModelsConfig() LocalModelsConfig {
	return LocalModelsConfig{
		Enabled:         true,
		EnginePath:      paths.Join("models", "llama.cpp", "llama-server.exe"),
		ModelsDir:       paths.Join("models"),
		PresetFile:      paths.Join("models", "models.auto.ini"),
		Port:            8080,
		MaxLoaded:       2,
		IdleUnloadSec:   300,
		StartTimeoutSec: 120,
		CtxSize:         16384,
		NGpuLayers:      99,
		CacheTypeK:      "q8_0",
		CacheTypeV:      "q8_0",
		SpecDraftNMax:   2,
	}
}

type APIProvider struct {
	Name          string `json:"name"`
	BaseURL       string `json:"base_url"`
	APIKey        string `json:"api_key"`
	ClientType    string `json:"client_type"`
	MaxRetry      int    `json:"max_retry"`
	Timeout       int    `json:"timeout"`
	RetryInterval int    `json:"retry_interval"`
}

type ModelConfig struct {
	ModelIdentifier string   `json:"model_identifier"`
	Name            string   `json:"name"`
	APIProvider     string   `json:"api_provider"`
	PriceIn         float64  `json:"price_in"`
	PriceOut        float64  `json:"price_out"`
	ForceStreamMode bool     `json:"force_stream_mode"`
	Temperature     *float32 `json:"temperature"`
	// MaxTokens 模型级输出上限。注意：主链路 OpenAIProvider/AnthropicProvider 不发送该字段，
	// 当前只有插件 ltp9 链路会读取它并写进请求体；TTS 翻译资产用独立的 512 默认值。
	// 不要把它接进主链路发送逻辑，原因见 docs/项目全模块审查-20261104.md「LLM 输出上限」一节。
	MaxTokens   *int                   `json:"max_tokens"`
	Timeout     *int                   `json:"timeout"`            // 模型级超时(秒)，优先于提供商级超时
	Thinking    string                 `json:"thinking,omitempty"` // ""(跟随默认)/enabled/disabled/low/high/max
	ExtraParams map[string]any `json:"extra_params"`
	// UnsupportedParams 运行期探测到该模型不接受的请求参数（如 temperature / thinking），
	// 自动纠错后回写，下次调用直接省略，无需再失败一次。
	UnsupportedParams []string `json:"unsupported_params,omitempty"`
	ModelPath         string   `json:"model_path,omitempty"`  // 本地模型文件路径（client_type=local）
	MmprojPath        string   `json:"mmproj_path,omitempty"` // 本地多模态投影文件路径
	ModelType         string   `json:"model_type,omitempty"`  // llm/multimodal/embedding/asr/rerank
	// CtxSize 本地模型级别的上下文覆盖值；与 local_models.ctx_size 一样，
	// 只在生成 llama-server 预设时生效。
	CtxSize int `json:"ctx_size,omitempty"`
	// ContextWindow 模型上下文窗口（token，可选）。填了才能检查"办公池模型上下文是否太小"。
	ContextWindow int `json:"context_window,omitempty"`
}

type ModelTaskConfig struct {
	Replyer   TaskConfig `json:"replyer"`
	Planner   TaskConfig `json:"planner"`
	ToolUse   TaskConfig `json:"tool_use"`
	Omni      TaskConfig `json:"omni"` // 全模态池：心灵自主循环统一模型档
	Office    TaskConfig `json:"office"`
	VLM       TaskConfig `json:"vlm"`
	Voice     TaskConfig `json:"voice"`
	Translate TaskConfig `json:"translate"`
	Embedding TaskConfig `json:"embedding"`
	Rerank    TaskConfig `json:"rerank"`
}

type TaskConfig struct {
	ModelList   []string `json:"model_list"`
	Temperature float32  `json:"temperature"`
	// MaxTokens 任务级输出上限。主链路不发送该字段；只有插件 ltp9 在调用方未显式传
	// max_tokens 时会继承它并真正写进请求体（见 internal/plugin/ltp9/model_pool.go）。
	MaxTokens         int     `json:"max_tokens"`
	SlowThreshold     float64 `json:"slow_threshold"`
	SelectionStrategy string  `json:"selection_strategy"`
}

type ProviderConfig struct {
	BaseURL           string
	APIKey            string
	Model             string
	ModelName         string // 用于统计的模型名称
	ProviderName      string // 用于统计的提供商名称
	TaskType          string
	Temperature       float32
	Timeout           int
	MaxRetries        int
	RetryInterval     int
	Thinking          string
	UnsupportedParams []string
	VisionModel       string
	VisionBaseURL     string
	VisionAPIKey      string
	// IsLocal 表示该 provider 是本地推理服务（client_type=local），
	// 能直接读 --media-path 下的 file:// 媒体；否则按远端 API 的内联格式发送。
	IsLocal bool
}

var GlobalLLMConfig LLMConfig

// configGeneration 每次 ReloadConfig 递增，作为各 Provider 实例缓存键的一部分。
// Provider 实例会缓存底层客户端（含 base_url / api_key / 超时 / 温度等），
// 若键不含该代数，热重载后仍会复用带着旧凭证的实例，导致改 key 不生效、需重启才生效。
var configGeneration atomic.Int64

// ConfigGeneration 返回当前 LLM 配置代数（Provider 缓存键使用）。
func ConfigGeneration() int64 {
	return configGeneration.Load()
}

// ── 配置加载与合并 ──

func LoadConfig() error {
	// 使用 findConfigPath 统一路径查找逻辑，与 SaveYaraFlowConfig 保持一致
	// 避免出现"保存到一个文件、启动时读取另一个文件"的问题
	configPath := findConfigPath()

	templatePath := paths.Join("configs", "yara_config_template.json")

	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		fmt.Printf("[LLM配置检查] 配置文件不存在: %s\n", configPath)
		fmt.Printf("[LLM配置生成] 正在根据模板生成配置文件...\n")

		if err := copyTemplateConfig(configPath, templatePath); err != nil {
			fmt.Printf("[LLM配置生成] 模板文件不存在，使用默认配置生成...\n")
			if err := createDefaultConfig(configPath); err != nil {
				return err
			}
		} else {
			fmt.Printf("[LLM配置生成] 已从模板复制配置文件: %s\n", configPath)
		}
	} else {
		fmt.Printf("[LLM配置检查] 配置文件存在: %s\n", configPath)

		if err := checkAndUpdateLLMConfig(configPath, templatePath); err != nil {
			fmt.Printf("[LLM配置检查] 配置对比更新失败: %v\n", err)
		} else {
			fmt.Printf("[LLM配置检查] 配置文件已与模板同步\n")
		}
	}

	data, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}

	if err := json.Unmarshal(data, &GlobalLLMConfig); err != nil {
		return err
	}
	normalizeTaskDefaults(&GlobalLLMConfig.YaraFlow)

	logger.Info("LLM Config loaded successfully")
	return nil
}

// normalizeTaskDefaults 为缺失的任务池补齐默认参数（旧配置文件没有对应段时也能直接使用）。
func normalizeTaskDefaults(cfg *YaraFlowConfig) {
	omni := &cfg.ModelTaskConfig.Omni
	if len(omni.ModelList) == 0 && omni.MaxTokens == 0 && omni.Temperature == 0 && omni.SelectionStrategy == "" {
		omni.Temperature = 0.7
		omni.MaxTokens = 4096
		omni.SlowThreshold = 30.0
		omni.SelectionStrategy = "random"
	}
	// 办公池：一次调用可能要写整份文件，给足输出预算（8192）；上下文长度由模型本身决定。
	// 空 model_list 是有意义的（= 关闭办公），这里只补参数、不补模型。
	office := &cfg.ModelTaskConfig.Office
	if office.MaxTokens == 0 && office.Temperature == 0 && office.SelectionStrategy == "" {
		office.Temperature = 0.3
		office.MaxTokens = 8192
		office.SlowThreshold = 60.0
		office.SelectionStrategy = "random"
	}
	// 其余池只在整段缺失（全零）时补默认输出上限，不覆盖用户显式配置：
	// replyer/tool_use 保持 2048，planner 提到 1024（规划 JSON 不再被截断），
	// vlm 提到 1024（看图描述/绘图提示词/拆图规划需要更完整的输出），translate 提到 2048。
	replyer := &cfg.ModelTaskConfig.Replyer
	if replyer.MaxTokens == 0 && replyer.Temperature == 0 && replyer.SelectionStrategy == "" {
		replyer.Temperature = 0.3
		replyer.MaxTokens = 2048
		replyer.SlowThreshold = 25.0
		replyer.SelectionStrategy = "random"
	}
	planner := &cfg.ModelTaskConfig.Planner
	if planner.MaxTokens == 0 && planner.Temperature == 0 && planner.SelectionStrategy == "" {
		planner.Temperature = 0.3
		planner.MaxTokens = 1024
		planner.SlowThreshold = 12.0
		planner.SelectionStrategy = "random"
	}
	toolUse := &cfg.ModelTaskConfig.ToolUse
	if toolUse.MaxTokens == 0 && toolUse.Temperature == 0 && toolUse.SelectionStrategy == "" {
		toolUse.Temperature = 0.7
		toolUse.MaxTokens = 2048
		toolUse.SlowThreshold = 10.0
		toolUse.SelectionStrategy = "random"
	}
	vlm := &cfg.ModelTaskConfig.VLM
	if vlm.MaxTokens == 0 && vlm.Temperature == 0 && vlm.SelectionStrategy == "" {
		vlm.MaxTokens = 1024
		vlm.SlowThreshold = 15.0
		vlm.SelectionStrategy = "random"
	}
	translate := &cfg.ModelTaskConfig.Translate
	if translate.MaxTokens == 0 && translate.Temperature == 0 && translate.SelectionStrategy == "" {
		translate.Temperature = 0.3
		translate.MaxTokens = 2048
		translate.SlowThreshold = 10.0
		translate.SelectionStrategy = "first"
	}
}

func checkAndUpdateLLMConfig(configPath, templatePath string) error {
	templateData, err := os.ReadFile(templatePath)
	if err != nil {
		return fmt.Errorf("failed to read template: %w", err)
	}

	var templateMap map[string]any
	if err := json.Unmarshal(templateData, &templateMap); err != nil {
		return fmt.Errorf("failed to unmarshal template: %w", err)
	}

	configData, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("failed to read config: %w", err)
	}

	var configMap map[string]any
	if err := json.Unmarshal(configData, &configMap); err != nil {
		return fmt.Errorf("failed to unmarshal config: %w", err)
	}

	updated := mergeConfigMaps(configMap, templateMap, "")

	if updated {
		outputData, err := json.MarshalIndent(configMap, "", "  ")
		if err != nil {
			return fmt.Errorf("failed to marshal updated config: %w", err)
		}

		if err := os.WriteFile(configPath, outputData, 0644); err != nil {
			return fmt.Errorf("failed to write updated config: %w", err)
		}

		fmt.Printf("[LLM配置更新] 配置文件已补充缺失栏目\n")
	}

	return nil
}

// isEmptyShell 判断一个 map 值是否为"空壳"——所有基本类型字段都是 null/零值/空值。
// 模板中的占位模型（model_1~model_5）所有字段都是 null，不应合并到用户配置中。
func isEmptyShell(v any) bool {
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	if len(m) == 0 {
		return true // 空 map 也是空壳
	}
	// 检查是否所有基本类型字段都是零值
	for _, val := range m {
		switch tv := val.(type) {
		case nil:
			continue // null 是零值
		case bool:
			if tv {
				return false
			}
		case float64:
			if tv != 0 {
				return false
			}
		case string:
			if tv != "" {
				return false
			}
		case map[string]any:
			if len(tv) > 0 {
				return false
			}
		case []any:
			if len(tv) > 0 {
				return false
			}
		default:
			return false // 其他类型认为不是空壳
		}
	}
	return true
}

func mergeConfigMaps(target, source map[string]any, parentKey string) bool {
	updated := false

	for key, sourceValue := range source {
		fullKey := key
		if parentKey != "" {
			fullKey = parentKey + "." + key
		}

		targetValue, exists := target[key]

		if !exists {
			// 跳过空壳条目：模板中 model_1~model_5 等占位模型所有字段都是 null/零值，
			// 合并进去只会污染用户配置，且用户删掉后还会被补回来
			if isEmptyShell(sourceValue) {
				continue
			}
			fmt.Printf("[LLM配置更新] 发现缺失栏目: %s，正在添加\n", fullKey)
			target[key] = sourceValue
			updated = true
		} else {
			sourceMap, sourceIsMap := sourceValue.(map[string]any)
			targetMap, targetIsMap := targetValue.(map[string]any)

			if sourceIsMap && targetIsMap {
				if mergeConfigMaps(targetMap, sourceMap, fullKey) {
					updated = true
				}
			}

			sourceSlice, sourceIsSlice := sourceValue.([]any)
			targetSlice, targetIsSlice := targetValue.([]any)

			if sourceIsSlice && targetIsSlice {
				if key == "api_providers" {
					if mergeAPIProviders(targetSlice, sourceSlice) {
						target[key] = targetSlice
						updated = true
					}
				} else if key == "model_list" {
					// model_list 是用户手动配置的模型池，模板永远不应覆盖
					// 保持用户已有数据不变
				} else if len(sourceSlice) > len(targetSlice) {
					target[key] = sourceValue
					updated = true
				}
			}
		}
	}

	return updated
}

func mergeAPIProviders(target, source []any) bool {
	updated := false

	sourceByName := make(map[string]map[string]any)
	for _, item := range source {
		if m, ok := item.(map[string]any); ok {
			if name, ok := m["name"].(string); ok {
				sourceByName[name] = m
			}
		}
	}

	for i, item := range target {
		targetMap, ok := item.(map[string]any)
		if !ok {
			continue
		}
		targetName, _ := targetMap["name"].(string)
		if targetName == "" {
			continue
		}

		sourceMap, exists := sourceByName[targetName]
		if !exists {
			continue
		}

		if updateProviderField(targetMap, sourceMap, "timeout") {
			target[i] = targetMap
			updated = true
		}
		if updateProviderField(targetMap, sourceMap, "max_retry") {
			target[i] = targetMap
			updated = true
		}
		if updateProviderField(targetMap, sourceMap, "retry_interval") {
			target[i] = targetMap
			updated = true
		}
	}

	for _, item := range source {
		sourceMap, ok := item.(map[string]any)
		if !ok {
			continue
		}
		sourceName, _ := sourceMap["name"].(string)
		if sourceName == "" {
			continue
		}

		found := false
		for _, targetItem := range target {
			if targetMap, ok := targetItem.(map[string]any); ok {
				if targetName, _ := targetMap["name"].(string); targetName == sourceName {
					found = true
					break
				}
			}
		}

		if !found {
			fmt.Printf("[LLM配置更新] 发现缺失 API 提供商: %s，正在添加\n", sourceName)
			target = append(target, sourceMap)
			updated = true
		}
	}

	return updated
}

func updateProviderField(target, source map[string]any, field string) bool {
	sourceVal, sourceExists := source[field]
	targetVal, targetExists := target[field]

	if !sourceExists || !targetExists {
		return false
	}

	sourceNum, sourceIsNum := toFloat64(sourceVal)
	targetNum, targetIsNum := toFloat64(targetVal)

	if sourceIsNum && targetIsNum {
		if sourceNum > targetNum {
			fmt.Printf("[LLM配置更新] 更新 %s 的 %s: %v -> %v\n", target["name"], field, targetVal, sourceVal)
			target[field] = sourceVal
			return true
		}
	}

	return false
}

func toFloat64(v any) (float64, bool) {
	switch val := v.(type) {
	case float64:
		return val, true
	case int:
		return float64(val), true
	case int64:
		return float64(val), true
	case json.Number:
		f, err := val.Float64()
		if err != nil {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

// ── 默认配置生成 ──

func createDefaultConfig(path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	defaultConfig := LLMConfig{
		Cloud: CloudConfig{
			CloudModelURL:       "",
			CloudModelKey:       "",
			MultimodalModelName: "",
			EmbeddingModelName:  "",
		},
		QQAdapter: QQAdapterConfig{
			NapcatWsServer: "",
			NapcatWsToken:  "",
			LunarCoreURL:   "http://127.0.0.1:36789",
			LunarWsServer:  "ws://127.0.0.1:36789/ws",
			ListenGroupIDs: []any{},
			PollInterval:   10,
			LogLevel:       "info",
		},
		YaraFlow: YaraFlowConfig{
			APIProviders: []APIProvider{
				{
					Name:          "DeepSeek",
					BaseURL:       "",
					APIKey:        "",
					ClientType:    "openai",
					MaxRetry:      2,
					Timeout:       120,
					RetryInterval: 10,
				},
				{
					Name:          "BaiLian",
					BaseURL:       "",
					APIKey:        "",
					ClientType:    "openai",
					MaxRetry:      2,
					Timeout:       120,
					RetryInterval: 5,
				},
				{
					Name:          "Google",
					BaseURL:       "",
					APIKey:        "",
					ClientType:    "gemini",
					MaxRetry:      2,
					Timeout:       120,
					RetryInterval: 10,
				},
				{
					Name:          "SiliconFlow",
					BaseURL:       "",
					APIKey:        "",
					ClientType:    "openai",
					MaxRetry:      3,
					Timeout:       120,
					RetryInterval: 5,
				},
				{
					Name:          "Doubao",
					BaseURL:       "",
					APIKey:        "",
					ClientType:    "openai",
					MaxRetry:      2,
					Timeout:       120,
					RetryInterval: 10,
				},
				{
					Name:          "Anthropic",
					BaseURL:       "https://api.anthropic.com/v1",
					APIKey:        "",
					ClientType:    "anthropic",
					MaxRetry:      2,
					Timeout:       120,
					RetryInterval: 10,
				},
			},
			Models: map[string]any{},
			ModelTaskConfig: ModelTaskConfig{
				Replyer: TaskConfig{
					ModelList:         []string{},
					Temperature:       0.7,
					MaxTokens:         2048,
					SlowThreshold:     25.0,
					SelectionStrategy: "random",
				},
				Planner: TaskConfig{
					ModelList:         []string{},
					Temperature:       0.3,
					MaxTokens:         800,
					SlowThreshold:     12.0,
					SelectionStrategy: "random",
				},
				ToolUse: TaskConfig{
					ModelList:         []string{},
					Temperature:       0.2,
					MaxTokens:         2048,
					SlowThreshold:     10.0,
					SelectionStrategy: "random",
				},
				Omni: TaskConfig{
					ModelList:         []string{},
					Temperature:       0.7,
					MaxTokens:         2048,
					SlowThreshold:     30.0,
					SelectionStrategy: "random",
				},
				Office: TaskConfig{
					ModelList:         []string{},
					Temperature:       0.3,
					MaxTokens:         8192,
					SlowThreshold:     60.0,
					SelectionStrategy: "random",
				},
				VLM: TaskConfig{
					ModelList:         []string{},
					MaxTokens:         256,
					SlowThreshold:     15.0,
					SelectionStrategy: "random",
				},
				Voice: TaskConfig{
					ModelList:         []string{},
					SlowThreshold:     12.0,
					SelectionStrategy: "random",
				},
				Translate: TaskConfig{
					ModelList:         []string{},
					MaxTokens:         1024,
					SlowThreshold:     10.0,
					SelectionStrategy: "first",
				},
				Embedding: TaskConfig{
					ModelList:         []string{},
					SlowThreshold:     10.0,
					SelectionStrategy: "first",
				},
				Rerank: TaskConfig{
					ModelList:         []string{},
					SlowThreshold:     10.0,
					SelectionStrategy: "first",
				},
			},
			LocalModels: DefaultLocalModelsConfig(),
		},
	}

	data, err := json.MarshalIndent(defaultConfig, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(path, data, 0644)
}

func copyTemplateConfig(targetPath, templatePath string) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	templateData, err := os.ReadFile(templatePath)
	if err != nil {
		return err
	}

	return os.WriteFile(targetPath, templateData, 0644)
}

// ReloadConfig 重新加载配置文件到内存，不触发模板合并。
// 用于保存配置后重新加载，避免 checkAndUpdateLLMConfig 把用户刚删的条目补回来。
func ReloadConfig() error {
	configPath := findConfigPath()
	data, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("读取配置文件失败: %w", err)
	}
	// 必须解析到全新的结构体再整体替换：json.Unmarshal 对非 nil map 是"合并"而非"重置"，
	// 直接解析进 GlobalLLMConfig 会让配置里已删除的模型继续留在内存 map 中（表现为删了还在）。
	var fresh LLMConfig
	if err := json.Unmarshal(data, &fresh); err != nil {
		return fmt.Errorf("解析配置文件失败: %w", err)
	}
	normalizeTaskDefaults(&fresh.YaraFlow)
	GlobalLLMConfig = fresh
	// 递增配置代数：让各 Provider 缓存的旧实例（含旧 base_url / api_key 等）随之失效，
	// 下次调用即按新配置重建，避免热重载后仍用旧凭证。
	configGeneration.Add(1)
	logger.Info("LLM Config reloaded (without template merge)")
	return nil
}

// modelPersistMu 串行化"运行期修正参数回写配置"，避免并发请求同时改写同一文件。
var modelPersistMu sync.Mutex

// persistModelField 把运行期学到的修正写回模型配置并热重载。
// 典型场景：模型"始终思考"被自动改成 low、某模型不接受 thinking/temperature 参数。
// 回写后下次启动或重载直接使用正确参数，不再先失败一次再兜底。
func persistModelField(modelName, field string, value any) {
	if modelName == "" {
		return
	}

	modelPersistMu.Lock()
	defer modelPersistMu.Unlock()

	configPath := findConfigPath()
	data, err := os.ReadFile(configPath)
	if err != nil {
		logger.Sugar.Warnw("[LLM] 回写模型参数失败（读取配置）", "model", modelName, "field", field, "error", err)
		return
	}
	var full map[string]any
	if err := json.Unmarshal(data, &full); err != nil {
		logger.Sugar.Warnw("[LLM] 回写模型参数失败（解析配置）", "model", modelName, "field", field, "error", err)
		return
	}
	yara, ok := full["yara_flow"].(map[string]any)
	if !ok {
		return
	}
	models, ok := yara["models"].(map[string]any)
	if !ok {
		return
	}
	entry, ok := models[modelName].(map[string]any)
	if !ok {
		logger.Sugar.Warnw("[LLM] 回写模型参数跳过：配置中找不到该模型", "model", modelName, "field", field)
		return
	}
	if fmt.Sprint(entry[field]) == fmt.Sprint(value) {
		return
	}
	entry[field] = value
	models[modelName] = entry

	out, err := json.MarshalIndent(full, "", "  ")
	if err != nil {
		logger.Sugar.Warnw("[LLM] 回写模型参数失败（序列化）", "model", modelName, "field", field, "error", err)
		return
	}
	if err := os.WriteFile(configPath, out, 0644); err != nil {
		logger.Sugar.Warnw("[LLM] 回写模型参数失败（写入）", "model", modelName, "field", field, "error", err)
		return
	}
	logger.Sugar.Infow("[LLM] 已把修正后的参数回写配置", "model", modelName, "field", field, "value", value)

	// 内存配置与 Provider 缓存同步；失败不影响本次调用（本次已完成运行期修正）。
	if err := ReloadConfig(); err != nil {
		logger.Sugar.Warnw("[LLM] 参数回写后热重载失败", "error", err)
	}
}

// configPathOverride 仅供测试指定临时配置文件；生产环境始终使用仓库共享 local_data。
var configPathOverride string

// findConfigPath 返回仓库共享的 local_data/lunar_config.json 路径。
func findConfigPath() string {
	if configPathOverride != "" {
		return configPathOverride
	}
	return paths.Shared("lunar_config.json")
}

// SaveYaraFlowConfig 保存 YaraFlow 配置（仅更新 yara_flow 部分，保留其他字段）
func SaveYaraFlowConfig(update map[string]any) error {
	configPath := findConfigPath()

	var fullConfig map[string]any
	if data, err := os.ReadFile(configPath); err == nil {
		json.Unmarshal(data, &fullConfig)
	}
	if fullConfig == nil {
		fullConfig = make(map[string]any)
	}

	fullConfig["yara_flow"] = update

	newData, err := json.MarshalIndent(fullConfig, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化配置失败: %w", err)
	}

	// 首次写入（或目录被清理）时确保父目录存在
	if err := os.MkdirAll(filepath.Dir(configPath), 0755); err != nil {
		return fmt.Errorf("创建配置目录失败: %w", err)
	}

	if err := os.WriteFile(configPath, newData, 0644); err != nil {
		return fmt.Errorf("写入配置文件失败: %w", err)
	}

	logger.Sugar.Infow("[LLM配置] 配置已保存", "path", configPath)
	return nil
}

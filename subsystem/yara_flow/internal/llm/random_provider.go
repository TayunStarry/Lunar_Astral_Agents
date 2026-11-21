package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/logger"
)

// estimateRequestTokens 粗估一次请求的 token 数。
// 中文（非 ASCII）按 1 字 ≈ 1 token，英文/符号按 4 字符 ≈ 1 token：
// 之前统一按 2 字符/token 会把 9k 中文估成 4.5k，8k 窗口的小模型照样被放进去撞 400。
// 只用于降级链里跳过装不下的模型，不参与计费。
func estimateRequestTokens(messages []ChatMessage, tools []ToolDefinition) int {
	total := 100
	text := func(s string) int {
		cjk, other := 0, 0
		for _, r := range s {
			if r > 127 {
				cjk++
			} else {
				other++
			}
		}
		return cjk + (other+3)/4
	}
	for _, m := range messages {
		total += text(m.Content)
		for _, tc := range m.ToolCalls {
			total += text(tc.Function.Name) + text(tc.Function.Arguments)
		}
	}
	if len(tools) > 0 {
		if raw, err := json.Marshal(tools); err == nil {
			total += text(string(raw))
		}
	}
	return total
}

// requestNeedsMedia 判断这次请求是否带音频/图片/视频内容段。
func requestNeedsMedia(messages []ChatMessage) bool {
	for _, m := range messages {
		for _, part := range m.Parts {
			switch part.Type {
			case "image_url", "input_audio", "input_video":
				return true
			}
		}
	}
	return false
}

// modelDeclaresMultimodal 判断模型是否显式声明了多模态输入能力。
// 能力用声明说话，没写就当未知（不据此拒绝）。
func modelDeclaresMultimodal(cfg *ModelConfig) bool {
	if cfg == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(cfg.ModelType), "multimodal") {
		return true
	}
	return strings.TrimSpace(cfg.MmprojPath) != ""
}

type RandomModelProvider struct {
	taskType  string
	mu        sync.Mutex
	providers map[string]LLMProvider
	cfgGen    int64  // 上次构建缓存时的配置代数；与当前代数不符则清空缓存
	modelKey  string // 非空时只使用这一个模型，忽略任务池选择策略
}

func NewRandomModelProvider(taskType string) *RandomModelProvider {
	return &RandomModelProvider{
		taskType:  taskType,
		providers: make(map[string]LLMProvider),
	}
}

// NewSingleModelProvider 用指定模型键创建提供者，模型池的选择策略不再生效。
// 供记忆重跑这类需要多个进程分别使用不同模型的离线任务。
func NewSingleModelProvider(taskType, modelKey string) *RandomModelProvider {
	return &RandomModelProvider{
		taskType:  taskType,
		providers: make(map[string]LLMProvider),
		modelKey:  modelKey,
	}
}

func (p *RandomModelProvider) Chat(messages []ChatMessage) (string, error) {
	resp, err := p.ChatEx(messages)
	if err != nil {
		return "", err
	}
	return resp.Content, nil
}

// ChatEx 返回包含 Token 用量和速度指标的完整响应
// 失败时自动尝试模型列表中的下一个模型，直到成功或全部失败
func (p *RandomModelProvider) ChatEx(messages []ChatMessage) (*ChatResponse, error) {
	return p.ChatExCtx(context.Background(), messages)
}

// ChatExCtx 是 ChatEx 的 context 版本：取消后立即停止尝试后续模型。
func (p *RandomModelProvider) ChatExCtx(ctx context.Context, messages []ChatMessage) (*ChatResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	modelList, taskCfg, err := getTaskModelList(p.taskType)
	if err != nil {
		return nil, err
	}
	if p.modelKey != "" {
		modelList = []string{p.modelKey}
	}
	if len(modelList) == 0 {
		return nil, fmt.Errorf("task %s 没有配置任何模型", p.taskType)
	}

	// 按任务配置的选择策略排序候选模型（first 保序优先首个 / random 打乱 / balance 最少使用优先），
	// 再依次尝试，失败自动降级到下一个。策略为 first 时不得打乱，否则"优先第一个"形同虚设。
	ordered := orderModelList(modelList, taskCfg.SelectionStrategy)
	// 媒体请求优先只发给显式声明多模态的模型：
	// 池里一个都没声明时（老配置/云模型没写 model_type），保持原顺序，不凭猜测拒绝。
	needMedia := requestNeedsMedia(messages)
	mediaCapable := false
	if needMedia {
		for _, name := range ordered {
			if cfg, _ := getModelByName(name, taskCfg); modelDeclaresMultimodal(cfg) {
				mediaCapable = true
				break
			}
		}
	}

	// 调试日志：输出模型列表和排序结果
	if len(ordered) > 1 {
		logger.Sugar.Debugw("[LLM] 模型选择",
			"task", p.taskType,
			"strategy", taskCfg.SelectionStrategy,
			"original_list", modelList,
			"ordered_list", ordered)
	}

	var lastErr error
	// 同一个实际模型可能在 model_list 里以别名/不同大小写出现多次；
	// 解析后按 provider+model_identifier 去重，避免对同一个模型连续撞两次限流。
	tried := make(map[string]bool, len(ordered))
	for _, modelName := range ordered {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		modelCfg, apiProvider := getModelByName(modelName, taskCfg)
		if apiProvider == nil {
			lastErr = fmt.Errorf("模型 %s 的 API 提供商未找到 (task=%s)", modelName, p.taskType)
			logger.Sugar.Warnw("[LLM] 模型配置缺失，跳过", "model", modelName, "task", p.taskType)
			continue
		}
		key := apiProvider.Name + ":" + modelCfg.ModelIdentifier
		if tried[key] {
			logger.Sugar.Debugw("[LLM] 模型池内同一模型的别名，跳过重复尝试",
				"model", modelName, "task", p.taskType, "resolved", key)
			continue
		}
		tried[key] = true

		if needMedia && mediaCapable && !modelDeclaresMultimodal(modelCfg) {
			lastErr = fmt.Errorf("模型 %s 没有声明多模态能力，跳过媒体请求", modelName)
			logger.Sugar.Infow("[LLM] 请求含媒体，跳过未声明多模态的模型",
				"model", modelName, "task", p.taskType, "model_type", modelCfg.ModelType)
			continue
		}

		// 上下文装不下的兜底模型直接跳过：这类模型往往是小窗口本地模型，
		// 请求一超就被 400，既浪费时间又会把"规划失败"甩给业务层。
		if modelCfg.ContextWindow > 0 {
			need := estimateRequestTokens(messages, nil)
			if need*11/10 > modelCfg.ContextWindow {
				lastErr = fmt.Errorf("模型 %s 的上下文窗口 %d 装不下本次请求（约 %d token）", modelName, modelCfg.ContextWindow, need)
				logger.Sugar.Warnw("[LLM] 上下文装不下，跳过该模型",
					"model", modelName, "task", p.taskType, "context_window", modelCfg.ContextWindow, "need_tokens", need)
				continue
			}
		}

		provider := p.getOrCreateProvider(modelCfg, apiProvider)
		response, err := ChatExWithContext(ctx, provider, messages)
		if err != nil {
			logger.Sugar.Warnw("[LLM] 模型调用失败，尝试下一个", "model", modelName, "task", p.taskType, "error", err)
			lastErr = err
			continue
		}

		response.Model = modelName
		recordModelUsage(modelName)
		logger.Sugar.Debugw("[LLM] 模型调用成功",
			"model", modelName,
			"task", p.taskType,
			"tokens_per_second", fmt.Sprintf("%.1f", response.TokensPerSecond),
			"latency_ms", response.LatencyMs)
		return response, nil
	}

	return nil, fmt.Errorf("task %s 所有 %d 个模型均调用失败: %w", p.taskType, len(ordered), lastErr)
}

// ChatWithTools 实现 ToolCallingProvider，按任务选择策略排序后逐个尝试底层 Provider，
// 某个模型失败则降级到下一个，直到成功或全部失败。
func (p *RandomModelProvider) ChatWithTools(messages []ChatMessage, tools []ToolDefinition) (*ToolCallResponse, error) {
	return p.ChatWithToolsCtx(context.Background(), messages, tools)
}

// ChatWithToolsCtx 是 ChatWithTools 的 context 版本：取消后立即停止尝试后续模型。
func (p *RandomModelProvider) ChatWithToolsCtx(ctx context.Context, messages []ChatMessage, tools []ToolDefinition) (*ToolCallResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	modelList, taskCfg, err := getTaskModelList(p.taskType)
	if err != nil {
		return nil, err
	}
	if len(modelList) == 0 {
		return nil, fmt.Errorf("task %s 没有配置任何模型", p.taskType)
	}

	ordered := orderModelList(modelList, taskCfg.SelectionStrategy)

	var lastErr error
	tried := make(map[string]bool, len(ordered))
	for _, modelName := range ordered {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		modelCfg, apiProvider := getModelByName(modelName, taskCfg)
		if apiProvider == nil {
			lastErr = fmt.Errorf("模型 %s 的 API 提供商未找到 (task=%s)", modelName, p.taskType)
			logger.Sugar.Warnw("[LLM] 模型配置缺失，跳过", "model", modelName, "task", p.taskType)
			continue
		}
		key := apiProvider.Name + ":" + modelCfg.ModelIdentifier
		if tried[key] {
			logger.Sugar.Debugw("[LLM] 模型池内同一模型的别名，跳过重复尝试",
				"model", modelName, "task", p.taskType, "resolved", key)
			continue
		}
		tried[key] = true

		if modelCfg.ContextWindow > 0 {
			need := estimateRequestTokens(messages, tools)
			if need*11/10 > modelCfg.ContextWindow {
				lastErr = fmt.Errorf("模型 %s 的上下文窗口 %d 装不下本次请求（约 %d token）", modelName, modelCfg.ContextWindow, need)
				logger.Sugar.Warnw("[LLM] 上下文装不下，跳过该模型",
					"model", modelName, "task", p.taskType, "context_window", modelCfg.ContextWindow, "need_tokens", need)
				continue
			}
		}

		provider := p.getOrCreateProvider(modelCfg, apiProvider)
		toolProvider, ok := provider.(ToolCallingProvider)
		if !ok {
			lastErr = fmt.Errorf("模型 %s 的 Provider 不支持原生 Function Calling (task=%s)", modelName, p.taskType)
			logger.Sugar.Warnw("[LLM] 模型不支持 Function Calling，尝试下一个", "model", modelName, "task", p.taskType)
			continue
		}

		response, err := ChatWithToolsWithContext(ctx, toolProvider, messages, tools)
		if err != nil {
			logger.Sugar.Warnw("[LLM] ChatWithTools 调用失败，尝试下一个",
				"model", modelName, "task", p.taskType, "fallback", "next_model", "error", err)
			lastErr = err
			continue
		}

		recordModelUsage(modelName)
		logger.Sugar.Debugw("[LLM] ChatWithTools 调用成功", "model", modelName, "task", p.taskType)
		return response, nil
	}

	return nil, fmt.Errorf("task %s 所有 %d 个模型均无法完成 Function Calling: %w", p.taskType, len(ordered), lastErr)
}

// ImageCaller 支持图像输入的 Provider（多模态视觉参考）
type ImageCaller interface {
	ChatWithImage(messages []ChatMessage, imageData []byte, userText string) (string, error)
}

// ChatWithImage 使用任务模型池做多模态决策：按选择策略排序后依次尝试支持图像输入的模型。
// 供电脑操作扩展使用——模型同时看到截图与 UI 树文本。
func (p *RandomModelProvider) ChatWithImage(messages []ChatMessage, imageData []byte, userText string) (string, error) {
	modelList, taskCfg, err := getTaskModelList(p.taskType)
	if err != nil {
		return "", err
	}
	if len(modelList) == 0 {
		return "", fmt.Errorf("task %s 没有配置任何模型", p.taskType)
	}

	ordered := orderModelList(modelList, taskCfg.SelectionStrategy)

	var lastErr error
	for _, modelName := range ordered {
		modelCfg, apiProvider := getModelByName(modelName, taskCfg)
		if apiProvider == nil {
			lastErr = fmt.Errorf("模型 %s 的 API 提供商未找到 (task=%s)", modelName, p.taskType)
			continue
		}

		provider := p.getOrCreateProvider(modelCfg, apiProvider)
		caller, ok := provider.(ImageCaller)
		if !ok {
			lastErr = fmt.Errorf("模型 %s 不支持图像输入，跳过 (task=%s)", modelName, p.taskType)
			logger.Sugar.Debugw("[LLM] 模型不支持图像输入，跳过", "model", modelName, "task", p.taskType)
			continue
		}

		response, err := caller.ChatWithImage(messages, imageData, userText)
		if err != nil {
			logger.Sugar.Warnw("[LLM] 多模态决策失败，尝试下一个", "model", modelName, "task", p.taskType, "error", err)
			lastErr = err
			continue
		}

		recordModelUsage(modelName)
		logger.Sugar.Debugw("[LLM] ChatWithImage 调用成功", "model", modelName, "task", p.taskType)
		return response, nil
	}

	return "", fmt.Errorf("task %s 所有 %d 个模型均无法完成图像决策: %w", p.taskType, len(ordered), lastErr)
}

// ChatWithImages 使用任务模型池做多轮视觉决策（方案1：一次携带最近多张截图）。
// 按选择策略排序后依次尝试支持多图像输入的模型；都不支持则报错，由上层判定失败。
func (p *RandomModelProvider) ChatWithImages(parts []VisionPart) (string, error) {
	modelList, taskCfg, err := getTaskModelList(p.taskType)
	if err != nil {
		return "", err
	}
	if len(modelList) == 0 {
		return "", fmt.Errorf("task %s 没有配置任何模型", p.taskType)
	}

	ordered := orderModelList(modelList, taskCfg.SelectionStrategy)

	var lastErr error
	for _, modelName := range ordered {
		modelCfg, apiProvider := getModelByName(modelName, taskCfg)
		if apiProvider == nil {
			lastErr = fmt.Errorf("模型 %s 的 API 提供商未找到 (task=%s)", modelName, p.taskType)
			continue
		}

		provider := p.getOrCreateProvider(modelCfg, apiProvider)
		caller, ok := provider.(MultiVisionCaller)
		if !ok {
			lastErr = fmt.Errorf("模型 %s 不支持多图输入，跳过 (task=%s)", modelName, p.taskType)
			continue
		}

		response, err := caller.ChatWithImages(parts)
		if err != nil {
			logger.Sugar.Warnw("[LLM] 多轮视觉决策失败，尝试下一个", "model", modelName, "task", p.taskType, "error", err)
			lastErr = err
			continue
		}

		recordModelUsage(modelName)
		logger.Sugar.Debugw("[LLM] ChatWithImages 调用成功", "model", modelName, "task", p.taskType)
		return response, nil
	}

	return "", fmt.Errorf("task %s 所有 %d 个模型均无法完成多图决策: %w", p.taskType, len(ordered), lastErr)
}

func (p *RandomModelProvider) getOrCreateProvider(modelCfg *ModelConfig, apiProvider *APIProvider) LLMProvider {
	key := apiProvider.Name + ":" + modelCfg.ModelIdentifier

	p.mu.Lock()
	defer p.mu.Unlock()

	// 配置热重载后（代数变化）清空旧实例，避免继续复用带旧 base_url / api_key 的 Provider。
	if gen := ConfigGeneration(); p.cfgGen != gen {
		p.providers = make(map[string]LLMProvider)
		p.cfgGen = gen
	}

	provider, ok := p.providers[key]
	if ok {
		return provider
	}

	temperature := float32(0.7)
	if modelCfg.Temperature != nil {
		temperature = *modelCfg.Temperature
	}

	// 模型级超时优先于提供商级超时；都没配就沿用提供商超时。
	// 不再维护"每个模型推荐多久"的内置表，避免替用户猜。
	timeout := apiProvider.Timeout
	if modelCfg.Timeout != nil && *modelCfg.Timeout > 0 {
		timeout = *modelCfg.Timeout
	}

	baseURL := apiProvider.BaseURL
	clientType := strings.ToLower(apiProvider.ClientType)
	if clientType == "local" {
		// 本地模型：按需拉起托管的 llama-server（不加载权重），请求时由路由服务自动加载
		if err := EnsureLocalServer(); err != nil {
			logger.Sugar.Warnw("[LLM] 本地模型服务启动失败", "error", err)
		} else if u := LocalServerBaseURL(); u != "" {
			baseURL = u
		}
		// 首次加载大模型可能很慢，本地调用统一放宽超时下限
		if timeout < 300 {
			timeout = 300
		}
	}

	providerCfg := ProviderConfig{
		BaseURL:           baseURL,
		APIKey:            apiProvider.APIKey,
		Model:             modelCfg.ModelIdentifier,
		ModelName:         modelCfg.Name,
		ProviderName:      apiProvider.Name,
		TaskType:          p.taskType,
		Temperature:       temperature,
		Timeout:           timeout,
		MaxRetries:        apiProvider.MaxRetry,
		RetryInterval:     apiProvider.RetryInterval,
		Thinking:          modelCfg.Thinking,
		UnsupportedParams: modelCfg.UnsupportedParams,
		IsLocal:           clientType == "local",
	}

	switch clientType {
	case "anthropic":
		provider = NewAnthropicProvider(providerCfg)
	case "local":
		// 本地模型通过 llama-server 提供 OpenAI 兼容 API
		// 使用与 OpenAI 相同的 Provider 实现
		provider = NewOpenAIProvider(providerCfg)
	default:
		provider = NewOpenAIProvider(providerCfg)
	}

	p.providers[key] = provider
	return provider
}

// getTaskModelList 获取指定任务的完整模型列表和任务配置
// 返回: 模型名称列表、任务配置、错误
func getTaskModelList(taskType string) ([]string, *TaskConfig, error) {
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
	case "memory":
		// 记忆抽取不再单独建池，统一走工具调用池。
		taskConfig = GlobalLLMConfig.YaraFlow.ModelTaskConfig.ToolUse
	default:
		taskConfig = GlobalLLMConfig.YaraFlow.ModelTaskConfig.Replyer
	}

	if len(taskConfig.ModelList) == 0 {
		return nil, nil, fmt.Errorf("task %s 没有配置模型列表", taskType)
	}

	return taskConfig.ModelList, &taskConfig, nil
}

// HasTaskModels 判断指定任务池是否有"真的能用"的模型：
// 列表非空，且至少一个模型在 models 表里能找到（provider 也要能找到）。
// 只写了一个不存在/没配 provider 的模型名，等同于没有模型——办公/心灵据此关闭。
func HasTaskModels(taskType string) bool {
	list, taskCfg, err := getTaskModelList(taskType)
	if err != nil || len(list) == 0 {
		return false
	}
	for _, name := range list {
		if cfg, provider := getModelByName(name, taskCfg); cfg != nil && provider != nil {
			return true
		}
	}
	return false
}

// getModelByName 根据模型名称查找模型配置和 API 提供商。
// 先按配置键精确匹配；找不到时再按不区分大小写匹配键 / model_identifier，
// 避免 model_list 里残留的旧写法（如 glm-4.7-flash 与 GLM-4.7-Flash）被当成"配置缺失"跳过。
func getModelByName(modelName string, taskCfg *TaskConfig) (*ModelConfig, *APIProvider) {
	name := strings.TrimSpace(modelName)
	modelEntry, exists := GlobalLLMConfig.YaraFlow.Models[name]
	if !exists {
		for key, entry := range GlobalLLMConfig.YaraFlow.Models {
			if strings.EqualFold(strings.TrimSpace(key), name) {
				modelEntry, exists = entry, true
				logger.Sugar.Debugw("[LLM] 模型名按大小写匹配", "requested", modelName, "resolved", key)
				break
			}
		}
	}
	if !exists {
		for key, entry := range GlobalLLMConfig.YaraFlow.Models {
			cfg := parseModelConfig(entry, taskCfg)
			if cfg.ModelIdentifier != "" && strings.EqualFold(cfg.ModelIdentifier, name) {
				modelEntry, exists = entry, true
				logger.Sugar.Debugw("[LLM] 模型名按 model_identifier 匹配", "requested", modelName, "resolved", key)
				break
			}
		}
	}
	if !exists {
		return nil, nil
	}

	modelCfg := parseModelConfig(modelEntry, taskCfg)
	provider := findProviderByName(GlobalLLMConfig.YaraFlow.APIProviders, modelCfg.APIProvider)
	return modelCfg, provider
}

// shuffleStrings 随机打乱字符串切片顺序
func shuffleStrings(s []string) {
	// Fisher-Yates shuffle
	for i := len(s) - 1; i > 0; i-- {
		j := rand.Intn(i + 1)
		s[i], s[j] = s[j], s[i]
	}
}

// 包初始化时设置随机种子
func init() {
	rand.Seed(time.Now().UnixNano())
}

type RandomVisionProvider struct {
	taskType  string
	mu        sync.Mutex
	providers map[string]VisionProvider
	cfgGen    int64 // 上次构建缓存时的配置代数；与当前代数不符则清空缓存
}

func NewRandomVisionProvider(taskType string) *RandomVisionProvider {
	return &RandomVisionProvider{
		taskType:  taskType,
		providers: make(map[string]VisionProvider),
	}
}

func (p *RandomVisionProvider) AnalyzeImage(imageData []byte, visionRules string) (string, error) {
	modelList, taskCfg, err := getTaskModelList(p.taskType)
	if err != nil {
		return "", err
	}
	if len(modelList) == 0 {
		return "", fmt.Errorf("task %s 没有配置任何模型", p.taskType)
	}

	ordered := orderModelList(modelList, taskCfg.SelectionStrategy)

	var lastErr error
	for _, modelName := range ordered {
		modelCfg, apiProvider := getModelByName(modelName, taskCfg)
		if apiProvider == nil {
			lastErr = fmt.Errorf("模型 %s 的 API 提供商未找到 (task=%s)", modelName, p.taskType)
			logger.Sugar.Warnw("[VLM] 模型配置缺失，跳过", "model", modelName, "task", p.taskType)
			continue
		}

		provider := p.getOrCreateVisionProvider(modelCfg, apiProvider, taskCfg.MaxTokens)
		response, err := provider.AnalyzeImage(imageData, visionRules)
		if err != nil {
			logger.Sugar.Warnw("[VLM] 模型调用失败，尝试下一个", "model", modelName, "task", p.taskType, "error", err)
			lastErr = err
			continue
		}

		logger.Sugar.Debugw("[VLM] 模型调用成功", "model", modelName)
		return response, nil
	}

	return "", fmt.Errorf("task %s 所有 %d 个模型均调用失败: %w", p.taskType, len(ordered), lastErr)
}

func (p *RandomVisionProvider) AnalyzeImages(imageData [][]byte, visionRules string) (string, error) {
	return p.analyzeImages(imageData, visionRules, true)
}

// AnalyzeImagesWithPrompt 自定义提示词分析多张独立图片（不追加"动图连续帧"假设）
func (p *RandomVisionProvider) AnalyzeImagesWithPrompt(imageData [][]byte, prompt string) (string, error) {
	return p.analyzeImages(imageData, prompt, false)
}

func (p *RandomVisionProvider) analyzeImages(imageData [][]byte, prompt string, assumeAnimation bool) (string, error) {
	modelList, taskCfg, err := getTaskModelList(p.taskType)
	if err != nil {
		return "", err
	}
	if len(modelList) == 0 {
		return "", fmt.Errorf("task %s 没有配置任何模型", p.taskType)
	}

	ordered := orderModelList(modelList, taskCfg.SelectionStrategy)

	var lastErr error
	for _, modelName := range ordered {
		modelCfg, apiProvider := getModelByName(modelName, taskCfg)
		if apiProvider == nil {
			lastErr = fmt.Errorf("模型 %s 的 API 提供商未找到 (task=%s)", modelName, p.taskType)
			logger.Sugar.Warnw("[VLM] 模型配置缺失，跳过", "model", modelName, "task", p.taskType)
			continue
		}

		provider := p.getOrCreateVisionProvider(modelCfg, apiProvider, taskCfg.MaxTokens)
		var response string
		if assumeAnimation {
			response, err = provider.AnalyzeImages(imageData, prompt)
		} else {
			response, err = provider.AnalyzeImagesWithPrompt(imageData, prompt)
		}
		if err != nil {
			logger.Sugar.Warnw("[VLM] 模型调用失败，尝试下一个", "model", modelName, "task", p.taskType, "error", err)
			lastErr = err
			continue
		}

		logger.Sugar.Debugw("[VLM] 模型调用成功", "model", modelName, "images", len(imageData))
		return response, nil
	}

	return "", fmt.Errorf("task %s 所有 %d 个模型均调用失败: %w", p.taskType, len(ordered), lastErr)
}

func (p *RandomVisionProvider) DescribeImage(imageData []byte, prompt string) (string, error) {
	modelList, taskCfg, err := getTaskModelList(p.taskType)
	if err != nil {
		return "", err
	}
	if len(modelList) == 0 {
		return "", fmt.Errorf("task %s 没有配置任何模型", p.taskType)
	}

	ordered := orderModelList(modelList, taskCfg.SelectionStrategy)

	var lastErr error
	for _, modelName := range ordered {
		modelCfg, apiProvider := getModelByName(modelName, taskCfg)
		if apiProvider == nil {
			lastErr = fmt.Errorf("模型 %s 的 API 提供商未找到 (task=%s)", modelName, p.taskType)
			logger.Sugar.Warnw("[VLM] 模型配置缺失，跳过", "model", modelName, "task", p.taskType)
			continue
		}

		provider := p.getOrCreateVisionProvider(modelCfg, apiProvider, taskCfg.MaxTokens)
		response, err := provider.DescribeImage(imageData, prompt)
		if err != nil {
			logger.Sugar.Warnw("[VLM] 模型调用失败，尝试下一个", "model", modelName, "task", p.taskType, "error", err)
			lastErr = err
			continue
		}

		logger.Sugar.Debugw("[VLM] 模型调用成功", "model", modelName)
		return response, nil
	}

	return "", fmt.Errorf("task %s 所有 %d 个模型均调用失败: %w", p.taskType, len(ordered), lastErr)
}

// getOrCreateVisionProvider 获取或创建指定模型的 VisionProvider（maxTokens 来自任务池配置）
func (p *RandomVisionProvider) getOrCreateVisionProvider(modelCfg *ModelConfig, apiProvider *APIProvider, maxTokens int) VisionProvider {
	key := fmt.Sprintf("%s:%s:%d", apiProvider.Name, modelCfg.ModelIdentifier, maxTokens)

	p.mu.Lock()
	defer p.mu.Unlock()

	// 配置热重载后（代数变化）清空旧实例，避免继续复用带旧 base_url / api_key 的 Provider。
	if gen := ConfigGeneration(); p.cfgGen != gen {
		p.providers = make(map[string]VisionProvider)
		p.cfgGen = gen
	}

	provider, ok := p.providers[key]
	if ok {
		return provider
	}

	// Vision 模型响应较慢，多帧动图还会一次喂多张，兜底抬到至少 180 秒，
	// 避免 API 端偶尔慢响应就被判超时，进而触发整轮重试与降级
	visionTimeout := apiProvider.Timeout
	if visionTimeout < 180 {
		visionTimeout = 180
	}
	baseURL := apiProvider.BaseURL
	if strings.EqualFold(apiProvider.ClientType, "local") {
		if err := EnsureLocalServer(); err != nil {
			logger.Sugar.Warnw("[VLM] 本地模型服务启动失败", "error", err)
		} else if u := LocalServerBaseURL(); u != "" {
			baseURL = u
		}
		if visionTimeout < 300 {
			visionTimeout = 300
		}
	}
	provider = NewOpenAIVisionProvider(VisionConfig{
		BaseURL:      baseURL,
		APIKey:       apiProvider.APIKey,
		Model:        modelCfg.ModelIdentifier,
		ModelName:    modelCfg.Name,
		ProviderName: apiProvider.Name,
		TaskType:     p.taskType,
		Timeout:      visionTimeout,
		MaxRetries:   apiProvider.MaxRetry,
		MaxTokens:    maxTokens,
	})
	p.providers[key] = provider
	return provider
}

// orderModelList 根据选择策略对模型列表排序
// "random": 随机打乱
// "balance": 按使用次数升序排列（最少使用优先）
// 其他（包括未设置或 "first"）：保持原顺序（先配置的先尝试，失败后降级到下一个）
func orderModelList(modelList []string, strategy string) []string {
	ordered := make([]string, len(modelList))
	copy(ordered, modelList)

	switch strings.ToLower(strings.TrimSpace(strategy)) {
	case "random":
		shuffleStrings(ordered)
	case "balance":
		modelUsageMu.Lock()
		sort.SliceStable(ordered, func(i, j int) bool {
			return modelUsageCounts[ordered[i]] < modelUsageCounts[ordered[j]]
		})
		modelUsageMu.Unlock()
	default:
		// "first" 或未设置：保持原顺序，不洗牌
	}

	return ordered
}

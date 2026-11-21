package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/metrics"
	"YaraFlow/internal/paths"
	"YaraFlow/internal/tracing"
)

// ErrToolCallsProtocol 表示服务端 finish_reason=tool_calls，但没有可解析的工具调用。
// 这类响应不能当正常空回复处理，必须让上层重试或换模型。
var ErrToolCallsProtocol = errors.New("tool_calls 协议异常")

type OpenAIProvider struct {
	config ProviderConfig
	client *http.Client
	cb     *CircuitBreaker // per-provider 熔断器
	ctx    context.Context // 可选的请求上下文，用于取消传播
	ctxMu  sync.Mutex      // 保护 ctx 的并发访问

	// 运行期探测到的"当前模型不支持的请求参数"（如 temperature）。
	// 命中一次后永久省略该参数，避免每次调用都因同一个参数被 API 拒绝。
	paramMu     sync.Mutex
	unsupported map[string]bool
	// forceThinking 运行期发现"模型始终思考、不支持关闭"（智谱 1210）后置位，
	// 之后的请求不再下发 disabled，避免同一个模型每次调用都失败。
	forceThinking bool
}

type OpenAIRequest struct {
	Model           string           `json:"model"`
	Messages        []ChatMessage    `json:"messages"`
	Temperature     *float32         `json:"temperature,omitempty"`
	Stream          bool             `json:"stream,omitempty"`
	Tools           []ToolDefinition `json:"tools,omitempty"`
	ToolChoice      string           `json:"tool_choice,omitempty"`      // "auto", "none", "required"
	Thinking        any      `json:"thinking,omitempty"`         // 深度思考控制，见 thinkingParam()
	ReasoningEffort string           `json:"reasoning_effort,omitempty"` // 思考强度 low/high/max，见 reasoningEffortParam()
}

type OpenAIResponse struct {
	Choices []Choice  `json:"choices"`
	Usage   *Usage    `json:"usage,omitempty"`
	Error   *APIError `json:"error,omitempty"`
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
	// 前缀缓存命中（DeepSeek 原生字段）。用指针区分「未上报」与「上报 0」，
	// 未上报的调用不参与命中率统计。
	PromptCacheHitTokens  *int `json:"prompt_cache_hit_tokens,omitempty"`
	PromptCacheMissTokens *int `json:"prompt_cache_miss_tokens,omitempty"`
	// OpenAI / Azure / 智谱等兼容字段：prompt_tokens_details.cached_tokens。
	PromptTokensDetails *PromptTokenDetails `json:"prompt_tokens_details,omitempty"`
}

type PromptTokenDetails struct {
	CachedTokens *int `json:"cached_tokens"`
}

// CachedPromptTokens 统一取缓存命中数：优先 DeepSeek 原生字段，回退 OpenAI 兼容字段。
// 第二个返回值表示服务端是否真的上报了缓存字段；false 时调用方不应把本次计入命中率。
func (u *Usage) CachedPromptTokens() (int, bool) {
	if u == nil {
		return 0, false
	}
	if u.PromptCacheHitTokens != nil {
		return *u.PromptCacheHitTokens, true
	}
	if u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedTokens != nil {
		return *u.PromptTokensDetails.CachedTokens, true
	}
	return 0, false
}

type Choice struct {
	Message      MessageData `json:"message"`
	Delta        MessageData `json:"delta,omitempty"`
	FinishReason string      `json:"finish_reason,omitempty"`
}

type MessageData struct {
	Role             string     `json:"role"`
	Content          string     `json:"content"`
	ReasoningContent string     `json:"reasoning_content,omitempty"` // 思考型模型的推理内容（如 DeepSeek reasoner）
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
}

type APIError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	// Code 允许字符串或数字：不同服务商返回类型不一致（OpenAI 多为 string，llama-server 为 500）
	Code any `json:"code"`
}

// UnmarshalJSON 兼容两种错误体：标准对象 {"message":...} 与纯字符串 "错误信息"。
func (e *APIError) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err == nil {
			e.Message = s
			return nil
		}
	}
	type alias APIError
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		// 结构完全不符合预期时，原样保留错误文本，避免把真正的服务端错误吞掉
		e.Message = string(data)
		return nil
	}
	*e = APIError(a)
	return nil
}

func NewOpenAIProvider(config ProviderConfig) *OpenAIProvider {
	cbName := config.ProviderName + ":" + config.Model
	cb := NewNamedCircuitBreaker(cbName, DefaultCircuitBreakerConfig())
	RegisterCircuitBreaker(cbName, cb)
	unsupported := make(map[string]bool, len(config.UnsupportedParams))
	for _, name := range config.UnsupportedParams {
		if name != "" {
			unsupported[name] = true
		}
	}
	return &OpenAIProvider{
		config:      config,
		client:      NewPooledClient(time.Duration(config.Timeout) * time.Second),
		cb:          cb,
		unsupported: unsupported,
	}
}

func (p *OpenAIProvider) Chat(messages []ChatMessage) (string, error) {
	resp, err := p.ChatEx(messages)
	if err != nil {
		return "", err
	}
	return resp.Content, nil
}

// ChatEx 返回包含 Token 用量和速度指标的完整响应
func (p *OpenAIProvider) ChatEx(messages []ChatMessage) (*ChatResponse, error) {
	return p.ChatExCtx(p.getCtx(), messages)
}

// ChatExCtx 是 ChatEx 的 context 版本：取消/超时直接中断底层 HTTP 请求。
func (p *OpenAIProvider) ChatExCtx(ctx context.Context, messages []ChatMessage) (*ChatResponse, error) {
	if ctx == nil {
		ctx = p.getCtx()
	}
	// 分布式追踪：LLM 调用 Span
	_, span := tracing.StartSpan(ctx, "llm.chat", tracing.SpanKindClient)
	span.SetAttr("model", p.config.Model)
	span.SetAttr("provider", p.config.ProviderName)
	span.SetAttr("message_count", fmt.Sprintf("%d", len(messages)))
	defer span.End()

	if err := p.cb.Allow(); err != nil {
		span.RecordError(err)
		logger.Sugar.Warnw("[LLM] 熔断器拒绝请求", "model", p.config.Model, "error", err)
		return nil, err
	}

	// 多模态消息按 provider 形态改写：本地保留 file://，远端内联为 base64。
	adapted, err := p.adaptMessagesForProvider(messages)
	if err != nil {
		logger.Sugar.Warnw("[LLM] 本地媒体内联失败", "model", p.config.Model, "error", err)
		p.cb.RecordFailure()
		return nil, err
	}
	messages = adapted

	var lastErr error
	// 参数降级只允许一次：`i--` 不占用重试次数，若降级后仍然失败必须立刻返回换模型，
	// 否则同一组参数可能被反复改写、反复请求，形成无上限重试。
	paramDegradeRetried := false

	backoff := time.Duration(p.config.RetryInterval) * time.Second
	if backoff <= 0 {
		backoff = time.Second
	}

	for i := 0; i <= p.config.MaxRetries; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		response, err := p.doChatEx(ctx, messages)
		if err == nil {
			p.cb.RecordSuccess()
			return response, nil
		}

		// 参数不被支持：省略该参数后立即重发，不占用重试次数也不等待退避
		if action := p.degradeUnsupportedParam(err); action != paramDegradeNone {
			if action == paramDegradeRetry {
				if paramDegradeRetried {
					logger.Sugar.Warnw("[LLM] 参数降级后仍失败，切换模型",
						"model", p.config.Model, "provider", p.config.ProviderName, "error", err.Error())
					p.cb.RecordFailure()
					return nil, fmt.Errorf("参数降级后仍失败: %w", err)
				}
				paramDegradeRetried = true
				i--
				continue
			}
			p.cb.RecordFailure()
			return nil, fmt.Errorf("模型不支持请求参数: %w", err)
		}
		// 内容安全拦截（智谱 1301 / HTTP 400 + 敏感内容）：重试同一提示基本无效，跳过退避直接切模型。
		if isContentSafetyError(err) {
			logger.Sugar.Warnw("[LLM] 内容安全拦截，不重试，直接切换",
				"model", p.config.Model, "provider", p.config.ProviderName, "attempt", i+1, "error", err.Error())
			p.cb.RecordFailureRetryable()
			return nil, err
		}
		// 请求体格式被服务端拒绝（如智谱 1214 input_audio 格式错误）：重试注定同样失败，
		// 立即返回让上层换下一个模型，不要白白阻塞 RetryInterval×MaxRetries。
		if isRequestFormatError(err) {
			logger.Sugar.Warnw("[LLM] 请求格式不被接受，跳过重试",
				"model", p.config.Model, "provider", p.config.ProviderName, "attempt", i+1, "error", err.Error())
			p.cb.RecordFailure()
			return nil, err
		}
		// 额度耗尽：重试不会恢复，立即返回让上层切换模型
		if isQuotaExhaustedError(err) {
			p.cb.RecordFailure()
			return nil, err
		}
		// 限流（429 / 智谱 1302 并发 / 1305 配额）：服务端已经明确拒绝，
		// 原地等待只是白等；直接返回错误，让上层模型池立刻切下一个模型。
		if isModelBusyError(err) {
			kind := modelBusyCategory(err)
			logger.Sugar.Warnw("[LLM] "+kind+"，不重试，直接切换下一个模型",
				"kind", kind,
				"model", p.config.Model, "provider", p.config.ProviderName, "attempt", i+1, "error", err.Error())
			p.cb.RecordFailureRetryable()
			return nil, err
		}

		lastErr = err
		logger.Sugar.Debugw("[LLM] 尝试失败", "attempt", i+1, "max_retries", p.config.MaxRetries+1, "model", p.config.Model, "error", err.Error())

		if i < p.config.MaxRetries {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff):
			}
		}
	}

	// 所有重试都失败，记录熔断器失败
	if IsRetryableError(lastErr) {
		p.cb.RecordFailureRetryable()
	} else {
		p.cb.RecordFailure()
	}
	return nil, fmt.Errorf("failed after %d attempts: %w", p.config.MaxRetries+1, lastErr)
}

// doChatEx 执行单次 LLM 请求，返回包含性能指标的完整响应
func (p *OpenAIProvider) doChatEx(ctx context.Context, messages []ChatMessage) (*ChatResponse, error) {
	reqBody := OpenAIRequest{
		Model:           p.config.Model,
		Messages:        messages,
		Temperature:     p.temperatureParam(),
		Thinking:        p.thinkingParam(),
		ReasoningEffort: p.reasoningEffortParam(),
	}

	data, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}

	if ctx == nil {
		ctx = p.getCtx()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.config.BaseURL+"/chat/completions", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")

	apiKey := p.config.APIKey
	if apiKey != "" && !hasBearerPrefix(apiKey) {
		apiKey = "Bearer " + apiKey
	}
	req.Header.Set("Authorization", apiKey)

	startTime := time.Now()
	resp, err := p.client.Do(req)
	latency := time.Since(startTime).Milliseconds()
	if err != nil {
		if p.config.ModelName != "" {
			GlobalStats.Record(p.config.ModelName, p.config.ProviderName, p.config.TaskType, 0, 0, latency, 0, false)
		}
		metrics.RecordLLMCall(false, 0, 0, float64(latency))
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		if p.config.ModelName != "" {
			GlobalStats.Record(p.config.ModelName, p.config.ProviderName, p.config.TaskType, 0, 0, latency, 0, false)
		}
		metrics.RecordLLMCall(false, 0, 0, float64(latency))
		return nil, err
	}

	var response OpenAIResponse
	if err := json.Unmarshal(body, &response); err != nil {
		if p.config.ModelName != "" {
			GlobalStats.Record(p.config.ModelName, p.config.ProviderName, p.config.TaskType, 0, 0, latency, 0, false)
		}
		metrics.RecordLLMCall(false, 0, 0, float64(latency))
		return nil, fmt.Errorf("failed to parse response: %w, response: %s", err, string(body))
	}

	if response.Error != nil {
		if p.config.ModelName != "" {
			GlobalStats.Record(p.config.ModelName, p.config.ProviderName, p.config.TaskType, 0, 0, latency, 0, false)
		}
		metrics.RecordLLMCall(false, 0, 0, float64(latency))
		return nil, fmt.Errorf("API error: %s (type: %s, code: %v)", response.Error.Message, response.Error.Type, response.Error.Code)
	}

	if len(response.Choices) == 0 {
		if p.config.ModelName != "" {
			GlobalStats.Record(p.config.ModelName, p.config.ProviderName, p.config.TaskType, 0, 0, latency, 0, false)
		}
		metrics.RecordLLMCall(false, 0, 0, float64(latency))
		return nil, fmt.Errorf("no choices in response")
	}

	// 记录成功的调用统计
	promptTokens := 0
	compTokens := 0
	cachedTokens := 0
	cacheReported := false
	if response.Usage != nil {
		promptTokens = response.Usage.PromptTokens
		compTokens = response.Usage.CompletionTokens
		cachedTokens, cacheReported = response.Usage.CachedPromptTokens()
	}

	// 计算词元生成速度（token/秒）
	tokensPerSecond := 0.0
	if latency > 0 && compTokens > 0 {
		tokensPerSecond = float64(compTokens) / (float64(latency) / 1000.0)
	}

	recordUsageStats(p.config.ModelName, p.config.ProviderName, p.config.TaskType, promptTokens, compTokens, cachedTokens, cacheReported, latency, tokensPerSecond, true)

	// 记录到 expvar 指标系统
	metrics.RecordLLMCall(true, int64(promptTokens), int64(compTokens), float64(latency))

	content := response.Choices[0].Message.Content
	// 清洗 LLM 响应中可能含有的 Unicode 替换字符（U+FFFD）
	// 当 API 返回无效 UTF-8 字节时，Go JSON 解码会将其替换为 \ufffd
	// 在这里做源头清理，防止乱码向下游扩散（工具结果/回复/适配器）
	content = strings.ReplaceAll(content, "\ufffd", "")
	// 剥掉混进正文的思考块，避免被当正文落库并反复注入 prompt
	content = StripThinking(content)

	return &ChatResponse{
		Content:              content,
		FinishReason:         response.Choices[0].FinishReason,
		PromptTokens:         promptTokens,
		PromptCacheHitTokens: cachedTokens,
		CompletionTokens:     compTokens,
		LatencyMs:            latency,
		TokensPerSecond:      tokensPerSecond,
	}, nil
}

// WithContext 设置请求上下文，用于取消传播和超时控制
func (p *OpenAIProvider) WithContext(ctx context.Context) {
	p.ctxMu.Lock()
	p.ctx = ctx
	p.ctxMu.Unlock()
}

// getCtx 线程安全地获取请求上下文
func (p *OpenAIProvider) getCtx() context.Context {
	p.ctxMu.Lock()
	ctx := p.ctx
	p.ctxMu.Unlock()
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// ── 多模态对话（ChatWithImage）：给决策模型提供截图像素视觉参考 ──

type visionContentPart struct {
	Type     string          `json:"type"`
	Text     string          `json:"text,omitempty"`
	ImageURL *visionImageURL `json:"image_url,omitempty"`
}

type visionImageURL struct {
	URL string `json:"url"`
}

type visionMessage struct {
	Role    string              `json:"role"`
	Content []visionContentPart `json:"content"`
}

type visionRequest struct {
	Model           string          `json:"model"`
	Messages        []visionMessage `json:"messages"`
	Temperature     *float32        `json:"temperature,omitempty"`
	Thinking        any     `json:"thinking,omitempty"`
	ReasoningEffort string          `json:"reasoning_effort,omitempty"`
}

// isVisionUnsupportedError 判断错误是否为"模型不支持图像输入"这类确定性错误。
// 此类错误重试多少次都注定失败，应在 ChatWithImage 内立即短路返回，
// 让上级多模态决策洗牌换下一个模型，避免每次白白阻塞重试时长。
func isVisionUnsupportedError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "do not support image") ||
		strings.Contains(msg, "not support image") ||
		strings.Contains(msg, "image input is not") ||
		strings.Contains(msg, "does not support multimodal") ||
		(strings.Contains(msg, "invalidparameter") && strings.Contains(msg, "image"))
}

// isRequestFormatError 判断错误是否为"请求体格式不被接受"这类确定性错误。
// 例如智谱对 llama.cpp 风格的 input_audio 返回 1214（格式错误），
// 对 file:// 图片返回 1210（图片输入格式/解析错误）——同一个请求重试多少次
// 结果都一样，应立即换模型而不是空等退避。
func isRequestFormatError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "格式错误") ||
		strings.Contains(msg, "图片输入格式") ||
		strings.Contains(msg, "图像输入格式") ||
		strings.Contains(msg, "code: 1210") ||
		strings.Contains(msg, "code: 1214") ||
		strings.Contains(msg, "invalid_request_error") ||
		strings.Contains(msg, "invalid_request") ||
		strings.Contains(msg, "unsupported media type") ||
		strings.Contains(msg, "unprocessable entity") {
		return true
	}
	// 模型本身不接受的模态（音频/图片/视频）：换模型才有意义。
	media := strings.Contains(msg, "audio") || strings.Contains(msg, "image") ||
		strings.Contains(msg, "video") || strings.Contains(msg, "音频") ||
		strings.Contains(msg, "图片") || strings.Contains(msg, "视频") ||
		strings.Contains(msg, "媒体") || strings.Contains(msg, "模态") ||
		strings.Contains(msg, "multimodal") || strings.Contains(msg, "modality") ||
		strings.Contains(msg, "input type") || strings.Contains(msg, "输入类型")
	unsupported := strings.Contains(msg, "not support") || strings.Contains(msg, "unsupported") ||
		strings.Contains(msg, "不支持") || strings.Contains(msg, "invalid")
	return media && unsupported
}

// localMediaRootDir 与本地 llama-server 的 --media-path 保持一致。
// 远端 provider 需要把 file:// 媒体读出来内联成 base64；相对工作目录解析，测试可覆盖。
var localMediaRootDir = paths.Join("data", "multimedia")

func localMediaRoot() (string, error) {
	if filepath.IsAbs(localMediaRootDir) {
		return localMediaRootDir, nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.Join(wd, localMediaRootDir), nil
}

// readLocalMedia 读取 file:// 相对路径（如 psyche/a.wav）对应的本地媒体文件。
func readLocalMedia(rawURL string) (data []byte, ext string, err error) {
	rel := strings.TrimPrefix(strings.TrimSpace(rawURL), "file://")
	rel = filepath.FromSlash(rel)
	if rel == "" || filepath.IsAbs(rel) || strings.Contains(rel, "..") {
		return nil, "", fmt.Errorf("本地媒体路径不合法: %s", rawURL)
	}
	root, err := localMediaRoot()
	if err != nil {
		return nil, "", err
	}
	p := filepath.Join(root, rel)
	data, err = os.ReadFile(p)
	if err != nil {
		return nil, "", fmt.Errorf("读取本地媒体 %s 失败: %w", rel, err)
	}
	return data, filepath.Ext(p), nil
}

func imageMimeByExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".bmp":
		return "image/bmp"
	default:
		return "image/jpeg"
	}
}

func audioFormatByExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".mp3":
		return "mp3"
	case ".pcm":
		return "pcm"
	default:
		return "wav"
	}
}

// adaptMessagesForProvider 按 provider 形态改写多模态段：
//   - 本地（client_type=local）：保留 file://，由 llama-server 的 --media-path 读取；
//   - 远端：图片转 data URI，音频转 base64+format（OpenAI/智谱规范），
//     因为远端读不到本机路径，直接发 file:// 会被 1214/1210 拒绝。
func (p *OpenAIProvider) adaptMessagesForProvider(messages []ChatMessage) ([]ChatMessage, error) {
	if p.config.IsLocal {
		return messages, nil
	}
	out := make([]ChatMessage, len(messages))
	copy(out, messages)
	for i := range out {
		if len(out[i].Parts) == 0 {
			continue
		}
		parts := make([]ContentPart, 0, len(out[i].Parts))
		for _, part := range out[i].Parts {
			np, err := adaptPartForRemote(part)
			if err != nil {
				return nil, err
			}
			parts = append(parts, np)
		}
		out[i].Parts = parts
	}
	return out, nil
}

func adaptPartForRemote(part ContentPart) (ContentPart, error) {
	url := strings.TrimSpace(part.mediaURL())
	if !strings.HasPrefix(url, "file://") {
		return part, nil
	}
	data, ext, err := readLocalMedia(url)
	if err != nil {
		return ContentPart{}, err
	}
	switch part.Type {
	case "image_url":
		return ImagePart("data:" + imageMimeByExt(ext) + ";base64," + base64.StdEncoding.EncodeToString(data)), nil
	case "input_audio":
		return ContentPart{Type: "input_audio", InputAudio: &MediaURL{
			Data:   base64.StdEncoding.EncodeToString(data),
			Format: audioFormatByExt(ext),
		}}, nil
	default:
		// 远端没有统一的本地视频输入协议：保留原样交给服务端，报错后由上层换模型。
		return part, nil
	}
}

// ChatWithImage 多模态对话：历史消息 + 一张图片 + 用户文本。
// 供电脑操作扩展使用——决策模型同时看到截图（视觉）与 UI 树文本（文本上屏上下文），
// 模型据此判断界面状态并输出动作。
func (p *OpenAIProvider) ChatWithImage(messages []ChatMessage, imageData []byte, userText string) (string, error) {
	if err := p.cb.Allow(); err != nil {
		return "", err
	}

	var lastErr error
	for i := 0; i <= p.config.MaxRetries; i++ {
		response, err := p.doChatWithImage(messages, imageData, userText)
		if err == nil {
			p.cb.RecordSuccess()
			return response, nil
		}
		// 参数不被支持：省略该参数后立即重发，不占用重试次数也不等待退避
		if action := p.degradeUnsupportedParam(err); action != paramDegradeNone {
			if action == paramDegradeRetry {
				i--
				continue
			}
			p.cb.RecordFailure()
			return "", fmt.Errorf("模型不支持请求参数: %w", err)
		}
		// 内容安全拦截：重试同一提示基本无效，跳过退避直接切模型。
		if isContentSafetyError(err) {
			logger.Sugar.Warnw("[LLM] 内容安全拦截，不重试，直接切换",
				"model", p.config.Model, "provider", p.config.ProviderName, "attempt", i+1, "error", err.Error())
			p.cb.RecordFailureRetryable()
			return "", err
		}
		// 请求体格式被服务端拒绝（如智谱对图片返回 1210）：重试注定同样失败，立即换模型。
		if isRequestFormatError(err) {
			logger.Sugar.Warnw("[LLM] 请求格式不被接受，跳过重试",
				"model", p.config.Model, "provider", p.config.ProviderName, "attempt", i+1, "error", err.Error())
			p.cb.RecordFailure()
			return "", err
		}
		// 额度耗尽：重试不会恢复，立即返回让上层切换模型
		if isQuotaExhaustedError(err) {
			p.cb.RecordFailure()
			return "", err
		}
		// 限流（429 / 智谱 1302 并发 / 1305 配额）：不原地等待，直接返回让上层切换模型。
		if isModelBusyError(err) {
			kind := modelBusyCategory(err)
			logger.Sugar.Warnw("[LLM] "+kind+"，不重试，直接切换下一个模型",
				"kind", kind,
				"model", p.config.Model, "provider", p.config.ProviderName, "attempt", i+1, "error", err.Error())
			p.cb.RecordFailureRetryable()
			return "", err
		}
		// 模型本身不支持图像/确定性错误：重试也注定失败，立即返回并记失败，
		// 让上级多模态决策洗牌换下一个模型，避免每次白白阻塞 RetryInterval×MaxRetries 时长。
		if isVisionUnsupportedError(err) {
			logger.Sugar.Warnw("[LLM] 模型不支持图像输入，跳过重试", "model", p.config.Model, "attempt", i+1, "error", err.Error())
			p.cb.RecordFailure()
			return "", err
		}
		lastErr = err
		logger.Sugar.Debugw("[LLM] ChatWithImage 尝试失败", "attempt", i+1, "model", p.config.Model, "error", err.Error())
		if i < p.config.MaxRetries {
			backoff := time.Duration(p.config.RetryInterval) * time.Second
			if backoff <= 0 {
				backoff = time.Second
			}
			time.Sleep(backoff)
		}
	}
	if IsRetryableError(lastErr) {
		p.cb.RecordFailureRetryable()
	} else {
		p.cb.RecordFailure()
	}
	return "", fmt.Errorf("ChatWithImage failed after %d attempts: %w", p.config.MaxRetries+1, lastErr)
}

func (p *OpenAIProvider) doChatWithImage(messages []ChatMessage, imageData []byte, userText string) (string, error) {
	parts := make([]VisionPart, 0, len(messages)+1)
	for _, m := range messages {
		parts = append(parts, VisionPart{Role: m.Role, Text: m.Content})
	}
	parts = append(parts, VisionPart{
		Role:     "user",
		Text:     userText,
		ImageB64: base64.StdEncoding.EncodeToString(imageData),
	})
	return p.doChatWithImages(parts)
}

// ChatWithImages 多模态多轮决策：一次携带最近多张截图（方案1 的多轮截图上下文），
// 让模型可以看到动作之间的屏幕变化，从而正确判断进度、避免重复动作与重复烧 token。
func (p *OpenAIProvider) ChatWithImages(parts []VisionPart) (string, error) {
	if err := p.cb.Allow(); err != nil {
		return "", err
	}

	var lastErr error
	for i := 0; i <= p.config.MaxRetries; i++ {
		response, err := p.doChatWithImages(parts)
		if err == nil {
			p.cb.RecordSuccess()
			return response, nil
		}
		// 参数不被支持：省略该参数后立即重发，不占用重试次数也不等待退避
		if action := p.degradeUnsupportedParam(err); action != paramDegradeNone {
			if action == paramDegradeRetry {
				i--
				continue
			}
			p.cb.RecordFailure()
			return "", fmt.Errorf("模型不支持请求参数: %w", err)
		}
		// 内容安全拦截：重试同一提示基本无效，跳过退避直接切模型。
		if isContentSafetyError(err) {
			logger.Sugar.Warnw("[LLM] 内容安全拦截，不重试，直接切换",
				"model", p.config.Model, "provider", p.config.ProviderName, "attempt", i+1, "error", err.Error())
			p.cb.RecordFailureRetryable()
			return "", err
		}
		// 请求体格式被服务端拒绝（如智谱对图片返回 1210）：重试注定同样失败，立即换模型。
		if isRequestFormatError(err) {
			logger.Sugar.Warnw("[LLM] 请求格式不被接受，跳过重试",
				"model", p.config.Model, "provider", p.config.ProviderName, "attempt", i+1, "error", err.Error())
			p.cb.RecordFailure()
			return "", err
		}
		// 额度耗尽：重试不会恢复，立即返回让上层切换模型
		if isQuotaExhaustedError(err) {
			p.cb.RecordFailure()
			return "", err
		}
		// 限流（429 / 智谱 1302 并发 / 1305 配额）：不原地等待，直接返回让上层切换模型。
		if isModelBusyError(err) {
			kind := modelBusyCategory(err)
			logger.Sugar.Warnw("[LLM] "+kind+"，不重试，直接切换下一个模型",
				"kind", kind,
				"model", p.config.Model, "provider", p.config.ProviderName, "attempt", i+1, "error", err.Error())
			p.cb.RecordFailureRetryable()
			return "", err
		}
		// 模型本身不支持图像/确定性错误：重试也注定失败，立即返回并记失败，
		// 让上级多模态决策洗牌换下一个模型，避免每次白白阻塞 RetryInterval×MaxRetries 时长。
		if isVisionUnsupportedError(err) {
			logger.Sugar.Warnw("[LLM] 模型不支持图像输入，跳过重试", "model", p.config.Model, "attempt", i+1, "error", err.Error())
			p.cb.RecordFailure()
			return "", err
		}
		lastErr = err
		logger.Sugar.Debugw("[LLM] ChatWithImages 尝试失败", "attempt", i+1, "model", p.config.Model, "error", err.Error())
		if i < p.config.MaxRetries {
			backoff := time.Duration(p.config.RetryInterval) * time.Second
			if backoff <= 0 {
				backoff = time.Second
			}
			time.Sleep(backoff)
		}
	}
	if IsRetryableError(lastErr) {
		p.cb.RecordFailureRetryable()
	} else {
		p.cb.RecordFailure()
	}
	return "", fmt.Errorf("ChatWithImages failed after %d attempts: %w", p.config.MaxRetries+1, lastErr)
}

func (p *OpenAIProvider) doChatWithImages(parts []VisionPart) (string, error) {
	vm := make([]visionMessage, 0, len(parts))
	for _, pt := range parts {
		var content []visionContentPart
		if pt.Text != "" {
			content = append(content, visionContentPart{Type: "text", Text: pt.Text})
		}
		if pt.ImageB64 != "" {
			content = append(content, visionContentPart{Type: "image_url", ImageURL: &visionImageURL{
				URL: "data:image/png;base64," + pt.ImageB64,
			}})
		}
		if len(content) == 0 {
			continue
		}
		vm = append(vm, visionMessage{Role: pt.Role, Content: content})
	}

	reqBody := visionRequest{
		Model:           p.config.Model,
		Messages:        vm,
		Temperature:     p.temperatureParam(),
		Thinking:        p.thinkingParam(),
		ReasoningEffort: p.reasoningEffortParam(),
	}

	data, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}

	ctx := p.getCtx()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.config.BaseURL+"/chat/completions", bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	apiKey := p.config.APIKey
	if apiKey != "" && !hasBearerPrefix(apiKey) {
		apiKey = "Bearer " + apiKey
	}
	req.Header.Set("Authorization", apiKey)

	startTime := time.Now()
	resp, err := p.client.Do(req)
	latency := time.Since(startTime).Milliseconds()
	if err != nil {
		if p.config.ModelName != "" {
			GlobalStats.Record(p.config.ModelName, p.config.ProviderName, p.config.TaskType, 0, 0, latency, 0, false)
		}
		metrics.RecordLLMCall(false, 0, 0, float64(latency))
		return "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	var response OpenAIResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return "", fmt.Errorf("failed to parse multimodal response: %w, response: %s", err, string(body))
	}
	if response.Error != nil {
		return "", fmt.Errorf("API error: %s (type: %s, code: %v)", response.Error.Message, response.Error.Type, response.Error.Code)
	}
	if len(response.Choices) == 0 {
		return "", fmt.Errorf("no choices in multimodal response")
	}

	promptTokens, compTokens, cachedTokens := 0, 0, 0
	cacheReported := false
	if response.Usage != nil {
		promptTokens = response.Usage.PromptTokens
		compTokens = response.Usage.CompletionTokens
		cachedTokens, cacheReported = response.Usage.CachedPromptTokens()
	}
	recordUsageStats(p.config.ModelName, p.config.ProviderName, p.config.TaskType, promptTokens, compTokens, cachedTokens, cacheReported, latency, 0, true)
	metrics.RecordLLMCall(true, int64(promptTokens), int64(compTokens), float64(latency))

	return StripThinking(response.Choices[0].Message.Content), nil
}

// ChatWithTools 实现 ToolCallingProvider 接口，走原生 Function Calling
func (p *OpenAIProvider) ChatWithTools(messages []ChatMessage, tools []ToolDefinition) (*ToolCallResponse, error) {
	return p.ChatWithToolsCtx(p.getCtx(), messages, tools)
}

// ChatWithToolsCtx 是 ChatWithTools 的 context 版本：取消/超时直接中断底层 HTTP 请求与退避。
func (p *OpenAIProvider) ChatWithToolsCtx(ctx context.Context, messages []ChatMessage, tools []ToolDefinition) (*ToolCallResponse, error) {
	if ctx == nil {
		ctx = p.getCtx()
	}
	_, span := tracing.StartSpan(ctx, "llm.chat_with_tools", tracing.SpanKindClient)
	span.SetAttr("model", p.config.Model)
	span.SetAttr("provider", p.config.ProviderName)
	span.SetAttr("tool_count", fmt.Sprintf("%d", len(tools)))
	defer span.End()

	if err := p.cb.Allow(); err != nil {
		span.RecordError(err)
		return nil, err
	}

	adapted, err := p.adaptMessagesForProvider(messages)
	if err != nil {
		logger.Sugar.Warnw("[LLM] 本地媒体内联失败", "model", p.config.Model, "error", err)
		p.cb.RecordFailure()
		return nil, err
	}
	messages = adapted

	var lastErr error
	backoff := time.Duration(p.config.RetryInterval) * time.Second
	if backoff <= 0 {
		backoff = time.Second
	}
	protocolRetried := false
	// 与 ChatEx 相同：参数降级只重发一次，避免 `i--` 无上限重试。
	paramDegradeRetried := false

	for i := 0; i <= p.config.MaxRetries; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		response, err := p.doChatWithTools(ctx, messages, tools)
		if err == nil {
			p.cb.RecordSuccess()
			return response, nil
		}
		// finish_reason=tool_calls 但解析不到调用：先原地重试一次，再失败就交给上层换模型。
		if errors.Is(err, ErrToolCallsProtocol) {
			if protocolRetried {
				logger.Sugar.Warnw("[LLM] ChatWithTools 协议异常再次失败，切换模型",
					"model", p.config.Model, "provider", p.config.ProviderName, "retry", 2, "error", err)
				p.cb.RecordFailure()
				return nil, err
			}
			protocolRetried = true
			logger.Sugar.Warnw("[LLM] ChatWithTools 协议异常，重试一次",
				"model", p.config.Model, "provider", p.config.ProviderName, "retry", 1, "error", err)
			i--
			continue
		}
		// 参数不被支持：省略该参数后立即重发，不占用重试次数也不等待退避
		if action := p.degradeUnsupportedParam(err); action != paramDegradeNone {
			if action == paramDegradeRetry {
				if paramDegradeRetried {
					logger.Sugar.Warnw("[LLM] ChatWithTools 参数降级后仍失败，切换模型",
						"model", p.config.Model, "provider", p.config.ProviderName, "error", err.Error())
					p.cb.RecordFailure()
					return nil, fmt.Errorf("参数降级后仍失败: %w", err)
				}
				paramDegradeRetried = true
				i--
				continue
			}
			p.cb.RecordFailure()
			return nil, fmt.Errorf("模型不支持请求参数: %w", err)
		}
		// 内容安全拦截（智谱 1301 / HTTP 400 + 敏感内容）：重试同一提示基本无效，跳过退避直接切模型。
		if isContentSafetyError(err) {
			logger.Sugar.Warnw("[LLM] 内容安全拦截，不重试，直接切换",
				"model", p.config.Model, "provider", p.config.ProviderName, "attempt", i+1, "error", err.Error())
			p.cb.RecordFailureRetryable()
			return nil, err
		}
		// 请求体格式被服务端拒绝：重试注定同样失败，立即返回让上层换模型。
		if isRequestFormatError(err) {
			logger.Sugar.Warnw("[LLM] 请求格式不被接受，跳过重试",
				"model", p.config.Model, "provider", p.config.ProviderName, "attempt", i+1, "error", err.Error())
			p.cb.RecordFailure()
			return nil, err
		}
		// 额度耗尽：重试不会恢复，立即返回让上层切换模型
		if isQuotaExhaustedError(err) {
			p.cb.RecordFailure()
			return nil, err
		}
		// 限流（429 / 智谱 1302 并发 / 1305 配额）：服务端已经明确拒绝，
		// 原地等待只是白等；直接返回错误，让上层模型池立刻切下一个模型。
		if isModelBusyError(err) {
			kind := modelBusyCategory(err)
			logger.Sugar.Warnw("[LLM] "+kind+"，不重试，直接切换下一个模型",
				"kind", kind,
				"model", p.config.Model, "provider", p.config.ProviderName, "attempt", i+1, "error", err.Error())
			p.cb.RecordFailureRetryable()
			return nil, err
		}
		lastErr = err
		logger.Sugar.Debugw("[LLM] ChatWithTools 尝试失败", "attempt", i+1, "model", p.config.Model, "error", err.Error())
		if i < p.config.MaxRetries {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff):
			}
		}
	}

	if IsRetryableError(lastErr) {
		p.cb.RecordFailureRetryable()
	} else {
		p.cb.RecordFailure()
	}
	return nil, fmt.Errorf("ChatWithTools failed after %d attempts: %w", p.config.MaxRetries+1, lastErr)
}

func (p *OpenAIProvider) doChatWithTools(ctx context.Context, messages []ChatMessage, tools []ToolDefinition) (*ToolCallResponse, error) {
	reqBody := OpenAIRequest{
		Model:           p.config.Model,
		Messages:        messages,
		Temperature:     p.temperatureParam(),
		Tools:           tools,
		ToolChoice:      "auto",
		Thinking:        p.thinkingParam(),
		ReasoningEffort: p.reasoningEffortParam(),
	}
	logger.Sugar.Debugw("[LLM] ChatWithTools 请求",
		"model", p.config.Model, "provider", p.config.ProviderName,
		"messages", len(messages), "tools", len(tools), "tool_choice", reqBody.ToolChoice)

	data, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}

	if ctx == nil {
		ctx = p.getCtx()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.config.BaseURL+"/chat/completions", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	apiKey := p.config.APIKey
	if apiKey != "" && !hasBearerPrefix(apiKey) {
		apiKey = "Bearer " + apiKey
	}
	req.Header.Set("Authorization", apiKey)

	startTime := time.Now()
	resp, err := p.client.Do(req)
	latency := time.Since(startTime).Milliseconds()
	if err != nil {
		recordStats(p.config, 0, 0, latency, 0, false)
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		recordStats(p.config, 0, 0, latency, 0, false)
		return nil, err
	}
	contentType := resp.Header.Get("Content-Type")
	logger.Sugar.Debugw("[LLM] ChatWithTools 响应体",
		"model", p.config.Model, "provider", p.config.ProviderName,
		"status", resp.StatusCode, "content_type", contentType,
		"bytes", len(body), "body_prefix", logger.TruncateContent(string(body), 400))

	// 兼容服务端无视 stream=false、仍返回 SSE 的情况：按 index 拼接 tool_calls 增量。
	if isSSEPayload(body) || strings.Contains(strings.ToLower(contentType), "text/event-stream") {
		parsed, parseErr := parseSSEToolStream(body)
		if parseErr != nil {
			recordStats(p.config, 0, 0, latency, 0, false)
			logger.Sugar.Errorw("[LLM] ChatWithTools 流式响应解析失败",
				"model", p.config.Model, "provider", p.config.ProviderName,
				"error", parseErr, "raw_body", logger.TruncateContent(string(body), 2000))
			return nil, parseErr
		}
		tps := 0.0
		if latency > 0 && parsed.CompletionTokens > 0 {
			tps = float64(parsed.CompletionTokens) / (float64(latency) / 1000.0)
		}
		recordUsageStats(p.config.ModelName, p.config.ProviderName, p.config.TaskType, parsed.PromptTokens, parsed.CompletionTokens, parsed.PromptCacheHitTokens, parsed.PromptCacheReported, latency, tps, true)
		logger.Sugar.Infow("[LLM] ChatWithTools 流式响应已组装",
			"model", p.config.Model, "provider", p.config.ProviderName,
			"finish_reason", parsed.FinishReason,
			"tool_calls_parsed", len(parsed.ToolCalls),
			"content_chars", len([]rune(parsed.Content)))
		return normalizeToolCallResponse(parsed, tools, p.config.ProviderName, p.config.Model)
	}

	var response OpenAIResponse
	if err := json.Unmarshal(body, &response); err != nil {
		recordStats(p.config, 0, 0, latency, 0, false)
		logger.Sugar.Errorw("[LLM] ChatWithTools 响应解析失败",
			"model", p.config.Model, "provider", p.config.ProviderName,
			"error", err, "raw_body", logger.TruncateContent(string(body), 2000))
		return nil, fmt.Errorf("failed to parse response: %w, response: %s", err, string(body))
	}

	if response.Error != nil {
		recordStats(p.config, 0, 0, latency, 0, false)
		return nil, fmt.Errorf("API error: %s (type: %s, code: %v)", response.Error.Message, response.Error.Type, response.Error.Code)
	}

	if len(response.Choices) == 0 {
		recordStats(p.config, 0, 0, latency, 0, false)
		return nil, fmt.Errorf("no choices in response")
	}

	promptTokens := 0
	compTokens := 0
	cachedTokens := 0
	cacheReported := false
	if response.Usage != nil {
		promptTokens = response.Usage.PromptTokens
		compTokens = response.Usage.CompletionTokens
		cachedTokens, cacheReported = response.Usage.CachedPromptTokens()
	}
	tps := 0.0
	if latency > 0 && compTokens > 0 {
		tps = float64(compTokens) / (float64(latency) / 1000.0)
	}
	recordUsageStats(p.config.ModelName, p.config.ProviderName, p.config.TaskType, promptTokens, compTokens, cachedTokens, cacheReported, latency, tps, true)
	metrics.RecordLLMCall(true, int64(promptTokens), int64(compTokens), float64(latency))

	choice := response.Choices[0]
	parsedCalls := len(choice.Message.ToolCalls)
	logger.Sugar.Infow("[LLM] ChatWithTools 解析结果",
		"model", p.config.Model, "provider", p.config.ProviderName,
		"finish_reason", choice.FinishReason,
		"tool_calls_parsed", parsedCalls,
		"content_chars", len([]rune(choice.Message.Content)))

	// 空正文诊断：区分"模型真空了"与"思考内容被吞/响应被截断或过滤"。
	// 当 finish_reason=tool_calls 且确实带了工具时，正文为空是**正常**的（模型本轮只
	// 选择调工具、不产出文字），只在日志里低调记录；真正异常的是"空正文且无工具"，
	// 那才值得告警（reasoner 模型可能只在 reasoning_content 思考、正文/工具都没交上来）。
	if strings.TrimSpace(choice.Message.Content) == "" {
		rc := choice.Message.ReasoningContent
		if r := []rune(rc); len(r) > 200 {
			rc = string(r[:200])
		}
		isToolCall := choice.FinishReason == "tool_calls" && len(choice.Message.ToolCalls) > 0
		if isToolCall {
			logger.Sugar.Debugw("[LLM] ChatWithTools 空正文（本轮为工具调用）",
				"model", p.config.Model, "provider", p.config.ProviderName,
				"finish_reason", choice.FinishReason,
				"tool_calls", len(choice.Message.ToolCalls))
		} else {
			logger.Sugar.Warnw("[LLM] ChatWithTools 返回空正文",
				"model", p.config.Model, "provider", p.config.ProviderName,
				"finish_reason", choice.FinishReason,
				"reasoning_content_preview", rc,
				"tool_calls", len(choice.Message.ToolCalls))
		}
	}

	result := &ToolCallResponse{
		Content:              StripThinking(choice.Message.Content),
		ReasoningContent:     choice.Message.ReasoningContent,
		FinishReason:         choice.FinishReason,
		ToolCalls:            choice.Message.ToolCalls,
		PromptTokens:         promptTokens,
		PromptCacheHitTokens: cachedTokens,
		PromptCacheReported:  cacheReported,
		CompletionTokens:     compTokens,
	}
	normalized, normErr := normalizeToolCallResponse(result, tools, p.config.ProviderName, p.config.Model)
	if normErr != nil {
		if cacheReported {
			recordStats(p.config, promptTokens, compTokens, latency, tps, false, cachedTokens)
		} else {
			recordStats(p.config, promptTokens, compTokens, latency, tps, false)
		}
		return nil, normErr
	}
	return normalized, nil
}

type streamToolDelta struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type streamChunk struct {
	Choices []struct {
		Delta struct {
			Role             string            `json:"role"`
			Content          string            `json:"content"`
			ReasoningContent string            `json:"reasoning_content"`
			ToolCalls        []streamToolDelta `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *Usage `json:"usage"`
}

func isSSEPayload(body []byte) bool {
	trimmed := bytes.TrimSpace(body)
	return bytes.HasPrefix(trimmed, []byte("data:"))
}

// parseSSEToolStream 把 OpenAI 兼容的流式 chunk 组装成一次完整响应。
// tool_calls 必须按 index 拼接 arguments 增量，否则智谱等网关返回的
// finish_reason=tool_calls 会变成"有结束原因、没有调用"的空响应。
func parseSSEToolStream(body []byte) (*ToolCallResponse, error) {
	var content, reasoning strings.Builder
	finish := ""
	chunks := 0
	var usage *Usage
	accs := make(map[int]*ToolCall)
	var order []int

	for _, rawLine := range strings.Split(string(body), "\n") {
		line := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var chunk streamChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			return nil, fmt.Errorf("SSE chunk 解析失败: %w, chunk=%s", err, logger.TruncateContent(payload, 300))
		}
		chunks++
		if chunk.Usage != nil {
			usage = chunk.Usage
		}
		for _, choice := range chunk.Choices {
			content.WriteString(choice.Delta.Content)
			reasoning.WriteString(choice.Delta.ReasoningContent)
			if choice.FinishReason != "" {
				finish = choice.FinishReason
			}
			for _, tc := range choice.Delta.ToolCalls {
				idx := tc.Index
				acc, ok := accs[idx]
				if !ok {
					acc = &ToolCall{Type: "function"}
					accs[idx] = acc
					order = append(order, idx)
				}
				if tc.ID != "" {
					acc.ID = tc.ID
				}
				if tc.Type != "" {
					acc.Type = tc.Type
				}
				if tc.Function.Name != "" {
					acc.Function.Name += tc.Function.Name
				}
				acc.Function.Arguments += tc.Function.Arguments
			}
		}
	}

	sort.Ints(order)
	calls := make([]ToolCall, 0, len(order))
	for _, idx := range order {
		acc := accs[idx]
		if acc.ID == "" {
			acc.ID = nextToolCallID("stream")
		}
		if acc.Type == "" {
			acc.Type = "function"
		}
		calls = append(calls, *acc)
	}
	promptTokens, compTokens := 0, 0
	cachedTokens := 0
	cacheReported := false
	if usage != nil {
		promptTokens = usage.PromptTokens
		compTokens = usage.CompletionTokens
		cachedTokens, cacheReported = usage.CachedPromptTokens()
	}
	logger.Sugar.Debugw("[LLM] SSE tool_calls 组装",
		"chunks", chunks, "tool_calls", len(calls),
		"finish_reason", finish, "content_chars", content.Len())
	return &ToolCallResponse{
		Content:              StripThinking(content.String()),
		ReasoningContent:     reasoning.String(),
		FinishReason:         finish,
		ToolCalls:            calls,
		PromptTokens:         promptTokens,
		PromptCacheHitTokens: cachedTokens,
		PromptCacheReported:  cacheReported,
		CompletionTokens:     compTokens,
	}, nil
}

// recordUsageStats 统一记录模型调用：只有服务端确实上报了缓存字段时，
// 才把本次调用计入缓存命中率统计，避免不支持缓存的模型被误当成 0% 命中。
func recordUsageStats(model, provider, taskType string, promptTokens, compTokens, cachedTokens int, cacheReported bool, latency int64, tokensPerSecond float64, success bool) {
	if model == "" {
		return
	}
	if cacheReported {
		GlobalStats.Record(model, provider, taskType, promptTokens, compTokens, latency, tokensPerSecond, success, cachedTokens)
	} else {
		GlobalStats.Record(model, provider, taskType, promptTokens, compTokens, latency, tokensPerSecond, success)
	}
}

func recordStats(cfg ProviderConfig, promptTokens, compTokens int, latency int64, tokensPerSecond float64, success bool, cachedTokens ...int) {
	if cfg.ModelName != "" {
		if len(cachedTokens) > 0 {
			GlobalStats.Record(cfg.ModelName, cfg.ProviderName, cfg.TaskType, promptTokens, compTokens, latency, tokensPerSecond, success, cachedTokens[0])
		} else {
			GlobalStats.Record(cfg.ModelName, cfg.ProviderName, cfg.TaskType, promptTokens, compTokens, latency, tokensPerSecond, success)
		}
	}
	metrics.RecordLLMCall(success, int64(promptTokens), int64(compTokens), float64(latency))
}

func hasBearerPrefix(apiKey string) bool {
	return len(apiKey) > 7 && apiKey[:7] == "Bearer "
}

// thinkingParam 根据配置返回深度思考参数。
// thinking 显式置 enabled/disabled 时走对应值；显式置 low/high/max 时表示
// "始终思考 + 指定强度"，下发 enabled（强度由 reasoningEffortParam 单独携带）。
// 置空或 auto 时不下发任何参数，完全交给服务端按模型自身默认处理——
// 这里不再维护"每个模型应该开还是关"的内置表，避免替用户猜。
// 若运行期发现该模型"始终思考、不支持关闭"，则强制下发 enabled。
// 若该模型已被探测为不认 thinking 参数，则返回 nil（JSON 中省略该字段）。
func (p *OpenAIProvider) thinkingParam() any {
	if p.isParamUnsupported("thinking") {
		return nil
	}

	mode := strings.ToLower(strings.TrimSpace(p.config.Thinking))
	if p.isThinkingForced() {
		return map[string]any{"type": "enabled"}
	}
	switch mode {
	case "auto":
		// 显式"自动"：不往请求里塞 thinking，交给模型模板（本地模型则由推理预设决定）。
		return nil
	case "enabled":
		return map[string]any{"type": "enabled"}
	case "disabled":
		return map[string]any{"type": "disabled"}
	}
	if isThinkingEffort(mode) {
		return map[string]any{"type": "enabled"}
	}
	// 未配置 / auto：不发 thinking，交给服务端默认。
	return nil
}

// reasoningEffortParam 返回思考强度（reasoning_effort）。
// 只有用户显式填了 low/medium/high/max 等档位才下发；
// 留空 / auto / enabled 都不发，交给服务端使用模型默认档位，
// 避免我们替模型写死一套强度。
func (p *OpenAIProvider) reasoningEffortParam() string {
	if p.isParamUnsupported("reasoning_effort") {
		return ""
	}

	mode := strings.ToLower(strings.TrimSpace(p.config.Thinking))
	if isThinkingEffort(mode) {
		return mode
	}
	return ""
}

// isThinkingEffort 判断取值是否是思考强度档位（智谱 GLM-5.3 只支持 low/high/max）。
func isThinkingEffort(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "low", "high", "max", "medium", "xhigh", "minimal":
		return true
	}
	return false
}

// isThinkingForced 返回该 Provider 是否因"模型始终思考"被强制开启了思考。
func (p *OpenAIProvider) isThinkingForced() bool {
	p.paramMu.Lock()
	defer p.paramMu.Unlock()
	return p.forceThinking
}

// forceThinkingEnabled 把该 Provider 标记为"必须开启思考"，返回 true 表示首次置位。
func (p *OpenAIProvider) forceThinkingEnabled() bool {
	p.paramMu.Lock()
	defer p.paramMu.Unlock()
	if p.forceThinking {
		return false
	}
	p.forceThinking = true
	return true
}

// ── 请求参数能力自适应 ──
//
// OpenAI 兼容接口的可选参数并非所有模型都接受：例如推理模型 kimi-k3 明确拒绝
// temperature，部分第三方服务不认 thinking。这里不做模型名单硬编码，而是从 API 的
// 确定性报错中识别"哪个参数不被支持"，命中后永久省略该参数并立即重发，
// 使任何新接入的模型都能自动适配，而不需要逐个模型写特例。

// paramDegradeAction 参数降级后的处理动作
type paramDegradeAction int

const (
	paramDegradeNone  paramDegradeAction = iota // 与参数支持无关的错误，走常规重试
	paramDegradeRetry                           // 已省略该参数，应立即重发
	paramDegradeAbort                           // 已省略仍被拒绝，重试无用
)

// unsupportedParamFromError 从 API 错误中解析出"模型不支持的请求参数名"。
// 只识别确定性报错（not supported / unsupported / invalid parameter / unknown parameter），
// 避免把普通限流、超时误判成参数问题。
func unsupportedParamFromError(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.ToLower(err.Error())

	deterministic := strings.Contains(msg, "not supported") ||
		strings.Contains(msg, "unsupported") ||
		strings.Contains(msg, "invalid parameter") ||
		strings.Contains(msg, "invalid_parameter") ||
		strings.Contains(msg, "invalidparameter") ||
		strings.Contains(msg, "unknown parameter") ||
		strings.Contains(msg, "unrecognized parameter") ||
		strings.Contains(msg, "extra inputs are not permitted")
	// 中文报错（智谱等）：仅在明确提到参数名时视为确定性错误，
	// "不支持关闭思考" 已由 isAlwaysThinkingError 单独处理。
	if !deterministic && strings.Contains(msg, "不支持") &&
		(strings.Contains(msg, "thinking") || strings.Contains(msg, "思考") ||
			strings.Contains(msg, "reasoning_effort") || strings.Contains(msg, "temperature")) {
		deterministic = true
	}
	if !deterministic {
		return ""
	}

	switch {
	case strings.Contains(msg, "temperature"):
		return "temperature"
	case strings.Contains(msg, "reasoning_effort"), strings.Contains(msg, "reasoning effort"):
		return "reasoning_effort"
	case strings.Contains(msg, "thinking"), strings.Contains(msg, "思考"):
		return "thinking"
	}
	return ""
}

// isAlwaysThinkingError 判断错误是否为"模型始终思考、不允许关闭思考"。
// 智谱 GLM-5.3 系列会返回 1210："该模型始终思考，不支持关闭思考；请使用 low、high 或 max。"
// 这类错误重试同一请求注定失败，应改为开启思考后再试。
func isAlwaysThinkingError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "始终思考") ||
		strings.Contains(msg, "不支持关闭思考") ||
		strings.Contains(msg, "always thinking") ||
		strings.Contains(msg, "always think")
}

// temperatureParam 返回本次请求应携带的 temperature；模型不支持时返回 nil（JSON 中省略）。
func (p *OpenAIProvider) temperatureParam() *float32 {
	if p.isParamUnsupported("temperature") {
		return nil
	}
	t := p.config.Temperature
	return &t
}

func (p *OpenAIProvider) isParamUnsupported(name string) bool {
	p.paramMu.Lock()
	defer p.paramMu.Unlock()
	return p.unsupported[name]
}

// markParamUnsupported 记录某参数不被该模型支持，返回 true 表示首次发现。
func (p *OpenAIProvider) markParamUnsupported(name string) bool {
	p.paramMu.Lock()
	defer p.paramMu.Unlock()
	if p.unsupported[name] {
		return false
	}
	p.unsupported[name] = true
	return true
}

// degradeUnsupportedParam 处理"参数不被支持"的确定性错误：
// 首次命中 → 标记该参数并在后续请求中省略，调用方应立即重发；
// 省略后仍报同一参数错误 → 放弃该模型，避免无谓重试等待。
// "模型始终思考、不允许关闭"（智谱 1210）单独处理：改为强制开启思考后立即重发。
func (p *OpenAIProvider) degradeUnsupportedParam(err error) paramDegradeAction {
	if isAlwaysThinkingError(err) {
		if !p.forceThinkingEnabled() {
			return paramDegradeAbort
		}
		// 记录并回写修正后的 thinking（有档位就用档位，否则 enabled），
		// 下次启动/重载后直接按正确参数调用，不再先踩一次 1210。
		fixed := "enabled"
		if effort := p.reasoningEffortParam(); effort != "" {
			fixed = effort
		}
		if p.config.Thinking != fixed {
			p.config.Thinking = fixed
			persistModelField(p.config.ModelName, "thinking", fixed)
		}
		logger.Sugar.Warnw("[LLM] 模型始终思考，已自动改为开启思考并重试",
			"model", p.config.Model, "provider", p.config.ProviderName, "fixed_thinking", fixed, "error", err.Error())
		return paramDegradeRetry
	}

	name := unsupportedParamFromError(err)
	if name == "" {
		return paramDegradeNone
	}
	if !p.markParamUnsupported(name) {
		return paramDegradeAbort
	}
	p.config.UnsupportedParams = append(p.config.UnsupportedParams, name)
	logger.Sugar.Warnw("[LLM] 模型不支持该请求参数，已自动省略并重试",
		"model", p.config.Model, "provider", p.config.ProviderName, "param", name)
	persistModelField(p.config.ModelName, "unsupported_params", p.config.UnsupportedParams)
	return paramDegradeRetry
}

// isQuotaExhaustedError 判断额度耗尽类确定性错误。
// 这类错误重试不会恢复（需要充值或改用付费额度），应立即返回让上层切换到其他模型。
func isQuotaExhaustedError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "free quota exhausted") ||
		strings.Contains(msg, "allocationquota") ||
		strings.Contains(msg, "allocated quota exceeded") ||
		strings.Contains(msg, "insufficient_quota") ||
		strings.Contains(msg, "insufficient balance") ||
		strings.Contains(msg, "credit balance is too low")
}

// isContentSafetyError 判断错误是否为"内容安全拦截"（如智谱 code 1301，HTTP 400）。
// 官方明确同一提示重试基本无效，重试只会重复被拒并白等退避，应立即换模型。
// 识别两种形态：①错误码 1301；②HTTP 400/非法请求 + 敏感内容关键字。
// 普通 400（参数错误等）不含这些关键字，仍走原有重试逻辑。
func isContentSafetyError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	codeHit := strings.Contains(msg, "code") && strings.Contains(msg, "1301")
	keywordHit := strings.Contains(msg, "不安全或敏感内容") ||
		strings.Contains(msg, "敏感内容") ||
		strings.Contains(msg, "内容安全") ||
		strings.Contains(msg, "sensitive content") ||
		strings.Contains(msg, "unsafe content") ||
		strings.Contains(msg, "content safety") ||
		strings.Contains(msg, "content_filter") ||
		strings.Contains(msg, "content policy") ||
		strings.Contains(msg, "safety filter")
	badRequestHit := strings.Contains(msg, "400") ||
		strings.Contains(msg, "bad request") ||
		strings.Contains(msg, "invalid_request")
	return codeHit || (badRequestHit && keywordHit)
}

// modelBusyCategory 把"模型忙"类错误细分成可读类别，只用于日志区分：
//   - 限流-并发(1302)：账户级速率限制，通常是并发打满；
//   - 限流-配额(1305)：模型访问量/配额压力；
//   - 限流-通用(429/rate limit)：HTTP 层通用限流。
//
// 命中后一律不原地等待，直接让上层模型池切换下一个模型。
// 返回空串表示不属于"模型忙"。
func modelBusyCategory(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "1302"):
		return "限流-并发(1302)"
	case strings.Contains(msg, "1305"):
		return "限流-配额(1305)"
	case strings.Contains(msg, "429") ||
		strings.Contains(msg, "rate limit") ||
		strings.Contains(msg, "too many requests") ||
		strings.Contains(msg, "速率限制") ||
		strings.Contains(msg, "请求频率"):
		return "限流-通用(429)"
	case strings.Contains(msg, "访问量过大") ||
		strings.Contains(msg, "系统繁忙") ||
		strings.Contains(msg, "overloaded") ||
		strings.Contains(msg, "over capacity"):
		return "限流-繁忙"
	default:
		return ""
	}
}

// isModelBusyError 判断"模型当前访问量过大/服务繁忙"类错误
// （智谱 1302 并发 / 1305 配额、HTTP 429 等）。
// 这类错误是对单个模型的明确拒绝，命中后立即返回、由上层切换下一个模型，不做原地等待。
func isModelBusyError(err error) bool {
	return modelBusyCategory(err) != ""
}

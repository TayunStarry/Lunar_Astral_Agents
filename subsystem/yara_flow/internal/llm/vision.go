package llm

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	_ "image/gif"

	"YaraFlow/internal/logger"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// 上传给 VLM 的图片体积约束。
// 图片进入 vision 请求前一律由 buildVisionImageSource 统一处理：
// 聊天图片（尤其是预处理后的 PNG）动辄数 MB，历史缓存里甚至出现过 80MB 的单图，
// base64 后请求体可达上百 MB，会打满上行带宽并撞上 http.Client 的 timeout
// （报错形如 context deadline exceeded (Client.Timeout exceeded while awaiting headers)）。
const (
	// maxVisionImageBytes 单张图片超过此体积才重新编码；尺寸画质都不超标的图片原样透传
	maxVisionImageBytes = 512 << 10
	// maxVisionImageSide 压缩后的最长边（像素）。只按字节判断会漏掉"体积小但分辨率极高"的图
	// （纯色大图、配色简单的 GIF 帧等），这类图 base64 不大，但模型要处理上千万像素，
	// 推理会明显变慢甚至撞超时，所以尺寸必须一并约束；1920 兼顾文字可读性与体积。
	maxVisionImageSide = 1920
	// visionJPEGQuality 无透明通道图片转 JPEG 的质量。过低会让小字/细节糊掉，
	// 模型看不清反而更容易答错，故取较高画质。
	visionJPEGQuality = 90
)

type VisionProvider interface {
	// AnalyzeImage 分析图片内容，接收已下载+预处理的图片数据
	AnalyzeImage(imageData []byte, visionRules string) (string, error)
	// AnalyzeImages 分析多张图片（动图抽帧等场景），一次请求内喂给模型多张图
	AnalyzeImages(imageData [][]byte, visionRules string) (string, error)
	// AnalyzeImagesWithPrompt 用自定义提示词分析多张独立图片（不假设它们是同一动图的连续帧）
	AnalyzeImagesWithPrompt(imageData [][]byte, prompt string) (string, error)
	// DescribeImage 用自定义 prompt 描述图片
	DescribeImage(imageData []byte, prompt string) (string, error)
}

type VisionConfig struct {
	BaseURL      string
	APIKey       string
	Model        string
	ModelName    string // 模型别名，用于调用量统计与价格匹配
	ProviderName string // 用于调用量统计的提供商名称
	TaskType     string // 用于调用量统计的任务类型（通常为 vlm）
	Timeout      int
	MaxRetries   int
	MaxTokens    int
}

type OpenAIVisionProvider struct {
	config VisionConfig
	client *http.Client
	cb     *CircuitBreaker // per-provider 熔断器
}

type VisionRequest struct {
	Model     string          `json:"model"`
	Messages  []VisionMessage `json:"messages"`
	MaxTokens int             `json:"max_tokens,omitempty"`
}

type VisionMessage struct {
	Role    string          `json:"role"`
	Content []VisionContent `json:"content"`
}

type VisionContent struct {
	Type     string          `json:"type"`
	Text     string          `json:"text,omitempty"`
	ImageURL *VisionImageURL `json:"image_url,omitempty"`
}

// VisionImageURL 标准 OpenAI 多模态格式：image_url 是对象，不是裸字符串。
type VisionImageURL struct {
	URL string `json:"url"`
}

type VisionResponse struct {
	Choices []VisionChoice `json:"choices"`
	Usage   *Usage         `json:"usage,omitempty"`
	Error   *APIError      `json:"error,omitempty"`
}

type VisionChoice struct {
	Message VisionMessageData `json:"message"`
}

type VisionMessageData struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func NewOpenAIVisionProvider(config VisionConfig) *OpenAIVisionProvider {
	cbName := "vision:" + config.Model
	cb := NewNamedCircuitBreaker(cbName, DefaultCircuitBreakerConfig())
	RegisterCircuitBreaker(cbName, cb)
	return &OpenAIVisionProvider{
		config: config,
		client: NewPooledClient(time.Duration(config.Timeout) * time.Second),
		cb:     cb,
	}
}

func (p *OpenAIVisionProvider) DescribeImage(imageData []byte, prompt string) (string, error) {
	// 熔断器检查
	if err := p.cb.Allow(); err != nil {
		logger.Sugar.Warnw("[Vision] 熔断器拒绝请求", "error", err)
		return "", err
	}

	var lastErr error

	for i := 0; i <= p.config.MaxRetries; i++ {
		response, err := p.doDescribe(imageData, prompt)
		if err == nil {
			if strings.TrimSpace(response) == "" {
				p.cb.RecordFailure()
				return "", fmt.Errorf("VLM 返回空内容（model=%s）", p.config.Model)
			}
			p.cb.RecordSuccess()
			return response, nil
		}

		lastErr = err
		remainingRetries := p.config.MaxRetries - i
		errMsg := err.Error()
		errType := classifyVisionError(err)

		// 构造详细中文错误日志
		if strings.Contains(errMsg, "Timeout") || strings.Contains(errMsg, "timed out") {
			logger.Sugar.Warnw(fmt.Sprintf("模型 '%s' 请求超时(可重试): VLM API 连接超时，请检查网络状态或API地址是否正确",
				p.config.Model),
				"底层异常类型", "APITimeoutError",
				"底层异常信息", errMsg,
				"常见原因", "如请求的API正常但超时错误过多，请尝试调整模型配置中对应API Provider的timeout值",
				"其它可能原因", "网络波动、DNS 故障、连接超时、防火墙限制或代理问题",
				"剩余重试次数", remainingRetries,
				"attempt", i+1,
			)
		} else if strings.Contains(errMsg, "rate limit") || strings.Contains(errMsg, "429") || strings.Contains(errMsg, "too many requests") {
			logger.Sugar.Warnw(fmt.Sprintf("模型 '%s' 请求频率过高，不重试，直接切换下一个模型",
				p.config.Model),
				"底层异常类型", "RateLimitError",
				"底层异常信息", errMsg,
				"常见原因", "短时间内请求次数过多，超过了API Provider的速率限制",
				"attempt", i+1,
			)
		} else if strings.Contains(errMsg, "connection") || strings.Contains(errMsg, "no such host") || strings.Contains(errMsg, "EOF") {
			logger.Sugar.Warnw(fmt.Sprintf("模型 '%s' 网络连接异常(可重试): %s",
				p.config.Model, errMsg),
				"底层异常类型", errType,
				"底层异常信息", errMsg,
				"常见原因", "网络波动、DNS 解析失败或API地址不可达",
				"建议", "请检查网络连接状态或API地址是否正确",
				"剩余重试次数", remainingRetries,
				"attempt", i+1,
			)
		} else {
			logger.Sugar.Warnw(fmt.Sprintf("模型 '%s' VLM分析失败(可重试): %s",
				p.config.Model, errMsg),
				"底层异常类型", errType,
				"底层异常信息", errMsg,
				"剩余重试次数", remainingRetries,
				"attempt", i+1,
			)
		}

		if isVisionRateLimitError(err) {
			p.cb.RecordFailureRetryable()
			p.recordVisionStats(0, 0, 0, false, 0, false)
			return "", fmt.Errorf("vision rate limited: %w", lastErr)
		}

		if i < p.config.MaxRetries {
			backoff := time.Duration(i+1) * time.Second
			time.Sleep(backoff)
		}
	}

	if IsRetryableError(lastErr) {
		p.cb.RecordFailureRetryable()
	} else {
		p.cb.RecordFailure()
	}
	p.recordVisionStats(0, 0, 0, false, 0, false)
	return "", fmt.Errorf("vision analysis failed after %d attempts: %w", p.config.MaxRetries+1, lastErr)
}

func (p *OpenAIVisionProvider) doDescribe(imageData []byte, prompt string) (string, error) {
	imageURL := buildVisionImageSource(imageData)

	reqBody := VisionRequest{
		Model:     p.config.Model,
		MaxTokens: p.config.MaxTokens,
		Messages: []VisionMessage{
			{
				Role: "user",
				Content: []VisionContent{
					{
						Type: "text",
						Text: prompt,
					},
					{
						Type:     "image_url",
						ImageURL: &VisionImageURL{URL: imageURL},
					},
				},
			},
		},
	}

	data, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequest(http.MethodPost, p.config.BaseURL+"/chat/completions", bytes.NewBuffer(data))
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
		return "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	// 先按 HTTP 状态判断，避免非 JSON 错误页被当成"解析失败"而掩盖真实原因
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", visionHTTPError(resp.StatusCode, body)
	}

	var response VisionResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return "", fmt.Errorf("failed to parse vision response: %w, response: %s", err, string(body))
	}

	if response.Error != nil {
		return "", fmt.Errorf("vision API error: %s (type: %s, code: %v)", response.Error.Message, response.Error.Type, response.Error.Code)
	}

	if len(response.Choices) == 0 {
		return "", fmt.Errorf("no choices in vision response (model=%s, status=%d, body=%s)", p.config.Model, resp.StatusCode, truncateBody(string(body)))
	}

	promptTokens, compTokens, cachedTokens, cacheReported := p.usageTokens(&response)
	p.recordVisionStats(promptTokens, compTokens, cachedTokens, cacheReported, latency, true)

	return StripThinking(response.Choices[0].Message.Content), nil
}

func truncateBody(body string) string {
	runes := []rune(body)
	if len(runes) > 200 {
		return string(runes[:200]) + "..."
	}
	return body
}

// recordVisionStats 记录一次 VLM 调用，让视觉模型也能出现在「按模型调用量」里。
func (p *OpenAIVisionProvider) recordVisionStats(promptTokens, compTokens, cachedTokens int, cacheReported bool, latency int64, success bool) {
	name := p.config.ModelName
	if name == "" {
		name = p.config.Model
	}
	if name == "" {
		return
	}
	task := p.config.TaskType
	if task == "" {
		task = "vlm"
	}
	if cacheReported {
		GlobalStats.Record(name, p.config.ProviderName, task, promptTokens, compTokens, latency, 0, success, cachedTokens)
	} else {
		GlobalStats.Record(name, p.config.ProviderName, task, promptTokens, compTokens, latency, 0, success)
	}
}

// usageTokens 从响应里取 token 用量（部分网关不返回 usage / 缓存字段）。
func (p *OpenAIVisionProvider) usageTokens(resp *VisionResponse) (promptTokens, compTokens, cachedTokens int, cacheReported bool) {
	if resp != nil && resp.Usage != nil {
		promptTokens = resp.Usage.PromptTokens
		compTokens = resp.Usage.CompletionTokens
		cachedTokens, cacheReported = resp.Usage.CachedPromptTokens()
	}
	return
}

// visionHTTPError 把非 2xx 响应统一转换成可读错误：
// 优先解析服务端错误对象，解析不了就直接给出状态码与响应片段。
func visionHTTPError(status int, body []byte) error {
	var response VisionResponse
	if err := json.Unmarshal(body, &response); err == nil && response.Error != nil {
		return fmt.Errorf("vision API error: %s (type: %s, code: %v) [HTTP %d]",
			response.Error.Message, response.Error.Type, response.Error.Code, status)
	}
	return fmt.Errorf("vision API HTTP %d: %s", status, truncateBody(string(body)))
}

// buildVisionImageSource 生成 vision 请求里的图片 data URL，并保证图片体积与分辨率都可控。
// 尺寸、体积都不超标的图片按真实格式原样透传（不重编码，保住原始画质）；
// 任一项超标则解码后等比缩小到 maxVisionImageSide 以内并重新编码
// （有透明通道的保留 PNG，否则转 JPEG）。
func buildVisionImageSource(imageData []byte) string {
	// 只读图片头拿尺寸，避免为小图做整图解码
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(imageData)); err == nil &&
		cfg.Width <= maxVisionImageSide && cfg.Height <= maxVisionImageSide &&
		len(imageData) <= maxVisionImageBytes {
		return rawImageDataURL(imageData)
	}

	img, _, err := image.Decode(bytes.NewReader(imageData))
	if err != nil {
		logger.Sugar.Warnw("[Vision] 图片无法解码，按原始数据上传",
			"error", err, "size", len(imageData))
		return rawImageDataURL(imageData)
	}

	encoded, mime, err := encodeVisionImage(img)
	if err != nil {
		logger.Sugar.Warnw("[Vision] 图片压缩失败，按原始数据上传",
			"error", err, "size", len(imageData))
		return rawImageDataURL(imageData)
	}

	logger.Sugar.Debugw("[Vision] 图片已压缩后上传",
		"origin_size", len(imageData), "encoded_size", len(encoded),
		"mime", mime, "max_side", maxVisionImageSide)
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(encoded)
}

// rawImageDataURL 按内容嗅探出的真实格式拼 data URL。
// 表情包等场景传入的是未经预处理的原始文件（可能是 JPEG/GIF），不能固定声明为 png。
func rawImageDataURL(imageData []byte) string {
	mime := http.DetectContentType(imageData)
	if !strings.HasPrefix(mime, "image/") {
		mime = "image/png"
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(imageData)
}

// encodeVisionImage 将图片等比缩小到 maxVisionImageSide 以内并重新编码。
// 无透明通道的图片用 JPEG（同等观感下体积远小于 PNG），有透明通道的保留 PNG。
func encodeVisionImage(img image.Image) ([]byte, string, error) {
	scaled := scaleImageToMaxSide(img, maxVisionImageSide)

	var buf bytes.Buffer
	if opaque, ok := scaled.(interface{ Opaque() bool }); ok && opaque.Opaque() {
		if err := jpeg.Encode(&buf, scaled, &jpeg.Options{Quality: visionJPEGQuality}); err == nil {
			return buf.Bytes(), "image/jpeg", nil
		}
		buf.Reset()
	}

	if err := png.Encode(&buf, scaled); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), "image/png", nil
}

// scaleImageToMaxSide 仅在最长边超过 maxSide 时等比缩小，否则原样返回
func scaleImageToMaxSide(img image.Image, maxSide int) image.Image {
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width <= maxSide && height <= maxSide {
		return img
	}

	scale := float64(maxSide) / float64(max(width, height))
	newWidth := max(1, int(math.Round(float64(width)*scale)))
	newHeight := max(1, int(math.Round(float64(height)*scale)))

	scaled := image.NewRGBA(image.Rect(0, 0, newWidth, newHeight))
	draw.BiLinear.Scale(scaled, scaled.Bounds(), img, bounds, draw.Src, nil)
	return scaled
}

// classifyVisionError 对视觉分析错误进行分类，返回错误类型名称
func classifyVisionError(err error) string {
	if err == nil {
		return "UnknownError"
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "Timeout") || strings.Contains(msg, "timed out"):
		return "APITimeoutError"
	case strings.Contains(msg, "rate limit") || strings.Contains(msg, "429") || strings.Contains(msg, "too many requests"):
		return "RateLimitError"
	case strings.Contains(msg, "no such host"):
		return "DNSResolutionError"
	case strings.Contains(msg, "connection refused"):
		return "ConnectionRefusedError"
	case strings.Contains(msg, "EOF"):
		return "ConnectionResetError"
	case strings.Contains(msg, "context deadline exceeded"):
		return "ContextDeadlineExceeded"
	case strings.Contains(msg, "no choices"):
		return "EmptyResponseError"
	default:
		return "UnknownError"
	}
}

// isVisionRateLimitError 判断视觉链路是否被限流（429 / 智谱 1302/1305）。
// 与文本链路的策略一致：命中后不在同一模型上等待重试，直接返回错误，
// 由上层 RandomVisionProvider 换下一个 VLM 模型。
func isVisionRateLimitError(err error) bool {
	return classifyVisionError(err) == "RateLimitError"
}

func (p *OpenAIVisionProvider) AnalyzeImages(imageData [][]byte, visionRules string) (string, error) {
	return p.analyzeImages(imageData, visionRules, true)
}

// AnalyzeImagesWithPrompt 自定义提示词分析多张独立图片（不追加"动图连续帧"假设）
func (p *OpenAIVisionProvider) AnalyzeImagesWithPrompt(imageData [][]byte, prompt string) (string, error) {
	return p.analyzeImages(imageData, prompt, false)
}

func (p *OpenAIVisionProvider) analyzeImages(imageData [][]byte, prompt string, assumeAnimation bool) (string, error) {
	// 熔断器检查
	if err := p.cb.Allow(); err != nil {
		logger.Sugar.Warnw("[Vision] 熔断器拒绝请求", "error", err)
		return "", err
	}

	var lastErr error

	for i := 0; i <= p.config.MaxRetries; i++ {
		response, err := p.doAnalyzeMulti(imageData, prompt, assumeAnimation)
		if err == nil {
			if strings.TrimSpace(response) == "" {
				p.cb.RecordFailure()
				return "", fmt.Errorf("VLM 返回空内容（model=%s）", p.config.Model)
			}
			p.cb.RecordSuccess()
			return response, nil
		}

		lastErr = err
		p.logVisionError("AnalyzeImages", i, err)
		if isVisionRateLimitError(err) {
			p.cb.RecordFailureRetryable()
			p.recordVisionStats(0, 0, 0, false, 0, false)
			return "", fmt.Errorf("vision rate limited: %w", lastErr)
		}
		if i < p.config.MaxRetries {
			backoff := time.Duration(i+1) * time.Second
			time.Sleep(backoff)
		}
	}

	if IsRetryableError(lastErr) {
		p.cb.RecordFailureRetryable()
	} else {
		p.cb.RecordFailure()
	}
	p.recordVisionStats(0, 0, 0, false, 0, false)
	return "", fmt.Errorf("vision multi-image analysis failed after %d attempts: %w", p.config.MaxRetries+1, lastErr)
}

func (p *OpenAIVisionProvider) logVisionError(method string, attempt int, err error) {
	errMsg := err.Error()
	errType := classifyVisionError(err)
	remainingRetries := p.config.MaxRetries - attempt
	switch {
	case strings.Contains(errMsg, "Timeout") || strings.Contains(errMsg, "timed out"):
		logger.Sugar.Warnw(fmt.Sprintf("模型 '%s' 请求超时(可重试): VLM API 连接超时，请检查网络状态或API地址是否正确", p.config.Model),
			"方法", method, "底层异常类型", "APITimeoutError", "底层异常信息", errMsg, "剩余重试次数", remainingRetries, "attempt", attempt+1)
	case strings.Contains(errMsg, "rate limit") || strings.Contains(errMsg, "429") || strings.Contains(errMsg, "too many requests"):
		logger.Sugar.Warnw(fmt.Sprintf("模型 '%s' 请求频率过高，不重试，直接切换下一个模型", p.config.Model),
			"方法", method, "底层异常类型", "RateLimitError", "底层异常信息", errMsg, "attempt", attempt+1)
	case strings.Contains(errMsg, "connection") || strings.Contains(errMsg, "no such host") || strings.Contains(errMsg, "EOF"):
		logger.Sugar.Warnw(fmt.Sprintf("模型 '%s' 网络连接异常(可重试): %s", p.config.Model, errMsg),
			"方法", method, "底层异常类型", errType, "底层异常信息", errMsg, "剩余重试次数", remainingRetries, "attempt", attempt+1)
	default:
		logger.Sugar.Warnw(fmt.Sprintf("模型 '%s' VLM分析失败(可重试): %s", p.config.Model, errMsg),
			"方法", method, "底层异常类型", errType, "底层异常信息", errMsg, "剩余重试次数", remainingRetries, "attempt", attempt+1)
	}
}

func (p *OpenAIVisionProvider) AnalyzeImage(imageData []byte, visionRules string) (string, error) {
	// 熔断器检查
	if err := p.cb.Allow(); err != nil {
		logger.Sugar.Warnw("[Vision] 熔断器拒绝请求", "error", err)
		return "", err
	}

	var lastErr error

	for i := 0; i <= p.config.MaxRetries; i++ {
		response, err := p.doAnalyze(imageData, visionRules)
		if err == nil {
			if strings.TrimSpace(response) == "" {
				p.cb.RecordFailure()
				return "", fmt.Errorf("VLM 返回空内容（model=%s）", p.config.Model)
			}
			p.cb.RecordSuccess()
			return response, nil
		}

		lastErr = err
		remainingRetries := p.config.MaxRetries - i
		errMsg := err.Error()
		errType := classifyVisionError(err)

		if strings.Contains(errMsg, "Timeout") || strings.Contains(errMsg, "timed out") {
			logger.Sugar.Warnw(fmt.Sprintf("模型 '%s' 请求超时(可重试): VLM API 连接超时，请检查网络状态或API地址是否正确",
				p.config.Model),
				"底层异常类型", "APITimeoutError",
				"底层异常信息", errMsg,
				"常见原因", "如请求的API正常但超时错误过多，请尝试调整模型配置中对应API Provider的timeout值",
				"其它可能原因", "网络波动、DNS 故障、连接超时、防火墙限制或代理问题",
				"剩余重试次数", remainingRetries,
				"attempt", i+1,
			)
		} else if strings.Contains(errMsg, "rate limit") || strings.Contains(errMsg, "429") || strings.Contains(errMsg, "too many requests") {
			logger.Sugar.Warnw(fmt.Sprintf("模型 '%s' 请求频率过高，不重试，直接切换下一个模型",
				p.config.Model),
				"底层异常类型", "RateLimitError",
				"底层异常信息", errMsg,
				"常见原因", "短时间内请求次数过多，超过了API Provider的速率限制",
				"attempt", i+1,
			)
		} else if strings.Contains(errMsg, "connection") || strings.Contains(errMsg, "no such host") || strings.Contains(errMsg, "EOF") {
			logger.Sugar.Warnw(fmt.Sprintf("模型 '%s' 网络连接异常(可重试): %s",
				p.config.Model, errMsg),
				"底层异常类型", errType,
				"底层异常信息", errMsg,
				"常见原因", "网络波动、DNS 解析失败或API地址不可达",
				"建议", "请检查网络连接状态或API地址是否正确",
				"剩余重试次数", remainingRetries,
				"attempt", i+1,
			)
		} else {
			logger.Sugar.Warnw(fmt.Sprintf("模型 '%s' VLM分析失败(可重试): %s",
				p.config.Model, errMsg),
				"底层异常类型", errType,
				"底层异常信息", errMsg,
				"剩余重试次数", remainingRetries,
				"attempt", i+1,
			)
		}

		if isVisionRateLimitError(err) {
			p.cb.RecordFailureRetryable()
			p.recordVisionStats(0, 0, 0, false, 0, false)
			return "", fmt.Errorf("vision rate limited: %w", lastErr)
		}

		if i < p.config.MaxRetries {
			backoff := time.Duration(i+1) * time.Second
			time.Sleep(backoff)
		}
	}

	if IsRetryableError(lastErr) {
		p.cb.RecordFailureRetryable()
	} else {
		p.cb.RecordFailure()
	}
	p.recordVisionStats(0, 0, 0, false, 0, false)
	return "", fmt.Errorf("vision analysis failed after %d attempts: %w", p.config.MaxRetries+1, lastErr)
}

func (p *OpenAIVisionProvider) doAnalyzeMulti(imageData [][]byte, visionRules string, assumeAnimation bool) (string, error) {
	if len(imageData) == 0 {
		return "", fmt.Errorf("no images provided")
	}

	promptText := "请用中文描述图片内容。如有文字请概括。留意主题和直观感受。输出一段平文本，最多100字，不要分点。"
	if visionRules != "" {
		promptText = visionRules
	}

	content := make([]VisionContent, 0, len(imageData)+2)

	// 动图抽帧提示：帮助模型把多张图理解为一段动画的连续帧，而非独立图片
	if assumeAnimation && len(imageData) > 1 {
		content = append(content, VisionContent{
			Type: "text",
			Text: "以下多张图是同一张动图的连续关键帧，请当作一个动画来理解画面内容和动作，不要把它当作多张不相关图片，也不要描述马赛克/噪点/模糊等图像伪影。",
		})
	}
	content = append(content, VisionContent{Type: "text", Text: promptText})

	for _, img := range imageData {
		content = append(content, VisionContent{
			Type:     "image_url",
			ImageURL: &VisionImageURL{URL: buildVisionImageSource(img)},
		})
	}

	reqBody := VisionRequest{
		Model:     p.config.Model,
		MaxTokens: p.config.MaxTokens,
		Messages: []VisionMessage{
			{Role: "user", Content: content},
		},
	}

	data, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequest(http.MethodPost, p.config.BaseURL+"/chat/completions", bytes.NewBuffer(data))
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
		return "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	// 先按 HTTP 状态判断，避免非 JSON 错误页被当成"解析失败"而掩盖真实原因
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", visionHTTPError(resp.StatusCode, body)
	}

	var response VisionResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return "", fmt.Errorf("failed to parse vision response: %w, response: %s", err, string(body))
	}

	if response.Error != nil {
		return "", fmt.Errorf("vision API error: %s (type: %s, code: %v)", response.Error.Message, response.Error.Type, response.Error.Code)
	}

	if len(response.Choices) == 0 {
		return "", fmt.Errorf("no choices in vision response (model=%s, status=%d, body=%s)", p.config.Model, resp.StatusCode, truncateBody(string(body)))
	}

	promptTokens, compTokens, cachedTokens, cacheReported := p.usageTokens(&response)
	p.recordVisionStats(promptTokens, compTokens, cachedTokens, cacheReported, latency, true)

	return StripThinking(response.Choices[0].Message.Content), nil
}

func (p *OpenAIVisionProvider) doAnalyze(imageData []byte, visionRules string) (string, error) {
	imageURL := buildVisionImageSource(imageData)

	promptText := "请用中文描述图片内容。如有文字请概括。留意主题和直观感受。输出一段平文本，最多100字，不要分点。"
	if visionRules != "" {
		promptText = visionRules
	}

	reqBody := VisionRequest{
		Model:     p.config.Model,
		MaxTokens: p.config.MaxTokens,
		Messages: []VisionMessage{
			{
				Role: "user",
				Content: []VisionContent{
					{
						Type: "text",
						Text: promptText,
					},
					{
						Type:     "image_url",
						ImageURL: &VisionImageURL{URL: imageURL},
					},
				},
			},
		},
	}

	data, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequest(http.MethodPost, p.config.BaseURL+"/chat/completions", bytes.NewBuffer(data))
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
		return "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	// 先按 HTTP 状态判断，避免非 JSON 错误页被当成"解析失败"而掩盖真实原因
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", visionHTTPError(resp.StatusCode, body)
	}

	var response VisionResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return "", fmt.Errorf("failed to parse vision response: %w, response: %s", err, string(body))
	}

	if response.Error != nil {
		return "", fmt.Errorf("vision API error: %s (type: %s, code: %v)", response.Error.Message, response.Error.Type, response.Error.Code)
	}

	if len(response.Choices) == 0 {
		return "", fmt.Errorf("no choices in vision response (model=%s, status=%d, body=%s)", p.config.Model, resp.StatusCode, truncateBody(string(body)))
	}

	promptTokens, compTokens, cachedTokens, cacheReported := p.usageTokens(&response)
	p.recordVisionStats(promptTokens, compTokens, cachedTokens, cacheReported, latency, true)

	return StripThinking(response.Choices[0].Message.Content), nil
}

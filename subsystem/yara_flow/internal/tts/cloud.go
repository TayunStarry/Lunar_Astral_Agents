package tts

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"strings"
	"time"
)

// CloudErrorKind 云端试听失败类别：鉴权 / 额度 / 参数 / 网络 / 未接入 / 配置 / 服务端。
type CloudError struct {
	Kind    string
	Status  int
	Message string
}

func (e *CloudError) Error() string { return e.Message }

// CloudErrorKindOf 提取错误类别；非云端错误返回空。
func CloudErrorKindOf(err error) (string, string) {
	if cloudErr, ok := err.(*CloudError); ok {
		return cloudErr.Kind, cloudErr.Message
	}
	return "", ""
}

// cloudHTTP 云端语音适配器。
// OpenAI / SiliconFlow 走 /audio/speech；Azure 走 SSML；其余厂商明确报“未接入”。
type cloudHTTP struct {
	cfg    Config
	client *http.Client
}

func newCloudHTTP(cfg Config) *cloudHTTP {
	return &cloudHTTP{cfg: cfg, client: &http.Client{Timeout: Timeout(cfg)}}
}

func (c *cloudHTTP) Name() string {
	vendor := strings.ToLower(strings.TrimSpace(c.cfg.Vendor))
	if vendor == "" {
		return "cloud:" + strings.TrimSpace(c.cfg.Model)
	}
	return "cloud:" + vendor
}

func (c *cloudHTTP) Synthesize(ctx context.Context, req Request) (*Result, error) {
	text, _ := SanitizeText(req.Text)
	if text == "" {
		return nil, &CloudError{Kind: "param", Message: "文本为空"}
	}
	vendor := strings.ToLower(strings.TrimSpace(c.cfg.Vendor))
	switch vendor {
	case "", "openai", "siliconflow":
		return c.synthesizeOpenAI(ctx, req, text)
	case "azure":
		return c.synthesizeAzure(ctx, req, text)
	case "aliyun", "tencent", "volcengine", "edge":
		return nil, &CloudError{
			Kind:    "unsupported",
			Message: fmt.Sprintf("%s 的语音适配器尚未接入；请改用 OpenAI 兼容或 Azure 厂商。", vendor),
		}
	default:
		return nil, &CloudError{Kind: "config", Message: fmt.Sprintf("未知云端厂商 %s", vendor)}
	}
}

func (c *cloudHTTP) synthesizeOpenAI(ctx context.Context, req Request, text string) (*Result, error) {
	voice := strings.TrimSpace(req.VoiceID)
	if voice == "" {
		voice = strings.TrimSpace(c.cfg.VoiceID)
	}
	if voice == "" {
		return nil, &CloudError{Kind: "param", Message: "云端语音缺少 voice id"}
	}
	speed := req.Speed
	if speed <= 0 {
		speed = c.cfg.Speed
	}
	if speed <= 0 {
		speed = 1
	}
	payload := map[string]any{
		"model":           c.cfg.Model,
		"input":           text,
		"voice":           voice,
		"speed":           speed,
		"response_format": "wav",
	}
	raw, _ := json.Marshal(payload)
	endpoint := strings.TrimSpace(c.cfg.BaseURL)
	if endpoint == "" {
		return nil, &CloudError{Kind: "config", Message: "云端语音缺少 base_url"}
	}
	if !strings.Contains(endpoint, "/audio/speech") {
		endpoint = strings.TrimRight(endpoint, "/") + "/audio/speech"
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if key := strings.TrimSpace(c.cfg.APIKey); key != "" {
		httpReq.Header.Set("Authorization", "Bearer "+key)
	}
	return c.doAudioRequest(httpReq, "云端语音")
}

func (c *cloudHTTP) synthesizeAzure(ctx context.Context, req Request, text string) (*Result, error) {
	key := strings.TrimSpace(c.cfg.APIKey)
	if key == "" {
		return nil, &CloudError{Kind: "auth", Message: "Azure 缺少 api_key"}
	}
	region := strings.TrimSpace(c.cfg.Extra["region"])
	endpoint := strings.TrimSpace(c.cfg.BaseURL)
	if endpoint == "" {
		if region == "" {
			return nil, &CloudError{Kind: "config", Message: "Azure 缺少 region 或 base_url"}
		}
		endpoint = fmt.Sprintf("https://%s.tts.speech.microsoft.com/cognitiveservices/v1", region)
	}
	voice := strings.TrimSpace(req.VoiceID)
	if voice == "" {
		voice = strings.TrimSpace(c.cfg.VoiceID)
	}
	if voice == "" {
		return nil, &CloudError{Kind: "param", Message: "Azure 缺少 voice"}
	}
	format := strings.TrimSpace(c.cfg.Extra["format"])
	if format == "" {
		format = "riff-16khz-16bit-mono-pcm"
	}
	ssml := fmt.Sprintf(
		"<speak version='1.0' xml:lang='zh-CN'><voice name='%s'>%s</voice></speak>",
		html.EscapeString(voice), html.EscapeString(text))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(ssml))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/ssml+xml")
	httpReq.Header.Set("X-Microsoft-OutputFormat", format)
	httpReq.Header.Set("Ocp-Apim-Subscription-Key", key)
	return c.doAudioRequest(httpReq, "Azure 语音")
}

func (c *cloudHTTP) doAudioRequest(httpReq *http.Request, label string) (*Result, error) {
	started := time.Now()
	resp, err := c.client.Do(httpReq)
	if err != nil {
		return nil, &CloudError{Kind: "network", Message: fmt.Sprintf("%s请求失败: %v", label, err)}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if resp.StatusCode >= 400 {
		return nil, classifyCloudHTTPError(label, resp.StatusCode, string(body))
	}
	format := "wav"
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	switch {
	case strings.Contains(ct, "mpeg") || strings.Contains(ct, "mp3"):
		format = "mp3"
	case strings.Contains(ct, "ogg"):
		format = "ogg"
	}
	if len(body) == 0 {
		return nil, &CloudError{Kind: "empty", Message: label + "返回空音频"}
	}
	return &Result{Audio: body, Format: format, DurationSec: time.Since(started).Seconds()}, nil
}

// classifyCloudHTTPError 把 HTTP 状态映射成可展示的类别，避免页面只看到一串 HTML。
func classifyCloudHTTPError(label string, status int, body string) *CloudError {
	message := strings.TrimSpace(body)
	if len([]rune(message)) > 300 {
		message = string([]rune(message)[:300])
	}
	kind := "server"
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		kind = "auth"
	case status == http.StatusPaymentRequired || status == http.StatusTooManyRequests:
		kind = "quota"
	case status == http.StatusBadRequest || status == http.StatusNotFound || status == http.StatusUnprocessableEntity:
		kind = "param"
	}
	prefix := map[string]string{
		"auth":   "鉴权失败（API Key 无效或无权限）",
		"quota":  "额度不足或触发限流",
		"param":  "参数错误",
		"server": "服务端错误",
	}[kind]
	if message == "" {
		message = http.StatusText(status)
	}
	return &CloudError{
		Kind:    kind,
		Status:  status,
		Message: fmt.Sprintf("%s：%s（HTTP %d）", prefix, message, status),
	}
}

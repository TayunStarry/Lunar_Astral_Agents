package tts

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/paths"
)

// ErrNotReady 表示 TTS 服务没通过就绪探针；调用方应立刻按文字发送，不要等合成超时。
var ErrNotReady = errors.New("tts_not_ready")

var defaultTTSCacheDir = paths.Join("data", "tts_cache")

const (
	probeFreshFor = 10 * time.Second
)

// LocalHTTP 调用本地 TTS 服务的 /tts。服务端串行，这里也串行，多个请求排队而不是并发打。
type LocalHTTP struct {
	cfg        Config
	baseURL    string
	cacheDir   string
	client     *http.Client
	probe      *http.Client
	mu         sync.Mutex
	readyAt    time.Time
	readyMutex sync.Mutex
}

func newLocalHTTP(cfg Config) *LocalHTTP {
	cacheDir := strings.TrimSpace(cfg.CacheDir)
	if cacheDir == "" {
		cacheDir = defaultTTSCacheDir
	}
	return &LocalHTTP{
		cfg:      cfg,
		baseURL:  strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"),
		cacheDir: cacheDir,
		client:   &http.Client{Timeout: Timeout(cfg)},
		probe:    &http.Client{Timeout: ProbeTimeout(cfg)},
	}
}

func (p *LocalHTTP) Name() string { return "local" }

// Warmup 等服务就绪后合成一条固定短句；不读缓存、不写缓存、不返回音频。
func (p *LocalHTTP) Warmup(ctx context.Context) error {
	return p.WarmupWith(ctx, Request{})
}

// WarmupWith 按调用方解析好的参数预热；参考音频与正式合成走同一套解析结果。
// 缺参考音频时直接返回 ErrVoiceNotConfigured，避免把配置问题拖成 HTTP 400。
func (p *LocalHTTP) WarmupWith(ctx context.Context, req Request) error {
	language := NormalizeLanguage(req.Language)
	if language == "" {
		language = NormalizeLanguage(p.cfg.WarmupLanguage)
	}
	if language == "" {
		language = "zh"
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		text = strings.TrimSpace(p.cfg.WarmupText)
	}
	if text == "" {
		text = defaultWarmupText(language)
	}
	req.Text = text
	req.Language = language
	if req.Speed <= 0 {
		req.Speed = 1
	}
	refPath, _, _ := p.refFor(req)
	if strings.TrimSpace(refPath) == "" {
		return fmt.Errorf("%w: 预热缺少参考音频（语言 %s），请检查 voice_map/音色目录", ErrVoiceNotConfigured, language)
	}
	deadline := time.Now().Add(90 * time.Second)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		p.mu.Lock()
		probeErr := p.ensureReady(ctx)
		if probeErr == nil {
			started := time.Now()
			result, err := p.request(ctx, req)
			p.mu.Unlock()
			if err != nil {
				logger.Sugar.Warnw("[TTS] 预热失败", "lang", language, "error", err)
				return err
			}
			logger.Sugar.Infow("[TTS] 预热完成",
				"lang", language, "duration_ms", time.Since(started).Milliseconds(),
				"bytes", len(result.Audio), "ref_audio_path", refPath)
			return nil
		}
		p.mu.Unlock()
		if !errors.Is(probeErr, ErrNotReady) {
			return probeErr
		}
		if time.Now().After(deadline) {
			return probeErr
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

// defaultWarmupText 按语言给一句最短的预热文本，避免参考音频语种和文本语种错位。
func defaultWarmupText(language string) string {
	switch language {
	case "ja":
		return "こんにちは。"
	case "en":
		return "Hello."
	default:
		return "你好。"
	}
}

// Synthesize 先查磁盘缓存，再做就绪探针，最后串行 POST /tts。
func (p *LocalHTTP) Synthesize(ctx context.Context, req Request) (*Result, error) {
	text, removed := SanitizeText(req.Text)
	if removed > 0 {
		logger.Sugar.Infow("[TTS] 文本已清理不可编码字符", "removed", removed, "text_len", len([]rune(req.Text)), "clean_len", len([]rune(text)))
	}
	if text == "" {
		return nil, fmt.Errorf("tts 文本为空")
	}
	req.Text = text
	key := p.cacheKey(req)
	if cached, ok := p.readCache(key); ok {
		logger.Sugar.Infow("[TTS] 命中磁盘缓存", "key", key, "bytes", len(cached.Audio), "format", cached.Format)
		return cached, nil
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if err := p.ensureReady(ctx); err != nil {
		return nil, err
	}
	result, err := p.request(ctx, req)
	if err != nil {
		return nil, err
	}
	p.writeCache(key, result)
	return result, nil
}

// ensureReady 用 GET /openapi.json 做就绪探针；失败立即返回 ErrNotReady。
func (p *LocalHTTP) ensureReady(ctx context.Context) error {
	p.readyMutex.Lock()
	defer p.readyMutex.Unlock()
	if !p.readyAt.IsZero() && time.Since(p.readyAt) < probeFreshFor {
		return nil
	}

	probeCtx, cancel := context.WithTimeout(ctx, ProbeTimeout(p.cfg))
	defer cancel()
	request, err := http.NewRequestWithContext(probeCtx, http.MethodGet, p.baseURL+"/openapi.json", nil)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrNotReady, err)
	}
	started := time.Now()
	resp, err := p.probe.Do(request)
	if err != nil {
		p.readyAt = time.Time{}
		return fmt.Errorf("%w: %v", ErrNotReady, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode >= 400 {
		p.readyAt = time.Time{}
		return fmt.Errorf("%w: openapi status %d", ErrNotReady, resp.StatusCode)
	}
	p.readyAt = time.Now()
	logger.Sugar.Infow("[TTS] 就绪探针通过", "probe_ms", time.Since(started).Milliseconds())
	return nil
}

func (p *LocalHTTP) request(ctx context.Context, req Request) (*Result, error) {
	language := NormalizeLanguage(req.Language)
	if language == "" {
		language = "zh"
	}
	speed := req.Speed
	if speed <= 0 {
		speed = p.cfg.Speed
	}
	if speed <= 0 {
		speed = 1.0
	}
	refPath, promptText, promptLang := p.refFor(req)
	if strings.TrimSpace(refPath) == "" {
		// 本地引擎没有参考音频必然 400；提前给出可诊断的配置错误，调用方直接降级文字。
		return nil, fmt.Errorf("%w: 合成缺少参考音频（语言 %s）", ErrVoiceNotConfigured, language)
	}
	payload := map[string]any{
		"text":           req.Text,
		"text_lang":      language,
		"ref_audio_path": refPath,
		"prompt_text":    promptText,
		"prompt_lang":    promptLang,
		"speed_factor":   speed,
		"streaming_mode": p.cfg.StreamingMode,
	}
	// 请求级参数优先，其次配置级；都没配就不下发，保持引擎默认。
	if method := strings.TrimSpace(req.TextSplitMethod); method != "" {
		payload["text_split_method"] = method
	} else if method := strings.TrimSpace(p.cfg.TextSplitMethod); method != "" {
		payload["text_split_method"] = method
	}
	interval := req.FragmentInterval
	if interval <= 0 {
		interval = p.cfg.FragmentInterval
	}
	if interval > 0 {
		payload["fragment_interval"] = interval
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("tts 请求编码失败: %w", err)
	}

	requestCtx, cancel := context.WithTimeout(ctx, Timeout(p.cfg))
	defer cancel()
	httpReq, err := http.NewRequestWithContext(requestCtx, http.MethodPost, p.baseURL+"/tts", strings.NewReader(string(body)))
	if err != nil {
		return nil, fmt.Errorf("tts 请求构造失败: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	started := time.Now()
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("tts 请求失败: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("tts 响应读取失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		// 业务错误统一 400 + JSON，分类靠 message 字段，不能只看状态码。
		message := ttsErrorMessage(raw)
		if message == "" {
			message = strings.TrimSpace(string(raw))
		}
		return nil, fmt.Errorf("tts HTTP %d: %s", resp.StatusCode, message)
	}
	audio, err := ttsAudioBytes(raw, resp.Header.Get("Content-Type"))
	if err != nil {
		return nil, err
	}
	if len(audio) == 0 {
		return nil, fmt.Errorf("tts 返回空音频")
	}
	format := ttsFormat(resp.Header.Get("Content-Type"), audio)
	logger.Sugar.Infow("[TTS] 合成完成",
		"lang", language, "text_len", len([]rune(req.Text)),
		"bytes", len(audio), "format", format,
		"duration_ms", time.Since(started).Milliseconds(),
		"postproc_ms", resp.Header.Get("X-Postproc-Ms"),
		"streaming", p.cfg.StreamingMode)
	return &Result{Audio: audio, Format: format}, nil
}

func ttsErrorMessage(raw []byte) string {
	var body struct {
		Message   string `json:"message"`
		Detail    string `json:"detail"`
		Error     string `json:"error"`
		Exception string `json:"Exception"`
	}
	if json.Unmarshal(raw, &body) == nil {
		// api_v2 的 400 常把真实异常放在 Exception 里，只读 message 会丢掉根因。
		if ex := strings.TrimSpace(body.Exception); ex != "" {
			if msg := strings.TrimSpace(body.Message); msg != "" {
				return msg + ": " + ex
			}
			return ex
		}
		switch {
		case strings.TrimSpace(body.Message) != "":
			return strings.TrimSpace(body.Message)
		case strings.TrimSpace(body.Detail) != "":
			return strings.TrimSpace(body.Detail)
		case strings.TrimSpace(body.Error) != "":
			return strings.TrimSpace(body.Error)
		}
	}
	return ""
}

func ttsAudioBytes(raw []byte, contentType string) ([]byte, error) {
	if !strings.Contains(strings.ToLower(contentType), "json") {
		return raw, nil
	}
	var body struct {
		Audio string `json:"audio"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, fmt.Errorf("tts 响应不是音频: %w", err)
	}
	data, err := base64.StdEncoding.DecodeString(body.Audio)
	if err != nil {
		return nil, fmt.Errorf("tts 音频字段解码失败: %w", err)
	}
	return data, nil
}

func ttsFormat(contentType string, audio []byte) string {
	lower := strings.ToLower(contentType)
	switch {
	case strings.Contains(lower, "mpeg"), strings.Contains(lower, "mp3"):
		return "mp3"
	case strings.Contains(lower, "ogg"):
		return "ogg"
	case strings.Contains(lower, "wav"), strings.Contains(lower, "wave"):
		return "wav"
	}
	if len(audio) >= 12 && string(audio[:4]) == "RIFF" && string(audio[8:12]) == "WAVE" {
		return "wav"
	}
	return "wav"
}

// refFor 一次请求可以用音色覆盖参考；为空时回退引擎配置。
func (p *LocalHTTP) refFor(req Request) (path, prompt, promptLang string) {
	path = strings.TrimSpace(req.RefAudioPath)
	if path == "" {
		path = p.cfg.RefAudioPath
	}
	prompt = strings.TrimSpace(req.PromptText)
	if prompt == "" {
		prompt = p.cfg.PromptText
	}
	promptLang = strings.TrimSpace(req.PromptLang)
	if promptLang == "" {
		promptLang = p.cfg.PromptLang
	}
	return path, prompt, promptLang
}

// cacheKey 参考音频 SHA256 + prompt + 合成参数 + 文本，避免换参考文件后命中旧缓存。
func (p *LocalHTTP) cacheKey(req Request) string {
	refPath, promptText, promptLang := p.refFor(req)
	refHash := fileSHA256(refPath)
	language := NormalizeLanguage(req.Language)
	if language == "" {
		language = "zh"
	}
	speed := req.Speed
	if speed <= 0 {
		speed = p.cfg.Speed
	}
	if speed <= 0 {
		speed = 1
	}
	raw := strings.Join([]string{
		refHash,
		promptText,
		promptLang,
		req.Text,
		language,
		strconv.FormatFloat(speed, 'f', -1, 64),
		strconv.FormatBool(p.cfg.StreamingMode),
		splitMethodOf(req, p.cfg),
		strconv.FormatFloat(fragmentIntervalOf(req, p.cfg), 'f', -1, 64),
	}, "\x00")
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// splitMethodOf 返回本次请求实际下发的断句方法（请求级 > 配置级 > 空=引擎默认）。
func splitMethodOf(req Request, cfg Config) string {
	if method := strings.TrimSpace(req.TextSplitMethod); method != "" {
		return method
	}
	return strings.TrimSpace(cfg.TextSplitMethod)
}

// fragmentIntervalOf 返回本次请求实际下发的段间静音秒数；0 表示不下发。
func fragmentIntervalOf(req Request, cfg Config) float64 {
	if req.FragmentInterval > 0 {
		return req.FragmentInterval
	}
	if cfg.FragmentInterval > 0 {
		return cfg.FragmentInterval
	}
	return 0
}

func fileSHA256(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		logger.Sugar.Warnw("[TTS] 参考音频读取失败，缓存键不带参考指纹", "path", path, "error", err)
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (p *LocalHTTP) readCache(key string) (*Result, bool) {
	for _, ext := range []string{"wav", "mp3", "ogg"} {
		path := filepath.Join(p.cacheDir, key+"."+ext)
		data, err := os.ReadFile(path)
		if err == nil && len(data) > 0 {
			return &Result{Audio: data, Format: ext}, true
		}
	}
	return nil, false
}

func (p *LocalHTTP) writeCache(key string, result *Result) {
	if result == nil || len(result.Audio) == 0 {
		return
	}
	ext := strings.ToLower(strings.TrimSpace(result.Format))
	if ext == "" {
		ext = "wav"
	}
	if err := os.MkdirAll(p.cacheDir, 0o755); err != nil {
		logger.Sugar.Warnw("[TTS] 创建缓存目录失败", "error", err)
		return
	}
	path := filepath.Join(p.cacheDir, key+"."+ext)
	if err := os.WriteFile(path, result.Audio, 0o644); err != nil {
		logger.Sugar.Warnw("[TTS] 写入缓存失败", "path", path, "error", err)
	}
}

package tts

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Request 一次合成请求。language 使用 zh/ja/en；speed/emotion 由调用方决定是否使用。
type Request struct {
	Text          string
	Language      string
	Speed         float64
	Emotion       string
	RefAudioPath  string
	PromptText    string
	PromptLang    string
	StreamingMode bool
	VoiceID       string
	// TextSplitMethod 断句方法；留空=不下发（沿用引擎默认 cut5）。
	// 合法值 cut0–cut5（本地 TTS 引擎的分句方法注册表）；cut0 表示整段不切。
	TextSplitMethod string
	// FragmentInterval 每段之后插入的纯静音长度（秒，引擎默认 0.3）；0=不下发。
	// 注意引擎对最后一段也会插，cut0 下它等价于句尾静音长度。
	FragmentInterval float64
}

// Result 合成结果。Format 为 wav/mp3 等，用于落盘扩展名与前端 MIME。
type Result struct {
	Audio       []byte
	Format      string
	DurationSec float64
}

// Provider 语音合成的最小接口；本地 HTTP 实现与未来的云端实现都走这里。
type Provider interface {
	Name() string
	Synthesize(ctx context.Context, req Request) (*Result, error)
}

// Config 从应用配置映射过来，避免 tts 包直接依赖 config 包。
type Config struct {
	Enabled         bool
	Provider        string
	BaseURL         string
	TimeoutSec      int
	ProbeTimeoutSec int
	RefAudioPath    string
	PromptText      string
	PromptLang      string
	Speed           float64
	StreamingMode   bool
	// TextSplitMethod 全局断句方法，空=不下发（引擎默认 cut5）；生产用 cut0，整段一次合成。
	TextSplitMethod string
	// FragmentInterval 每段后插入的静音秒数，0=不下发（引擎默认 0.3）。
	FragmentInterval float64
	CacheDir         string
	WarmupText       string
	WarmupLanguage   string
	APIKey           string
	Model            string
	VoiceID          string
	// Vendor 云端厂商预设（openai/siliconflow/azure/...），空=OpenAI 兼容。
	Vendor string
	// Extra 厂商独有字段（region/appkey/token/appid/secret_id/secret_key/cluster/rate/pitch/format）。
	Extra map[string]string
}

// Warmer 可选能力：服务就绪后先合成一条固定短句，吃掉首条冷启动开销。
type Warmer interface {
	Warmup(ctx context.Context) error
}

// VoiceWarmer 可选能力：按调用方解析好的音色预热。
// 预热与正式合成共用同一份 ref_audio_path/prompt，避免预热绕过音色解析后报 400。
type VoiceWarmer interface {
	WarmupWith(ctx context.Context, req Request) error
}

// NewProvider 按 provider 名构造实现。云端适配器只留出口，未实现时返回明确错误。
func NewProvider(cfg Config) (Provider, error) {
	if !cfg.Enabled {
		return nil, fmt.Errorf("tts 未启用")
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Provider)) {
	case "", "local":
		if strings.TrimSpace(cfg.BaseURL) == "" {
			return nil, fmt.Errorf("tts.base_url 未配置")
		}
		return newLocalHTTP(cfg), nil
	default:
		// 云端统一走 cloudHTTP；具体厂商的字段校验与错误分类在适配器里做。
		return newCloudHTTP(cfg), nil
	}
}

// NormalizeLanguage 把外部传进来的语言标签收敛到 zh/ja/en；空或 auto 返回空。
func NormalizeLanguage(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return ""
	case "zh", "cn", "chinese", "中文":
		return "zh"
	case "ja", "jp", "japanese", "日本語":
		return "ja"
	case "en", "english", "英文":
		return "en"
	default:
		return ""
	}
}

// SanitizeText 去掉 TTS 服务端无法编码的字符（emoji、非 BMP、装饰符号）。
// 本地 api_v2 走 GBK 日志/文本链路，遇到 emoji 会直接 400，必须在客户端先清掉。
func SanitizeText(text string) (string, int) {
	var b strings.Builder
	removed := 0
	for _, r := range text {
		if r > 0xFFFF || r == '\u200d' || r == '\u20e3' ||
			(r >= 0xFE00 && r <= 0xFE0F) ||
			(r >= 0x2600 && r <= 0x27BF) {
			removed++
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String()), removed
}

// Timeout 返回合成请求的超时；未配置时给 60s。
func Timeout(cfg Config) time.Duration {
	if cfg.TimeoutSec <= 0 {
		return 60 * time.Second
	}
	return time.Duration(cfg.TimeoutSec) * time.Second
}

// ProbeTimeout 返回就绪探针的超时。探针失败要快速降级，不能跟着合成超时等 60s。
func ProbeTimeout(cfg Config) time.Duration {
	if cfg.ProbeTimeoutSec <= 0 {
		return 5 * time.Second
	}
	return time.Duration(cfg.ProbeTimeoutSec) * time.Second
}

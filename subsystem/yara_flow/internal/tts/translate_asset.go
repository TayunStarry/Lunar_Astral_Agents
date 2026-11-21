package tts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/paths"
	"gopkg.in/yaml.v3"
)

// ErrTranslateUnavailable 表示“没有可用的专用翻译资产”，调用方应降级为原文合成。
var ErrTranslateUnavailable = errors.New("translate unavailable")

// TranslateUnavailableError 带原因，便于日志写清是缺资产、显存不足还是冷却中。
type TranslateUnavailableError struct {
	Reason string
	Detail string
}

func (e *TranslateUnavailableError) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("translate unavailable: %s (%s)", e.Reason, e.Detail)
	}
	return "translate unavailable: " + e.Reason
}

func (e *TranslateUnavailableError) Unwrap() error { return ErrTranslateUnavailable }

// TranslateUnavailableReason 提取降级原因；非该类型返回空字符串。
func TranslateUnavailableReason(err error) string {
	if target, ok := errors.AsType[*TranslateUnavailableError](err); ok {
		return target.Reason
	}
	return ""
}

// TranslateLanguagePair 专用翻译模型支持的语言对；source=* 表示自动识别。
type TranslateLanguagePair struct {
	Source string `yaml:"source"`
	Target string `yaml:"target"`
}

// TranslateSampling 采样参数，直接透传给 llama-server 的 chat/completions。
type TranslateSampling struct {
	Temperature   float64 `yaml:"temperature"`
	TopP          float64 `yaml:"top_p"`
	TopK          int     `yaml:"top_k"`
	RepeatPenalty float64 `yaml:"repeat_penalty"`
	MaxTokens     int     `yaml:"max_tokens"`
}

// TranslateLoad 加载参数：上下文、GPU 层数、线程等。
type TranslateLoad struct {
	ContextSize int      `yaml:"context_size"`
	NGpuLayers  int      `yaml:"n_gpu_layers"`
	Threads     int      `yaml:"threads"`
	BatchSize   int      `yaml:"batch_size"`
	ExtraArgs   []string `yaml:"extra_args"`
}

// TranslateAsset models/translate/<name>/translate.yaml 的解析结果。
// 资产自带 gguf 与推理参数，不依赖模型池里的通用模型。
type TranslateAsset struct {
	Name           string                  `yaml:"name"`
	DisplayName    string                  `yaml:"display_name"`
	ModelPath      string                  `yaml:"model_path"`
	EnginePath     string                  `yaml:"engine_path"`
	Port           int                     `yaml:"port"`
	Languages      []TranslateLanguagePair `yaml:"languages"`
	PromptTemplate string                  `yaml:"prompt_template"`
	Sampling       TranslateSampling       `yaml:"sampling"`
	Load           TranslateLoad           `yaml:"load"`
	IdleTimeout    int                     `yaml:"idle_timeout_sec"`
	Priority       int                     `yaml:"priority"`
	ResourceHint   EngineResourceHint      `yaml:"resource_hint"`
	SourceDir      string                  `yaml:"-"`
	Warning        string                  `yaml:"-"`
}

// EngineID 翻译资产在 EngineManager 里的唯一 id。
func (a TranslateAsset) EngineID() string { return "translate-" + a.Name }

// LoadTranslateAssets 扫描 models/translate/<name>/translate.yaml；缺文件/缺权重只告警并跳过。
// enginePath 是 llama-server 的默认路径；资产可用 engine_path 覆盖。
func LoadTranslateAssets(root, enginePath string) []TranslateAsset {
	root = strings.TrimSpace(root)
	if root == "" {
		root = paths.Join("models", "translate")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		logger.Sugar.Infow("[TTS翻译] 未发现专用翻译资产目录", "dir", root)
		return nil
	}
	var assets []TranslateAsset
	portBase := 8090
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		configPath := filepath.Join(dir, "translate.yaml")
		raw, err := os.ReadFile(configPath)
		if err != nil {
			logger.Sugar.Warnw("[TTS翻译] translate.yaml 读取失败", "path", configPath, "error", err)
			continue
		}
		var asset TranslateAsset
		if err := yaml.Unmarshal(raw, &asset); err != nil {
			logger.Sugar.Warnw("[TTS翻译] translate.yaml 解析失败", "path", configPath, "error", err)
			continue
		}
		asset.SourceDir = dir
		if asset.Name == "" {
			asset.Name = entry.Name()
		}
		if asset.DisplayName == "" {
			asset.DisplayName = asset.Name
		}
		if asset.ModelPath == "" {
			asset.ModelPath = "model.gguf"
		}
		if !filepath.IsAbs(asset.ModelPath) {
			asset.ModelPath = filepath.Join(dir, asset.ModelPath)
		}
		if _, err := os.Stat(asset.ModelPath); err != nil {
			logger.Sugar.Warnw("[TTS翻译] 资产缺少模型权重，已跳过", "name", asset.Name, "model_path", asset.ModelPath)
			continue
		}
		asset.EnginePath = resolveTranslateEngine(asset.EnginePath, dir, enginePath)
		if asset.EnginePath == "" {
			logger.Sugar.Warnw("[TTS翻译] 未找到 llama-server，已跳过", "name", asset.Name)
			continue
		}
		if asset.Port <= 0 {
			asset.Port = portBase + len(assets)
		}
		if asset.IdleTimeout <= 0 {
			asset.IdleTimeout = 300
		}
		if asset.Priority <= 0 {
			asset.Priority = 20
		}
		if len(asset.Languages) == 0 {
			asset.Languages = []TranslateLanguagePair{
				{Source: "zh", Target: "ja"}, {Source: "zh", Target: "en"},
				{Source: "ja", Target: "zh"}, {Source: "ja", Target: "en"},
				{Source: "en", Target: "zh"}, {Source: "en", Target: "ja"},
				{Source: "*", Target: "zh"}, {Source: "*", Target: "ja"}, {Source: "*", Target: "en"},
			}
		}
		if asset.Load.ContextSize <= 0 {
			asset.Load.ContextSize = 4096
		}
		if asset.Sampling.MaxTokens <= 0 {
			asset.Sampling.MaxTokens = 512
		}
		if asset.ResourceHint.VramMB <= 0 {
			asset.ResourceHint.VramMB = estimateGGUFVramMB(asset.ModelPath)
		}
		assets = append(assets, asset)
	}
	sort.Slice(assets, func(i, j int) bool { return assets[i].Priority < assets[j].Priority })
	logger.Sugar.Infow("[TTS翻译] 已发现专用翻译资产",
		"count", len(assets), "names", translateAssetNames(assets))
	return assets
}

func translateAssetNames(assets []TranslateAsset) string {
	names := make([]string, 0, len(assets))
	for _, asset := range assets {
		names = append(names, asset.Name)
	}
	return strings.Join(names, ",")
}

func resolveTranslateEngine(assetPath, assetDir, fallback string) string {
	candidates := []string{}
	if strings.TrimSpace(assetPath) != "" {
		if filepath.IsAbs(assetPath) {
			candidates = append(candidates, assetPath)
		} else {
			candidates = append(candidates, filepath.Join(assetDir, assetPath))
		}
	}
	if strings.TrimSpace(fallback) != "" {
		if filepath.IsAbs(fallback) {
			candidates = append(candidates, fallback)
		} else if abs, err := filepath.Abs(fallback); err == nil {
			candidates = append(candidates, abs)
		}
	}
	// 常见部署：models/translate 与 models/llama.cpp 同级。
	candidates = append(candidates,
		filepath.Join(assetDir, "..", "..", "llama.cpp", "llama-server.exe"),
		filepath.Join(assetDir, "..", "..", "llama.cpp", "llama-server"),
		paths.Join("models", "llama.cpp", "llama-server.exe"),
	)
	for _, candidate := range candidates {
		candidate = filepath.Clean(candidate)
		if _, err := os.Stat(candidate); err == nil {
			if abs, err := filepath.Abs(candidate); err == nil {
				return abs
			}
			return candidate
		}
	}
	return ""
}

// estimateGGUFVramMB 没有显式 resource_hint 时按权重体积估算：文件大小 + 25% 运行时开销。
func estimateGGUFVramMB(path string) int {
	info, err := os.Stat(path)
	if err != nil || info.Size() <= 0 {
		return 0
	}
	return int(info.Size()/(1024*1024)) * 5 / 4
}

// EngineSpec 把翻译资产转换成 EngineManager 可调度的进程描述；空闲直接杀进程。
func (a TranslateAsset) EngineSpec() EngineSpec {
	args := []string{
		"-m", a.ModelPath,
		"--host", "127.0.0.1",
		"--port", strconv.Itoa(a.Port),
		"-c", strconv.Itoa(a.Load.ContextSize),
	}
	if a.Load.NGpuLayers != 0 {
		args = append(args, "-ngl", strconv.Itoa(a.Load.NGpuLayers))
	}
	if a.Load.Threads > 0 {
		args = append(args, "--threads", strconv.Itoa(a.Load.Threads))
	}
	if a.Load.BatchSize > 0 {
		args = append(args, "-b", strconv.Itoa(a.Load.BatchSize))
	}
	args = append(args, a.Load.ExtraArgs...)
	return EngineSpec{
		ID:           a.EngineID(),
		DisplayName:  a.DisplayName,
		Type:         "translate",
		Command:      a.EnginePath,
		Args:         args,
		Cwd:          filepath.Dir(a.EnginePath),
		Port:         a.Port,
		Health:       EngineHealth{Path: "/health", Timeout: 60, Interval: 3},
		Capabilities: []string{"translate"},
		Languages:    translateAssetLanguages(a),
		ResourceHint: a.ResourceHint,
		IdleTimeout:  a.IdleTimeout,
		UnloadMode:   "process",
		Priority:     a.Priority,
	}
}

func translateAssetLanguages(a TranslateAsset) []string {
	seen := map[string]bool{}
	var out []string
	for _, pair := range a.Languages {
		for _, lang := range []string{pair.Source, pair.Target} {
			lang = NormalizeLanguage(lang)
			if lang == "" || seen[lang] {
				continue
			}
			seen[lang] = true
			out = append(out, lang)
		}
	}
	return out
}

// TranslateEngineSpecs 批量转换，供 voiceOutput 启动时注册到共享管理器。
func TranslateEngineSpecs(assets []TranslateAsset) []EngineSpec {
	specs := make([]EngineSpec, 0, len(assets))
	for _, asset := range assets {
		specs = append(specs, asset.EngineSpec())
	}
	return specs
}

// AssetTranslator 用专用翻译资产做翻译；没有资产时构造出的是空翻译器。
type AssetTranslator struct {
	assets  []TranslateAsset
	manager *EngineManager
	client  *http.Client
}

func NewAssetTranslator(assets []TranslateAsset, manager *EngineManager) *AssetTranslator {
	return &AssetTranslator{
		assets:  assets,
		manager: manager,
		client:  &http.Client{Timeout: 60 * time.Second},
	}
}

// Assets 返回当前翻译资产（只读副本），供页面展示。
func (t *AssetTranslator) Assets() []TranslateAsset {
	if t == nil {
		return nil
	}
	return append([]TranslateAsset{}, t.assets...)
}

func (t *AssetTranslator) Translate(ctx context.Context, text, source, target string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", nil
	}
	source = NormalizeLanguage(source)
	target = NormalizeLanguage(target)
	if source == target {
		return text, nil
	}
	if t == nil || len(t.assets) == 0 {
		return "", &TranslateUnavailableError{Reason: "no_translate_asset"}
	}
	asset, ok := pickTranslateAsset(t.assets, source, target)
	if !ok {
		return "", &TranslateUnavailableError{
			Reason: "no_language_pair",
			Detail: fmt.Sprintf("%s->%s", source, target),
		}
	}
	if t.manager == nil {
		return "", &TranslateUnavailableError{Reason: "engine_manager_unavailable"}
	}
	// 翻译是低优先级：显存不足时直接降级为原文合成，不挤掉正在使用的 TTS 引擎。
	if need := asset.ResourceHint.VramMB; need > 0 {
		if free, err := NvidiaFreeMiB(); err == nil && free < need {
			return "", &TranslateUnavailableError{
				Reason: "insufficient_vram",
				Detail: fmt.Sprintf("free=%dMiB need=%dMiB", free, need),
			}
		}
	}
	if err := t.manager.Ensure(ctx, asset.EngineID()); err != nil {
		switch {
		case errors.Is(err, ErrInsufficientVram):
			return "", &TranslateUnavailableError{Reason: "insufficient_vram", Detail: err.Error()}
		case errors.Is(err, ErrEngineCooldown):
			return "", &TranslateUnavailableError{Reason: "engine_cooldown", Detail: err.Error()}
		default:
			return "", fmt.Errorf("翻译引擎启动失败: %w", err)
		}
	}
	t.manager.Touch(asset.EngineID())

	started := time.Now()
	translated, err := t.chat(ctx, asset, text, source, target)
	if err != nil {
		return "", err
	}
	translated = cleanTranslation(translated)
	if translated == "" {
		return "", fmt.Errorf("翻译结果为空")
	}
	logger.Sugar.Infow("[TTS翻译] 专用模型翻译完成",
		"asset", asset.Name, "source", source, "target", target,
		"text_len", len([]rune(text)), "translated_len", len([]rune(translated)),
		"duration_ms", time.Since(started).Milliseconds())
	return translated, nil
}

func pickTranslateAsset(assets []TranslateAsset, source, target string) (TranslateAsset, bool) {
	var exact *TranslateAsset
	var wildcard *TranslateAsset
	var anyTarget *TranslateAsset
	for i := range assets {
		asset := &assets[i]
		if len(asset.Languages) == 0 {
			if anyTarget == nil {
				anyTarget = asset
			}
			continue
		}
		for _, pair := range asset.Languages {
			pairSource := NormalizeLanguage(pair.Source)
			pairTarget := NormalizeLanguage(pair.Target)
			if pairTarget != target {
				continue
			}
			if anyTarget == nil {
				anyTarget = asset
			}
			if pair.Source == "*" {
				if wildcard == nil {
					wildcard = asset
				}
				continue
			}
			if source != "" && pairSource == source && exact == nil {
				exact = asset
			}
		}
	}
	// 源语言由检测/模型判定，不再要求 translate.yaml 预先写死语言对：
	// 先精确匹配，再通配，最后只要目标语言可用就交给模型。
	if exact != nil {
		return *exact, true
	}
	if wildcard != nil {
		return *wildcard, true
	}
	if anyTarget != nil {
		return *anyTarget, true
	}
	return TranslateAsset{}, false
}

func (t *AssetTranslator) chat(ctx context.Context, asset TranslateAsset, text, source, target string) (string, error) {
	prompt := buildTranslatePrompt(asset.PromptTemplate, text, source, target)
	payload := map[string]any{
		"model":    asset.Name,
		"messages": []map[string]string{{"role": "user", "content": prompt}},
		"stream":   false,
	}
	if asset.Sampling.Temperature > 0 {
		payload["temperature"] = asset.Sampling.Temperature
	}
	if asset.Sampling.TopP > 0 {
		payload["top_p"] = asset.Sampling.TopP
	}
	if asset.Sampling.TopK > 0 {
		payload["top_k"] = asset.Sampling.TopK
	}
	if asset.Sampling.RepeatPenalty > 0 {
		payload["repeat_penalty"] = asset.Sampling.RepeatPenalty
	}
	if asset.Sampling.MaxTokens > 0 {
		payload["max_tokens"] = asset.Sampling.MaxTokens
	}
	raw, _ := json.Marshal(payload)
	endpoint := fmt.Sprintf("http://127.0.0.1:%d/v1/chat/completions", asset.Port)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("翻译请求失败: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("翻译服务 %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("翻译响应解析失败: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return "", fmt.Errorf("翻译响应没有 choices")
	}
	return parsed.Choices[0].Message.Content, nil
}

// buildTranslatePrompt 支持 {source}/{target}/{source_name}/{target_name}/{text} 占位符。
func buildTranslatePrompt(template, text, source, target string) string {
	template = strings.TrimSpace(template)
	if template == "" {
		template = "Detect the source language automatically and translate the following text into {target_name}. " +
			"Output only the translation, without explanations, quotes, or notes.\n\n{text}"
	}
	hasTextSlot := strings.Contains(template, "{text}") || strings.Contains(template, "{{text}}")
	single := strings.NewReplacer(
		"{source_name}", sourceLanguageEnglishName(source),
		"{target_name}", languageEnglishName(target),
		"{source}", firstNonEmptyString(source, "auto"),
		"{target}", target,
		"{text}", text,
	)
	// 兼容 yaml 里常见的双花括号写法。
	double := strings.NewReplacer(
		"{{source_name}}", sourceLanguageEnglishName(source),
		"{{target_name}}", languageEnglishName(target),
		"{{source}}", firstNonEmptyString(source, "auto"),
		"{{target}}", target,
		"{{text}}", text,
	)
	prompt := double.Replace(single.Replace(template))
	if !hasTextSlot {
		prompt = strings.TrimRight(prompt, "\n") + "\n\n" + text
	}
	return prompt
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func sourceLanguageEnglishName(source string) string {
	if NormalizeLanguage(source) == "" {
		return "the source language (auto-detect)"
	}
	return languageEnglishName(source)
}

func languageEnglishName(language string) string {
	switch NormalizeLanguage(language) {
	case "zh":
		return "Chinese"
	case "ja":
		return "Japanese"
	case "en":
		return "English"
	default:
		return "the target language"
	}
}

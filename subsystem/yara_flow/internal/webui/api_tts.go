package webui

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/tts"
	"gopkg.in/yaml.v3"
)

// handleTTSVoiceConfig 读写语音配置：语言→音色映射、云端语音、默认语言与引擎状态。
func (s *Server) handleTTSVoiceConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case "GET":
		cfg := config.AppConfig.TTS
		voices := tts.LoadVoices(config.ResolvePath(cfg.VoicesDir))
		assets := loadTranslateAssetsWithStatus()
		jsonResponse(w, map[string]any{
			"success":           true,
			"enabled":           cfg.Enabled,
			"provider":          cfg.Provider,
			"base_url":          cfg.BaseURL,
			"engine_id":         cfg.EngineID,
			"engine_dir":        cfg.EngineDir,
			"voices_dir":        cfg.VoicesDir,
			"translate_dir":     cfg.TranslateDir,
			"default_language":  cfg.DefaultLanguage,
			"speed":             cfg.Speed,
			"voice_map":         cfg.VoiceMap,
			"enabled_languages": cfg.EnabledVoiceLanguages(),
			"voices":            voiceSummaries(voices),
			"cloud":             cloudSummary(cfg),
			"cloud_vendors":     cloudVendorPresets(),
			"engines":           engineStatuses(),
			"vram_free_mib":     freeVramMiB(),
			"translate":         assets,
		})
	case "PUT":
		var req struct {
			Enabled         *bool                             `json:"enabled"`
			Provider        *string                           `json:"provider"`
			BaseURL         *string                           `json:"base_url"`
			VoiceMap        map[string]config.TTSVoiceBinding `json:"voice_map"`
			DefaultLanguage *string                           `json:"default_language"`
			Speed           *float64                          `json:"speed"`
			Cloud           *struct {
				Vendor   string            `json:"vendor"`
				Provider string            `json:"provider"`
				BaseURL  string            `json:"base_url"`
				APIKey   string            `json:"api_key"`
				Model    string            `json:"model"`
				VoiceID  string            `json:"voice_id"`
				Extra    map[string]string `json:"extra"`
			} `json:"cloud"`
		}
		if err := readJSON(r, &req); err != nil {
			jsonError(w, 400, fmt.Sprintf("JSON 解析失败: %v", err))
			return
		}
		voices := tts.LoadVoices(config.ResolvePath(config.AppConfig.TTS.VoicesDir))
		if req.VoiceMap != nil {
			if err := validateVoiceMap(req.VoiceMap, voices); err != nil {
				jsonError(w, 400, err.Error())
				return
			}
		}
		values := map[string]any{}
		if req.Enabled != nil {
			values["enabled"] = *req.Enabled
		}
		if req.Provider != nil {
			values["provider"] = strings.TrimSpace(*req.Provider)
		}
		if req.BaseURL != nil {
			values["base_url"] = strings.TrimSpace(*req.BaseURL)
		}
		if req.VoiceMap != nil {
			values["voice_map"] = req.VoiceMap
		}
		if req.DefaultLanguage != nil {
			values["default_language"] = strings.ToLower(strings.TrimSpace(*req.DefaultLanguage))
		}
		if req.Speed != nil && *req.Speed > 0 {
			if *req.Speed < 0.5 || *req.Speed > 2.0 {
				jsonError(w, 400, "speed 需在 0.5–2.0 之间")
				return
			}
			values["speed"] = *req.Speed
		}
		if req.Cloud != nil {
			vendor := normalizeCloudVendor(req.Cloud.Vendor)
			if vendor == "" {
				vendor = normalizeCloudVendor(req.Cloud.Provider)
			}
			values["cloud_vendor"] = vendor
			values["cloud_provider"] = firstNonEmpty(req.Cloud.Provider, vendor, "openai")
			values["cloud_base_url"] = strings.TrimSpace(req.Cloud.BaseURL)
			values["cloud_model"] = strings.TrimSpace(req.Cloud.Model)
			values["cloud_voice_id"] = strings.TrimSpace(req.Cloud.VoiceID)
			if key := strings.TrimSpace(req.Cloud.APIKey); key != "" {
				values["cloud_api_key"] = key
			}
			merged := mergeCloudExtra(config.AppConfig.TTS.CloudExtra, req.Cloud.Extra)
			values["cloud_extra"] = merged
		}
		if len(values) == 0 {
			jsonResponse(w, map[string]any{"success": true, "message": "没有需要保存的变更"})
			return
		}
		if err := saveTTSSection(values); err != nil {
			jsonError(w, 500, fmt.Sprintf("保存语音配置失败: %v", err))
			return
		}
		applyTTSConfig(values)
		logger.Sugar.Infow("[TTS配置] 已保存并生效",
			"voice_map", config.AppConfig.TTS.VoiceMap,
			"enabled_languages", config.AppConfig.TTS.EnabledVoiceLanguages(),
			"provider", config.AppConfig.TTS.Provider)
		jsonResponse(w, map[string]any{"success": true, "message": "语音配置已保存并生效"})
	default:
		jsonError(w, 405, "Method not allowed")
	}
}

// handleTTSEngines 返回引擎状态；POST 执行 start/stop/update。
func (s *Server) handleTTSEngines(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case "GET":
		ensureEngineManager()
		jsonResponse(w, map[string]any{
			"success":       true,
			"engines":       engineStatuses(),
			"vram_free_mib": freeVramMiB(),
			"engine_id":     config.AppConfig.TTS.EngineID,
		})
	case "POST":
		var req struct {
			ID             string  `json:"id"`
			Action         string  `json:"action"` // start / stop / update
			IdleTimeoutSec *int    `json:"idle_timeout_sec"`
			Prewarm        *bool   `json:"prewarm"`
			UnloadMode     *string `json:"unload_mode"`
		}
		if err := readJSON(r, &req); err != nil {
			jsonError(w, 400, fmt.Sprintf("JSON 解析失败: %v", err))
			return
		}
		req.ID = strings.TrimSpace(req.ID)
		if req.ID == "" {
			jsonError(w, 400, "缺少引擎 id")
			return
		}
		mgr := ensureEngineManager()
		if mgr == nil {
			jsonError(w, 500, "引擎管理器未初始化")
			return
		}
		switch strings.ToLower(strings.TrimSpace(req.Action)) {
		case "start":
			ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
			err := mgr.Ensure(ctx, req.ID)
			cancel()
			if err != nil {
				jsonError(w, 500, fmt.Sprintf("启动引擎失败: %v", err))
				return
			}
		case "stop":
			mgr.StopEngine(req.ID)
		case "unload":
			if err := mgr.UnloadWeights(req.ID); err != nil {
				jsonError(w, 500, fmt.Sprintf("卸载权重失败: %v", err))
				return
			}
		case "update":
			if err := updateEngineSpec(req.ID, req.IdleTimeoutSec, req.Prewarm, req.UnloadMode); err != nil {
				jsonError(w, 500, err.Error())
				return
			}
		default:
			jsonError(w, 400, "action 仅支持 start / stop / unload / update")
			return
		}
		jsonResponse(w, map[string]any{"success": true, "engines": engineStatuses()})
	default:
		jsonError(w, 405, "Method not allowed")
	}
}

// handleTTSPreview 试听：本地按语言取映射音色；云端按请求里的厂商字段临时合成（保存前可试）。
func (s *Server) handleTTSPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		jsonError(w, 405, "Method not allowed")
		return
	}
	var req struct {
		Text     string            `json:"text"`
		Language string            `json:"language"`
		Voice    string            `json:"voice"`    // 本地试听可直接指定音色，优先于已保存的 voice_map
		Provider string            `json:"provider"` // local / cloud
		Vendor   string            `json:"vendor"`
		BaseURL  string            `json:"base_url"`
		APIKey   string            `json:"api_key"`
		Model    string            `json:"model"`
		VoiceID  string            `json:"voice_id"`
		Extra    map[string]string `json:"extra"`
	}
	if err := readJSON(r, &req); err != nil {
		jsonErrorKind(w, 400, "param", fmt.Sprintf("JSON 解析失败: %v", err))
		return
	}
	req.Text = strings.TrimSpace(req.Text)
	if req.Text == "" {
		jsonErrorKind(w, 400, "param", "请输入要试听的文本")
		return
	}
	language := tts.NormalizeLanguage(req.Language)
	if language == "" {
		languages := config.AppConfig.TTS.EnabledVoiceLanguages()
		if len(languages) == 0 {
			language = tts.NormalizeLanguage(config.AppConfig.TTS.DefaultLanguage)
		} else {
			language = languages[0]
		}
	}
	if language == "" {
		language = "zh"
	}
	kind := strings.ToLower(strings.TrimSpace(req.Provider))
	request := tts.Request{
		Text:          req.Text,
		Language:      language,
		StreamingMode: config.AppConfig.TTS.StreamingMode,
	}
	var provider tts.Provider
	var err error
	voiceName := ""
	if kind == "cloud" {
		cloudCfg := previewCloudConfig(req.Vendor, req.BaseURL, req.APIKey, req.Model, req.VoiceID, req.Extra)
		voiceName = cloudCfg.VoiceID
		provider, err = tts.NewProvider(cloudCfg)
	} else {
		cfg := config.AppConfig.TTS
		voices := tts.LoadVoices(config.ResolvePath(cfg.VoicesDir))
		// 页面改完音色还没保存时也能直接试听：请求里的 voice 优先于磁盘上的 voice_map。
		voiceName = strings.TrimSpace(req.Voice)
		if voiceName == "" {
			var ok bool
			voiceName, ok = cfg.VoiceFor(language)
			if !ok {
				jsonError(w, 400, fmt.Sprintf("语言 %s 未启用或未绑定音色，请先在语言映射里选择音色", language))
				return
			}
		}
		voice, found := tts.FindVoice(voices, voiceName)
		if !found {
			jsonError(w, 400, fmt.Sprintf("音色 %s 不存在，请刷新音色库或重新选择", voiceName))
			return
		}
		if voice.Language != "" && voice.Language != language {
			jsonError(w, 400, fmt.Sprintf("音色 %s 属于语言 %s，与试听语言 %s 不一致", voiceName, voice.Language, language))
			return
		}
		// 试听走本地引擎时先确保进程已起来，避免只报“未就绪”。
		if mgr := ensureEngineManager(); mgr != nil && strings.TrimSpace(cfg.EngineID) != "" {
			ensureCtx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
			err = mgr.Ensure(ensureCtx, cfg.EngineID)
			cancel()
			if err != nil {
				jsonErrorKind(w, 500, "engine", fmt.Sprintf("本地引擎未就绪: %v", err))
				return
			}
		}
		provider, err = tts.NewProvider(previewProviderConfig("local"))
		request.RefAudioPath = voice.RefAudioPath
		request.PromptText = voice.PromptText
		request.PromptLang = voice.PromptLang
		request.Speed = voice.Speed
		request.VoiceID = cfg.CloudVoiceID
	}
	if err != nil {
		jsonErrorKind(w, 500, "config", err.Error())
		return
	}
	started := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	result, err := provider.Synthesize(ctx, request)
	if err != nil {
		errorKind, message := tts.CloudErrorKindOf(err)
		if errorKind == "" {
			errorKind = "tts"
			message = fmt.Sprintf("试听失败: %v", err)
		}
		jsonErrorKind(w, 400, errorKind, message)
		return
	}
	jsonResponse(w, map[string]any{
		"success":      true,
		"provider":     provider.Name(),
		"language":     language,
		"voice":        voiceName,
		"format":       result.Format,
		"chars":        len([]rune(req.Text)),
		"duration_ms":  time.Since(started).Milliseconds(),
		"audio_base64": base64.StdEncoding.EncodeToString(result.Audio),
	})
}

func voiceSummaries(voices []tts.VoiceProfile) []map[string]any {
	items := make([]map[string]any, 0, len(voices))
	for _, voice := range voices {
		items = append(items, map[string]any{
			"name":         voice.Name,
			"display_name": voice.DisplayName,
			"language":     voice.Language,
			"description":  voice.Description,
			"tags":         voice.Tags,
		})
	}
	return items
}

func cloudSummary(cfg config.TTSConfig) map[string]any {
	extra := make(map[string]string, len(cfg.CloudExtra))
	secrets := make([]string, 0)
	for key, value := range cfg.CloudExtra {
		if isCloudSecret(key) {
			if strings.TrimSpace(value) != "" {
				secrets = append(secrets, key)
			}
			continue
		}
		extra[key] = value
	}
	if strings.TrimSpace(cfg.CloudAPIKey) != "" {
		secrets = append(secrets, "api_key")
	}
	sort.Strings(secrets)
	return map[string]any{
		"vendor":      firstNonEmpty(cfg.CloudVendor, cfg.CloudProvider, "openai"),
		"provider":    cfg.CloudProvider,
		"base_url":    cfg.CloudBaseURL,
		"model":       cfg.CloudModel,
		"voice_id":    cfg.CloudVoiceID,
		"api_key_set": strings.TrimSpace(cfg.CloudAPIKey) != "",
		"extra":       extra,
		"secrets_set": secrets,
	}
}

// cloudField 页面按厂商渲染的独立字段；secret 字段留空表示保持已保存值。
type cloudField struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Placeholder string `json:"placeholder"`
	Secret      bool   `json:"secret"`
	Default     string `json:"default,omitempty"`
}

type cloudVendorPreset struct {
	ID      string       `json:"id"`
	Label   string       `json:"label"`
	Help    string       `json:"help"`
	BaseURL string       `json:"base_url,omitempty"`
	Model   string       `json:"model,omitempty"`
	VoiceID string       `json:"voice_id,omitempty"`
	Adapter string       `json:"adapter"` // openai / azure / unsupported
	Fields  []cloudField `json:"fields"`
}

// cloudVendorPresets 厂商预设与独立字段；私有字段只给默认值和占位，不返回已保存密钥。
func cloudVendorPresets() []cloudVendorPreset {
	return []cloudVendorPreset{
		{
			ID: "siliconflow", Label: "SiliconFlow（硅基流动）", Adapter: "openai",
			Help:    "OpenAI 兼容 /audio/speech；默认 base_url 与模型可直接使用。",
			BaseURL: "https://api.siliconflow.cn/v1", Model: "FunAudioLLM/CosyVoice2-0.5B",
			Fields: []cloudField{
				{Key: "api_key", Label: "API Key", Placeholder: "sk-...", Secret: true},
				{Key: "base_url", Label: "Base URL", Placeholder: "https://api.siliconflow.cn/v1", Default: "https://api.siliconflow.cn/v1"},
				{Key: "model", Label: "模型", Placeholder: "FunAudioLLM/CosyVoice2-0.5B", Default: "FunAudioLLM/CosyVoice2-0.5B"},
				{Key: "voice_id", Label: "音色", Placeholder: "中文音色 ID"},
			},
		},
		{
			ID: "openai", Label: "OpenAI 兼容", Adapter: "openai",
			Help:    "任何兼容 /audio/speech 的服务；填入服务商给的 base_url、模型和音色。",
			BaseURL: "https://api.openai.com/v1", Model: "tts-1", VoiceID: "alloy",
			Fields: []cloudField{
				{Key: "api_key", Label: "API Key", Placeholder: "sk-...", Secret: true},
				{Key: "base_url", Label: "Base URL", Placeholder: "https://api.openai.com/v1", Default: "https://api.openai.com/v1"},
				{Key: "model", Label: "模型", Placeholder: "tts-1", Default: "tts-1"},
				{Key: "voice_id", Label: "音色", Placeholder: "alloy", Default: "alloy"},
			},
		},
		{
			ID: "azure", Label: "Azure 语音", Adapter: "azure",
			Help:    "按 region 拼出 https://{region}.tts.speech.microsoft.com；输出格式可自定义。",
			VoiceID: "zh-CN-XiaoxiaoNeural",
			Fields: []cloudField{
				{Key: "region", Label: "Region", Placeholder: "eastasia", Default: "eastasia"},
				{Key: "api_key", Label: "API Key", Placeholder: "Azure 订阅密钥", Secret: true},
				{Key: "voice_id", Label: "音色", Placeholder: "zh-CN-XiaoxiaoNeural", Default: "zh-CN-XiaoxiaoNeural"},
				{Key: "format", Label: "输出格式", Placeholder: "riff-16khz-16bit-mono-pcm", Default: "riff-16khz-16bit-mono-pcm"},
			},
		},
		{
			ID: "aliyun", Label: "阿里云智能语音", Adapter: "unsupported",
			Help: "表单已就绪；试听适配器尚未接入，保存不会影响本地语音。",
			Fields: []cloudField{
				{Key: "appkey", Label: "AppKey", Secret: true},
				{Key: "token", Label: "Token", Secret: true},
				{Key: "appid", Label: "AppID"},
			},
		},
		{
			ID: "tencent", Label: "腾讯云语音", Adapter: "unsupported",
			Help: "表单已就绪；试听适配器尚未接入，保存不会影响本地语音。",
			Fields: []cloudField{
				{Key: "secret_id", Label: "SecretId"},
				{Key: "secret_key", Label: "SecretKey", Secret: true},
				{Key: "app_id", Label: "AppID"},
				{Key: "region", Label: "Region", Placeholder: "ap-guangzhou", Default: "ap-guangzhou"},
			},
		},
		{
			ID: "volcengine", Label: "火山引擎语音", Adapter: "unsupported",
			Help: "表单已就绪；试听适配器尚未接入，保存不会影响本地语音。",
			Fields: []cloudField{
				{Key: "app_id", Label: "AppID"},
				{Key: "token", Label: "Token", Secret: true},
				{Key: "cluster", Label: "Cluster", Placeholder: "volcano_tts", Default: "volcano_tts"},
			},
		},
		{
			ID: "edge", Label: "Edge TTS", Adapter: "unsupported",
			Help:    "表单已就绪；需要本地 edge-tts 兼容服务，当前未接入。",
			VoiceID: "zh-CN-XiaoxiaoNeural",
			Fields: []cloudField{
				{Key: "voice_id", Label: "音色", Placeholder: "zh-CN-XiaoxiaoNeural", Default: "zh-CN-XiaoxiaoNeural"},
				{Key: "rate", Label: "语速", Placeholder: "+0%", Default: "+0%"},
				{Key: "pitch", Label: "音调", Placeholder: "+0Hz", Default: "+0Hz"},
			},
		},
	}
}

func isCloudSecret(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "api_key", "token", "secret_key", "appkey":
		return true
	}
	return false
}

func normalizeCloudVendor(vendor string) string {
	vendor = strings.ToLower(strings.TrimSpace(vendor))
	if vendor == "" {
		return ""
	}
	for _, preset := range cloudVendorPresets() {
		if preset.ID == vendor {
			return vendor
		}
	}
	return ""
}

// mergeCloudExtra 合并厂商字段：密钥留空表示保持已保存值；非密钥字段按新值覆盖。
func mergeCloudExtra(existing, incoming map[string]string) map[string]string {
	merged := make(map[string]string, len(existing)+len(incoming))
	for key, value := range existing {
		merged[key] = value
	}
	for key, value := range incoming {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		value = strings.TrimSpace(value)
		if isCloudSecret(key) && value == "" {
			continue
		}
		merged[key] = value
	}
	return merged
}

func previewCloudConfig(vendor, baseURL, apiKey, model, voiceID string, extra map[string]string) tts.Config {
	cfg := config.AppConfig.TTS
	vendor = normalizeCloudVendor(vendor)
	if vendor == "" {
		vendor = normalizeCloudVendor(cfg.CloudVendor)
	}
	if vendor == "" {
		vendor = "openai"
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = cfg.CloudBaseURL
	}
	for _, preset := range cloudVendorPresets() {
		if preset.ID != vendor {
			continue
		}
		if strings.TrimSpace(baseURL) == "" {
			baseURL = preset.BaseURL
		}
		if strings.TrimSpace(model) == "" {
			model = firstNonEmpty(cfg.CloudModel, preset.Model)
		}
		if strings.TrimSpace(voiceID) == "" {
			voiceID = firstNonEmpty(cfg.CloudVoiceID, preset.VoiceID)
		}
		break
	}
	if strings.TrimSpace(apiKey) == "" {
		apiKey = cfg.CloudAPIKey
	}
	return tts.Config{
		Enabled:    true,
		Provider:   "cloud",
		Vendor:     vendor,
		BaseURL:    baseURL,
		APIKey:     apiKey,
		Model:      model,
		VoiceID:    voiceID,
		Speed:      cfg.Speed,
		TimeoutSec: cfg.TimeoutSec,
		Extra:      mergeCloudExtra(cfg.CloudExtra, extra),
	}
}

func jsonErrorKind(w http.ResponseWriter, code int, kind, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]any{
		"error":      true,
		"error_kind": kind,
		"message":    msg,
	})
}

func validateVoiceMap(bindings map[string]config.TTSVoiceBinding, voices []tts.VoiceProfile) error {
	for language, binding := range bindings {
		language = strings.ToLower(strings.TrimSpace(language))
		if language == "" {
			return fmt.Errorf("语言不能为空")
		}
		if !binding.Enabled {
			continue
		}
		name := strings.TrimSpace(binding.Voice)
		if name == "" {
			return fmt.Errorf("语言 %s 已启用但未选择音色", language)
		}
		voice, ok := tts.FindVoice(voices, name)
		if !ok {
			return fmt.Errorf("音色 %q 不存在", name)
		}
		if voice.Language != "" && voice.Language != tts.NormalizeLanguage(language) {
			return fmt.Errorf("音色 %q 的语言是 %s，与绑定的 %s 不一致", name, voice.Language, language)
		}
	}
	return nil
}

func ensureEngineManager() *tts.EngineManager {
	specs := tts.LoadEngines(config.ResolvePath(config.AppConfig.TTS.EngineDir))
	manager := tts.InitSharedEngineManager(specs, tts.EngineManagerOptions{})
	if manager != nil {
		manager.SetStartupTimeout(time.Duration(config.AppConfig.TTS.StartupTimeoutSec) * time.Second)
	}
	return manager
}

func engineStatuses() []tts.EngineStatus {
	mgr := ensureEngineManager()
	if mgr == nil {
		return nil
	}
	all := mgr.Statuses()
	out := make([]tts.EngineStatus, 0, len(all))
	for _, status := range all {
		// 专用翻译资产单独在「专用翻译模型」区展示，不混进 TTS 引擎卡。
		if status.Type == "translate" {
			continue
		}
		out = append(out, status)
	}
	return out
}

func freeVramMiB() int {
	if free, err := tts.NvidiaFreeMiB(); err == nil {
		return free
	}
	return -1
}

func previewProviderConfig(kind string) tts.Config {
	cfg := config.AppConfig.TTS
	if kind == "cloud" {
		return previewCloudConfig("", "", "", "", "", nil)
	}
	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" && strings.TrimSpace(cfg.EngineID) != "" {
		for _, spec := range tts.LoadEngines(config.ResolvePath(cfg.EngineDir)) {
			if spec.ID == cfg.EngineID && spec.Port > 0 {
				baseURL = fmt.Sprintf("http://127.0.0.1:%d", spec.Port)
				break
			}
		}
	}
	return tts.Config{
		Enabled:         true,
		Provider:        "local",
		BaseURL:         baseURL,
		RefAudioPath:    cfg.RefAudioPath,
		PromptText:      cfg.PromptText,
		PromptLang:      cfg.PromptLang,
		Speed:           cfg.Speed,
		StreamingMode:   cfg.StreamingMode,
		TimeoutSec:      cfg.TimeoutSec,
		ProbeTimeoutSec: cfg.ProbeTimeoutSec,
	}
}

func applyTTSConfig(values map[string]any) {
	cfg := &config.AppConfig.TTS
	for key, value := range values {
		switch key {
		case "enabled":
			if v, ok := value.(bool); ok {
				cfg.Enabled = v
			}
		case "provider":
			if v, ok := value.(string); ok {
				cfg.Provider = v
			}
		case "base_url":
			if v, ok := value.(string); ok {
				cfg.BaseURL = v
			}
		case "voice_map":
			if v, ok := value.(map[string]config.TTSVoiceBinding); ok {
				cfg.VoiceMap = v
			}
		case "default_language":
			if v, ok := value.(string); ok {
				cfg.DefaultLanguage = v
			}
		case "speed":
			if v, ok := value.(float64); ok {
				cfg.Speed = v
			}
		case "cloud_provider":
			if v, ok := value.(string); ok {
				cfg.CloudProvider = v
			}
		case "cloud_vendor":
			if v, ok := value.(string); ok {
				cfg.CloudVendor = v
			}
		case "cloud_extra":
			if v, ok := value.(map[string]string); ok {
				cfg.CloudExtra = v
			}
		case "cloud_base_url":
			if v, ok := value.(string); ok {
				cfg.CloudBaseURL = v
			}
		case "cloud_api_key":
			if v, ok := value.(string); ok {
				cfg.CloudAPIKey = v
			}
		case "cloud_model":
			if v, ok := value.(string); ok {
				cfg.CloudModel = v
			}
		case "cloud_voice_id":
			if v, ok := value.(string); ok {
				cfg.CloudVoiceID = v
			}
		}
	}
	tts.SetDefaultVoices(tts.LoadVoices(config.ResolvePath(cfg.VoicesDir)))
}

func updateEngineSpec(id string, idleTimeoutSec *int, prewarm *bool, unloadMode *string) error {
	mgr := ensureEngineManager()
	spec, ok := mgr.Spec(id)
	if !ok {
		return fmt.Errorf("未知引擎 %s", id)
	}
	path := spec.SourcePath
	if path == "" {
		return fmt.Errorf("引擎 %s 缺少 engine.yaml 路径", id)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return err
	}
	if len(doc.Content) == 0 {
		return fmt.Errorf("engine.yaml 是空的")
	}
	root := doc.Content[0]
	if idleTimeoutSec != nil {
		yamlMapSet(root, "idle_timeout_sec", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprintf("%d", *idleTimeoutSec)})
		spec.IdleTimeout = *idleTimeoutSec
	}
	if prewarm != nil {
		preNode := yamlMapEnsure(root, "prewarm", yaml.MappingNode)
		yamlMapSet(preNode, "enabled", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: fmt.Sprintf("%t", *prewarm)})
		spec.Prewarm.Enabled = *prewarm
	}
	if unloadMode != nil {
		mode := strings.ToLower(strings.TrimSpace(*unloadMode))
		if mode != "process" && mode != "weights" {
			return fmt.Errorf("unload_mode 仅支持 process / weights")
		}
		yamlMapSet(root, "unload_mode", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: mode})
		spec.UnloadMode = mode
	}
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, out, 0644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	mgr.UpdateSpec(spec)
	return nil
}

// handleTTSTranslate 只读展示专用翻译资产，并支持用资产试跑一句。
// 通用模型池不再参与翻译，PUT 明确拒绝，避免页面产生“可切换模型”的误解。
func (s *Server) handleTTSTranslate(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case "GET":
		assets := loadTranslateAssetsWithStatus()
		jsonResponse(w, map[string]any{
			"success":       true,
			"translate_dir": config.AppConfig.TTS.TranslateDir,
			"assets":        assets,
			"available":     len(assets) > 0,
		})
	case "PUT":
		jsonError(w, 400, "翻译模型不再从模型池选择；请把专用资产放到 models/translate/<name>/ 下")
	case "POST":
		var req struct {
			Text   string `json:"text"`
			Source string `json:"source"`
			Target string `json:"target"`
		}
		if err := readJSON(r, &req); err != nil {
			jsonErrorKind(w, 400, "param", fmt.Sprintf("JSON 解析失败: %v", err))
			return
		}
		req.Text = strings.TrimSpace(req.Text)
		if req.Text == "" {
			req.Text = "今天的天气很好，我们一起去散步吧。"
		}
		req.Source = tts.NormalizeLanguage(req.Source)
		req.Target = tts.NormalizeLanguage(req.Target)
		if req.Source == "" {
			req.Source = "zh"
		}
		if req.Target == "" {
			req.Target = "ja"
		}
		assets := tts.LoadTranslateAssets(
			config.ResolvePath(config.AppConfig.TTS.TranslateDir),
			config.ResolvePath(config.AppConfig.TTS.TranslateEnginePath))
		if len(assets) == 0 {
			jsonErrorKind(w, 503, "translate_unavailable",
				"没有发现专用翻译资产：请把 translate.yaml + gguf 放到 models/translate/<name>/；本次不会使用通用模型")
			return
		}
		manager := tts.AddSharedEngineSpecs(tts.TranslateEngineSpecs(assets))
		translator := tts.NewAssetTranslator(assets, manager)
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		started := time.Now()
		translated, err := translator.Translate(ctx, req.Text, req.Source, req.Target)
		if err != nil {
			if errors.Is(err, tts.ErrTranslateUnavailable) {
				jsonErrorKind(w, 503, "translate_unavailable",
					fmt.Sprintf("专用翻译模型不可用：%s", tts.TranslateUnavailableReason(err)))
				return
			}
			jsonErrorKind(w, 500, "translate_error", fmt.Sprintf("试跑失败: %v", err))
			return
		}
		jsonResponse(w, map[string]any{
			"success":     true,
			"translated":  translated,
			"source":      req.Source,
			"target":      req.Target,
			"duration_ms": time.Since(started).Milliseconds(),
		})
	default:
		jsonError(w, 405, "Method not allowed")
	}
}

// loadTranslateAssetsWithStatus 把资产与共享引擎状态合并，页面只读展示。
func loadTranslateAssetsWithStatus() []map[string]any {
	assets := tts.LoadTranslateAssets(
		config.ResolvePath(config.AppConfig.TTS.TranslateDir),
		config.ResolvePath(config.AppConfig.TTS.TranslateEnginePath))
	mgr := tts.AddSharedEngineSpecs(tts.TranslateEngineSpecs(assets))
	states := map[string]string{}
	if mgr != nil {
		for _, status := range mgr.Statuses() {
			states[status.ID] = status.State
		}
	}
	out := make([]map[string]any, 0, len(assets))
	for _, asset := range assets {
		languages := make([]map[string]string, 0, len(asset.Languages))
		for _, pair := range asset.Languages {
			languages = append(languages, map[string]string{"source": pair.Source, "target": pair.Target})
		}
		state := states[asset.EngineID()]
		if state == "" {
			state = "stopped"
		}
		out = append(out, map[string]any{
			"name":             asset.Name,
			"display_name":     asset.DisplayName,
			"engine_id":        asset.EngineID(),
			"model_path":       asset.ModelPath,
			"engine_path":      asset.EnginePath,
			"port":             asset.Port,
			"languages":        languages,
			"idle_timeout_sec": asset.IdleTimeout,
			"priority":         asset.Priority,
			"vram_mb":          asset.ResourceHint.VramMB,
			"state":            state,
			"warning":          asset.Warning,
		})
	}
	return out
}

// saveTTSSection 只修改 config.yaml 的 tts 段，保留注释与其他配置。
func saveTTSSection(values map[string]any) error {
	path := config.GetConfigPath()
	if path == "" {
		path = findConfigYAMLPath()
	}
	if path == "" {
		return fmt.Errorf("config.yaml 未找到")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("解析 config.yaml 失败: %w", err)
	}
	if len(doc.Content) == 0 {
		return fmt.Errorf("config.yaml 是空的")
	}
	root := doc.Content[0]
	ttsNode := yamlMapEnsure(root, "tts", yaml.MappingNode)
	for key, value := range values {
		node := &yaml.Node{}
		if err := node.Encode(value); err != nil {
			return err
		}
		yamlMapSet(ttsNode, key, node)
	}
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, out, 0644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

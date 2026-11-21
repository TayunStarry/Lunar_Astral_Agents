package processor

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"YaraFlow/internal/config"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/paths"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/types"
	"YaraFlow/internal/tts"
	"YaraFlow/internal/webui"
)

// voiceOutput 把"本轮用语音"的意图落到一次真实合成。
// 它不参与 Planner 的工具调用，只在回复文本生成之后执行。
type voiceOutput struct {
	provider         tts.Provider
	translator       tts.TranslateProvider
	config           config.TTSConfig
	defaultLanguage  string
	translateTimeout time.Duration
	voices           []tts.VoiceProfile
	engines          []tts.EngineSpec
	engineID         string
	engineManager    *tts.EngineManager
	prepareMu        sync.Mutex
	preparing        map[string]bool
}

func newVoiceOutput(cfg *config.Config) *voiceOutput {
	v := &voiceOutput{config: cfg.TTS, preparing: make(map[string]bool)}
	v.config.RefAudioPath = config.ResolvePath(cfg.TTS.RefAudioPath)
	v.engines = tts.LoadEngines(config.ResolvePath(cfg.TTS.EngineDir))
	v.voices = tts.LoadVoices(config.ResolvePath(cfg.TTS.VoicesDir))
	tts.SetDefaultVoices(v.voices)
	v.translateTimeout = time.Duration(cfg.TTS.TranslateTimeoutSec) * time.Second
	if v.translateTimeout <= 0 {
		v.translateTimeout = 20 * time.Second
	}
	v.defaultLanguage = tts.NormalizeLanguage(cfg.LocalChat.VoiceLanguage)
	if v.defaultLanguage == "" {
		v.defaultLanguage = tts.NormalizeLanguage(cfg.TTS.DefaultLanguage)
	}
	baseURL := strings.TrimSpace(cfg.TTS.BaseURL)
	engineID := strings.TrimSpace(cfg.TTS.EngineID)
	// 引擎模式下端口来自 engine.yaml；base_url 留空时按端口推导，避免“有引擎但连不上”。
	if baseURL == "" && engineID != "" {
		for _, spec := range v.engines {
			if spec.ID == engineID && spec.Port > 0 {
				baseURL = fmt.Sprintf("http://127.0.0.1:%d", spec.Port)
				break
			}
		}
	}
	provider, err := tts.NewProvider(tts.Config{
		Enabled:          cfg.TTS.Enabled,
		Provider:         cfg.TTS.Provider,
		BaseURL:          baseURL,
		TimeoutSec:       cfg.TTS.TimeoutSec,
		ProbeTimeoutSec:  cfg.TTS.ProbeTimeoutSec,
		RefAudioPath:     cfg.TTS.RefAudioPath,
		PromptText:       cfg.TTS.PromptText,
		PromptLang:       cfg.TTS.PromptLang,
		Speed:            cfg.TTS.Speed,
		StreamingMode:    cfg.TTS.StreamingMode,
		TextSplitMethod:  cfg.TTS.TextSplitMethod,
		FragmentInterval: cfg.TTS.FragmentInterval,
		CacheDir:         cfg.TTS.CacheDir,
		WarmupText:       cfg.TTS.WarmupText,
		WarmupLanguage:   cfg.TTS.WarmupLanguage,
		APIKey:           cfg.TTS.CloudAPIKey,
		Model:            cfg.TTS.CloudModel,
		VoiceID:          cfg.TTS.CloudVoiceID,
	})
	if err != nil {
		logger.Sugar.Infow("[语音输出] TTS 未就绪", "reason", err.Error())
		return v
	}
	v.provider = provider
	v.engineID = strings.TrimSpace(cfg.TTS.EngineID)
	if v.engineID != "" {
		for _, spec := range v.engines {
			if spec.ID != v.engineID {
				continue
			}
			v.engineManager = tts.InitSharedEngineManager(v.engines, tts.EngineManagerOptions{
				Warmup: v.warmup,
			})
			if v.engineManager != nil {
				v.engineManager.SetStartupTimeout(time.Duration(cfg.TTS.StartupTimeoutSec) * time.Second)
				v.engineManager.SetWarmup(v.warmup)
			}
			logger.Sugar.Infow("[语音输出] 引擎生命周期已接管", "engine", v.engineID)
			break
		}
	}
	tts.SetVoicePrepareHook(v.PrepareLanguage)
	assets := tts.LoadTranslateAssets(
		config.ResolvePath(cfg.TTS.TranslateDir),
		config.ResolvePath(cfg.TTS.TranslateEnginePath))
	if len(assets) > 0 {
		tts.AddSharedEngineSpecs(tts.TranslateEngineSpecs(assets))
		if manager := tts.SharedEngineManager(); manager != nil {
			v.translator = tts.NewAssetTranslator(assets, manager)
			logger.Sugar.Infow("[语音输出] 专用翻译资产已就绪", "count", len(assets))
		}
	}
	if v.translator == nil {
		// 开源默认不带翻译资产：不偷偷用通用模型，直接按原文语言合成。
		logger.Sugar.Infow("[语音输出] translate_unavailable",
			"reason", "no_translate_asset", "dir", cfg.TTS.TranslateDir)
	}
	return v
}

// Warmup 等服务就绪后先合成一条固定短句，把首条冷启动成本从用户请求里挪走。
func (v *voiceOutput) Warmup(ctx context.Context) {
	if v == nil {
		return
	}
	if v.engineManager != nil {
		// 只接管已经在跑的外部实例并预热；服务没起就不主动占用显存，
		// 等第一次真正用语音时再由 Ensure 启动并预热。
		v.engineManager.AdoptIfRunning(ctx, v.engineID)
		return
	}
	if err := v.warmup(ctx, tts.EngineSpec{}); err != nil {
		logger.Sugar.Warnw("[语音输出] TTS 预热未完成",
			"reason", tts.PrewarmReason(err), "error", err)
	}
}

// EngineReady 引擎是否已加载（可能仍在预热，provider 会串行排队）。
func (v *voiceOutput) EngineReady() bool {
	if v == nil || v.engineManager == nil {
		return true
	}
	return v.engineManager.Ready(v.engineID)
}

// PrepareLanguage send_voice 调用时异步拉起引擎；同一语言重复调用只跑一次。
// 加载与预热都在后台完成，工具确认语立即返回。
func (v *voiceOutput) PrepareLanguage(language string) {
	if v == nil || v.engineManager == nil {
		return
	}
	language = tts.NormalizeLanguage(language)
	if language == "" {
		return
	}
	v.prepareMu.Lock()
	if v.preparing[language] {
		v.prepareMu.Unlock()
		return
	}
	v.preparing[language] = true
	v.prepareMu.Unlock()
	defer func() {
		v.prepareMu.Lock()
		delete(v.preparing, language)
		v.prepareMu.Unlock()
	}()

	started := time.Now()
	logger.Sugar.Infow("[语音输出] 引擎拉起触发",
		"engine", v.engineID, "language", language, "at_ms", started.UnixMilli())
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	if err := v.engineManager.Ensure(ctx, v.engineID); err != nil {
		logger.Sugar.Warnw("[语音输出] 引擎拉起失败",
			"engine", v.engineID, "language", language,
			"elapsed_ms", time.Since(started).Milliseconds(), "error", err)
		return
	}
	v.engineManager.Touch(v.engineID)
	if err := v.engineManager.PrewarmError(v.engineID); err != nil {
		// 引擎能跑但预热失败：语音请求会直接降级文字，这里把原因提前暴露出来。
		logger.Sugar.Warnw("[语音输出] 引擎已就绪但预热失败，语音将降级",
			"engine", v.engineID, "language", language,
			"reason", tts.PrewarmReason(err), "error", err)
	}
	logger.Sugar.Infow("[语音输出] 引擎就绪",
		"engine", v.engineID, "language", language,
		"ready_ms", time.Since(started).Milliseconds(), "ready_at_ms", time.Now().UnixMilli())
}

// waitEngineReady 合成前等待引擎就绪；超时上限可配（默认 30s），超时走 voice_fallback。
func (v *voiceOutput) waitEngineReady(ctx context.Context, language string) error {
	if v == nil || v.engineManager == nil {
		return nil
	}
	if v.engineManager.Ready(v.engineID) {
		v.engineManager.Touch(v.engineID)
		return nil
	}
	limit := time.Duration(config.AppConfig.TTS.ReadyWaitSec) * time.Second
	if limit <= 0 {
		limit = 30 * time.Second
	}
	// 工具没触发时（例如群聊直接语音）也补一次异步拉起。
	tts.PrepareVoiceAsync(language)
	started := time.Now()
	deadline := started.Add(limit)
	for {
		if v.engineManager.Ready(v.engineID) {
			v.engineManager.Touch(v.engineID)
			logger.Sugar.Infow("[语音输出] 等待引擎就绪完成",
				"engine", v.engineID, "waited_ms", time.Since(started).Milliseconds())
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: 等待引擎就绪超时 %s", tts.ErrNotReady, limit)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// currentDefaultLanguage 读内存配置，语音设置保存后无需重启即可生效。
func (v *voiceOutput) currentDefaultLanguage() string {
	lang := tts.NormalizeLanguage(config.AppConfig.LocalChat.VoiceLanguage)
	if lang == "" {
		lang = tts.NormalizeLanguage(config.AppConfig.TTS.DefaultLanguage)
	}
	if lang == "" {
		lang = v.defaultLanguage
	}
	return lang
}

// currentVoices 优先用运行时刷新过的音色库，新增 voices/*.yaml 后不必重启。
func (v *voiceOutput) currentVoices() []tts.VoiceProfile {
	if voices := tts.DefaultVoices(); len(voices) > 0 {
		return voices
	}
	return v.voices
}

// voicePiece 一段待合成的文本及其目标语言。
type voicePiece struct {
	text     string
	language string
}

// VoiceChunk 一段已合成的音频；本地聊天按段落盘并通过 SSE 渐进下发。
type VoiceChunk struct {
	Index       int
	Total       int
	Audio       []byte
	Format      string
	Language    string
	DurationMs  int64
	MessageText string // 本轮完整语音消息文本，供 SSE voice_chunk 直接展示
}

// VoiceSynthesis 一次完整语音合成结果；Parts 保留每段音频，供本地分段或群聊拼接。
type VoiceSynthesis struct {
	Parts       [][]byte
	Format      string
	Language    string
	Chunks      int
	Pieces      int
	Texts       []string // 实际送去合成的分段文本（翻译后）
	MessageText string   // 落库/推送用的通用语音消息文本
}

// Synthesize 解析目标语言 → 按句翻译/合成 → 拼接 WAV。返回实际合成语言，便于日志核对。
func (v *voiceOutput) Synthesize(ctx context.Context, text string, intent *types.VoiceRequest) ([]byte, string, string, error) {
	result, err := v.SynthesizeProgressive(ctx, text, intent, nil)
	if err != nil {
		return nil, "", "", err
	}
	audio, err := concatWAV(result.Parts)
	if err != nil {
		return nil, "", result.Language, err
	}
	return audio, result.Format, result.Language, nil
}

// errVoiceSkipped 全部分段都因翻译失败被跳过；调用方按语音失败降级成文字。
var errVoiceSkipped = errors.New("voice skipped")

// errVoiceUnreadable 清洗后没有任何可朗读内容（整段是 emoji / 链接 / 代码）；同样降级文字。
var errVoiceUnreadable = errors.New("voice unreadable")

// voiceTranslateMinLenRatio 中/日译文的长度下限（相对原文）。
// 中文和日文信息密度接近，正常翻译只会变长；低于六成基本是整句或从句被吞掉。
// 英语按词计、字符数天然更短，所以这个比例只用于 zh/ja 目标。
const voiceTranslateMinLenRatio = 0.6

// errTranslateTooShort 译文明显短于原文；与翻译失败同路径处理（跳过该段）。
var errTranslateTooShort = errors.New("translate_len_guard")

// voiceTranslateMaxLenRatio / voiceTranslateMaxLenFloor 译文长度上限（相对原文 / 绝对字数）。
// 短原文被 1.8B 翻译模型把提示词当真输出时会膨胀到 80+ 字，正常译文远低于此。
const (
	voiceTranslateMaxLenRatio = 4.0
	voiceTranslateMaxLenFloor = 40
)

// errTranslateTooLong 译文异常膨胀（多半是把指令/说明当成译文）；与翻译失败同路径处理。
var errTranslateTooLong = errors.New("translate_len_guard_too_long")

// SynthesizeProgressive 先完成翻译并切好段，再逐段合成；每段完成立即回调。
// total 在开始合成前已确定，SSE 的 voice_chunk 能带准确的 index/total。
func (v *voiceOutput) SynthesizeProgressive(ctx context.Context, text string, intent *types.VoiceRequest, onChunk func(VoiceChunk)) (*VoiceSynthesis, error) {
	if v == nil || v.provider == nil {
		return nil, fmt.Errorf("tts 未启用")
	}
	if intent == nil {
		return nil, fmt.Errorf("没有语音意图")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, fmt.Errorf("回复文本为空")
	}
	targetBase := tts.NormalizeLanguage(intent.Language)
	if targetBase == "" {
		targetBase = v.currentDefaultLanguage()
	}
	sourceOverall := detectVoiceLanguage(text)
	chunks := splitVoiceChunks(text, 40)
	if len(chunks) == 0 {
		return nil, fmt.Errorf("回复文本为空")
	}

	var translateMs int64
	translatedSegments := 0
	skippedSegments := 0
	unreadableSegments := 0
	var pieces []voicePiece
	for index, chunk := range chunks {
		// 先转成可朗读文本：展示原文不受影响，TTS 只拿清洗后的这句。
		chunk = voiceSpeakable(chunk)
		if chunk == "" {
			unreadableSegments++
			logger.Sugar.Infow("[语音输出] 语音段落不可朗读，已跳过", "chunk", index+1)
			continue
		}
		source, sourceConfident := detectVoiceLanguageConfident(chunk)
		target := targetBase
		if target == "" {
			if source != "" {
				target = source
			} else {
				target = "en"
			}
		}
		chunkText := chunk
		// 源语言由字符集粗判；检测不确定时明确不猜：不翻译、按原文合成并记日志。
		if !sourceConfident {
			logger.Sugar.Warnw("[语音输出] translate_unavailable",
				"reason", "language_unknown", "source", source, "target", target, "chunk", index+1)
		} else if source != target {
			if v.translator == nil {
				// 没有翻译资产时不能拿目标语语音念原文：跳过该段，整轮全失败则降级文字。
				logger.Sugar.Warnw("[语音输出] voice_skipped",
					"reason", "translate_failed", "detail", "no_translate_asset",
					"source", source, "target", target, "chunk", index+1,
					"text", voiceTextPreview(chunk, 30))
				skippedSegments++
				continue
			} else {
				translateSource := source
				translateCtx, cancel := context.WithTimeout(ctx, v.translateTimeout)
				started := time.Now()
				translated, err := v.translator.Translate(translateCtx, chunkText, translateSource, target)
				cancel()
				translateMs += time.Since(started).Milliseconds()
				if err == nil {
					translated = strings.TrimSpace(translated)
					switch {
					case translated == "":
						err = fmt.Errorf("翻译结果为空")
					case !translationLooksLikeTarget(translated, target):
						err = fmt.Errorf("译文未通过语言检查")
					case translationTooShort(chunkText, translated, target):
						err = fmt.Errorf("%w: 译文 %d 字 / 原文 %d 字",
							errTranslateTooShort, len([]rune(translated)), len([]rune(chunkText)))
					case translationTooLong(chunkText, translated, target):
						err = fmt.Errorf("%w: 译文 %d 字 / 原文 %d 字",
							errTranslateTooLong, len([]rune(translated)), len([]rune(chunkText)))
					}
				}
				if err != nil {
					// 翻译失败时原文与目标语音语种不匹配，宁可少发一段，也不念出错误口音。
					detail := translateFallbackReason(err)
					if errors.Is(err, tts.ErrTranslateUnavailable) {
						detail = tts.TranslateUnavailableReason(err)
					}
					logger.Sugar.Warnw("[语音输出] voice_skipped",
						"reason", "translate_failed", "detail", detail,
						"source", source, "target", target, "chunk", index+1,
						"text", voiceTextPreview(chunk, 30), "error", err)
					skippedSegments++
					continue
				} else {
					logger.Sugar.Infow("[语音输出] 已翻译后再合成",
						"source", source, "target", target, "chunk", index+1,
						"text_len", len([]rune(chunkText)), "translated_len", len([]rune(translated)))
					chunkText = translated
					translatedSegments++
				}
			}
		}
		for _, piece := range splitVoiceChunks(chunkText, 40) {
			pieces = append(pieces, voicePiece{text: piece, language: target})
		}
	}
	if len(pieces) == 0 {
		if skippedSegments > 0 {
			return nil, fmt.Errorf("%w: 翻译失败，%d 段已跳过", errVoiceSkipped, skippedSegments)
		}
		if unreadableSegments > 0 {
			return nil, fmt.Errorf("%w: %d 段没有可朗读内容", errVoiceUnreadable, unreadableSegments)
		}
		return nil, fmt.Errorf("回复文本为空")
	}
	// 首段控制在 28 字以内：给首声延迟留一点余量，同时让常见短句（≤28 字）保持单段合成，
	// 避免 24–28 字回复被劈成两次请求、在逗号处留下 0.4 s 拼接缝（对比 out_ref2 单段听感的结论）。
	pieces = capFirstVoicePiece(pieces, 28)
	// 音色解析放在等引擎之前：语言没有可用音色时立即降级，不必空等 30 秒。
	requests := make([]tts.Request, len(pieces))
	for index, piece := range pieces {
		request, err := v.buildVoiceRequest(piece, intent)
		if err != nil {
			return nil, err
		}
		requests[index] = request
	}
	// 翻译与切段先做，期间引擎继续在后台加载；这里再等到就绪才开始合成。
	if err := v.waitEngineReady(ctx, targetBase); err != nil {
		return nil, err
	}
	texts := voicePieceTexts(pieces)
	messageText := voiceMessageTextForPieces(pieces)

	var parts [][]byte
	format := "wav"
	var ttsMs int64
	synthLanguages := make(map[string]bool)
	for index, piece := range pieces {
		started := time.Now()
		request := requests[index]
		result, err := v.provider.Synthesize(ctx, request)
		ttsMs += time.Since(started).Milliseconds()
		if err != nil {
			return nil, fmt.Errorf("第 %d 段合成失败: %w", index+1, err)
		}
		parts = append(parts, result.Audio)
		synthLanguages[piece.language] = true
		if result.Format != "" {
			format = result.Format
		}
		if onChunk != nil {
			onChunk(VoiceChunk{
				Index:       index + 1,
				Total:       len(pieces),
				Audio:       result.Audio,
				Format:      result.Format,
				Language:    piece.language,
				DurationMs:  wavDurationMs(result.Audio),
				MessageText: messageText,
			})
		}
	}

	language := targetBase
	if language == "" {
		language = sourceOverall
	}
	if len(synthLanguages) == 1 {
		for lang := range synthLanguages {
			language = lang
		}
	} else if len(synthLanguages) > 1 {
		language = "mixed"
	}
	logger.Sugar.Infow("[语音合成] 分句完成",
		"segments", len(chunks), "source_chars", len([]rune(text)),
		"translated_segments", translatedSegments, "skipped_segments", skippedSegments,
		"unreadable_segments", unreadableSegments,
		"language", language, "translate_ms", translateMs, "tts_ms", ttsMs,
		"pieces", len(pieces))
	return &VoiceSynthesis{
		Parts: parts, Format: format, Language: language,
		Chunks: len(chunks), Pieces: len(pieces),
		Texts: texts, MessageText: messageText,
	}, nil
}

// buildVoiceRequest 解析一段文本的音色参数：显式音色 → voice_map 绑定 → 基础配置。
// 预热与正式合成共用这一套解析，避免预热绕过 voice.yaml 拿不到 ref_audio_path。
func (v *voiceOutput) buildVoiceRequest(piece voicePiece, intent *types.VoiceRequest) (tts.Request, error) {
	request := tts.Request{
		Text:          piece.text,
		Language:      piece.language,
		Speed:         intent.Speed,
		Emotion:       intent.Emotion,
		RefAudioPath:  v.config.RefAudioPath,
		PromptText:    v.config.PromptText,
		PromptLang:    v.config.PromptLang,
		StreamingMode: v.config.StreamingMode,
		VoiceID:       config.AppConfig.TTS.CloudVoiceID,
	}
	voiceApplied := false
	// 显式音色优先；自动语音只用 voice_map 里绑定且启用的音色，不按语言猜。
	if voice, ok := tts.FindVoice(v.currentVoices(), intent.Voice); ok {
		request = applyVoiceProfile(request, voice)
		voiceApplied = true
	} else if voiceName, ok := config.AppConfig.TTS.VoiceFor(piece.language); ok {
		if voice, found := tts.FindVoice(v.currentVoices(), voiceName); found {
			request = applyVoiceProfile(request, voice)
			voiceApplied = true
		}
	}
	if !voiceApplied && v.config.Provider == "local" && strings.TrimSpace(v.config.RefAudioPath) == "" {
		return request, fmt.Errorf("%w: 未配置%s音色", tts.ErrVoiceNotConfigured, voiceLanguageName(piece.language))
	}
	return request, nil
}

// applyVoiceProfile 把音色的参考音频注入请求；速度只在调用方未显式指定时补默认值。
func applyVoiceProfile(request tts.Request, voice tts.VoiceProfile) tts.Request {
	request.RefAudioPath = voice.RefAudioPath
	request.PromptText = voice.PromptText
	request.PromptLang = voice.PromptLang
	if request.Speed <= 0 && voice.Speed > 0 {
		request.Speed = voice.Speed
	}
	return request
}

// voiceRequestForProfile 用指定音色构造请求，预热回落时用；语言跟随音色，保证文本与参考音频同语种。
func (v *voiceOutput) voiceRequestForProfile(voice tts.VoiceProfile) tts.Request {
	language := tts.NormalizeLanguage(voice.Language)
	request := tts.Request{
		Language:      language,
		Speed:         voice.Speed,
		StreamingMode: v.config.StreamingMode,
		VoiceID:       config.AppConfig.TTS.CloudVoiceID,
	}
	if request.Speed <= 0 {
		request.Speed = 1
	}
	return applyVoiceProfile(request, voice)
}

// warmupRequest 用正式合成的音色解析构造预热参数；预热语言没有可用音色时，
// 依次回落到引擎的 default_voice、TTS 默认语言绑定，保证预热的就是第一条真实语音的参考音频。
func (v *voiceOutput) warmupRequest(language, defaultVoice string) (tts.Request, bool, error) {
	request, err := v.buildVoiceRequest(voicePiece{language: language}, &types.VoiceRequest{})
	if err == nil {
		return request, false, nil
	}
	if !errors.Is(err, tts.ErrVoiceNotConfigured) {
		return request, false, err
	}
	if voice, ok := tts.FindVoice(v.currentVoices(), defaultVoice); ok && strings.TrimSpace(voice.RefAudioPath) != "" {
		logger.Sugar.Infow("[语音输出] 预热音色回落",
			"requested", language, "fallback_voice", voice.Name,
			"ref_audio_path", voice.RefAudioPath)
		return v.voiceRequestForProfile(voice), true, nil
	}
	defaultLanguage := tts.NormalizeLanguage(config.AppConfig.TTS.DefaultLanguage)
	if defaultLanguage != "" && defaultLanguage != language {
		if fallback, fallbackErr := v.buildVoiceRequest(voicePiece{language: defaultLanguage}, &types.VoiceRequest{}); fallbackErr == nil {
			logger.Sugar.Infow("[语音输出] 预热音色回落",
				"requested", language, "fallback_language", defaultLanguage,
				"ref_audio_path", fallback.RefAudioPath)
			return fallback, true, nil
		}
	}
	return request, false, err
}

// warmup 按引擎实际要用的音色预热；失败返回可诊断错误，由引擎管理器记录并降级。
func (v *voiceOutput) warmup(ctx context.Context, spec tts.EngineSpec) error {
	if v == nil || v.provider == nil {
		return nil
	}
	language := tts.NormalizeLanguage(spec.Prewarm.Language)
	if language == "" {
		language = tts.NormalizeLanguage(config.AppConfig.TTS.WarmupLanguage)
	}
	request, fellBack, err := v.warmupRequest(language, spec.DefaultVoice)
	if err != nil {
		return err
	}
	// 回落后语言跟着音色走，不能再套用中文预热句；交给 LocalHTTP 按语言选默认短句。
	if !fellBack {
		request.Text = strings.TrimSpace(spec.Prewarm.Text)
		if request.Text == "" {
			request.Text = strings.TrimSpace(config.AppConfig.TTS.WarmupText)
		}
	}
	if warmer, ok := v.provider.(tts.VoiceWarmer); ok {
		return warmer.WarmupWith(ctx, request)
	}
	if warmer, ok := v.provider.(tts.Warmer); ok {
		return warmer.Warmup(ctx)
	}
	return nil
}

// maxCharsForIntent 解析目标语言并返回语音字数上限；text 为空时 auto 回落到配置偏好。
func (v *voiceOutput) maxCharsForIntent(intent *types.VoiceRequest, text string) int {
	lang := tts.NormalizeLanguage(intent.Language)
	if lang == "" {
		lang = v.currentDefaultLanguage()
	}
	if lang == "" && text != "" {
		lang = detectVoiceLanguage(text)
	}
	return v.config.MaxCharsFor(lang)
}

// LimitText 按句截断到语音上限；不会把一句话截成半句，正文末尾也不加省略号。
func (v *voiceOutput) LimitText(text string, intent *types.VoiceRequest) string {
	if v == nil || intent == nil {
		return text
	}
	max := v.maxCharsForIntent(intent, text)
	trimmed, changed := truncateVoiceText(text, max)
	if changed {
		logger.Sugar.Infow("[语音输出] 语音文本按句截断",
			"max_chars", max, "original_chars", len([]rune(text)),
			"kept_chars", len([]rune(trimmed)), "preview", types.Truncate(trimmed, 120))
	}
	return trimmed
}

// splitVoiceSentences 只按句末标点切分，不做长度硬切。
func splitVoiceSentences(text string) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	var sentences []string
	var b strings.Builder
	for _, r := range text {
		b.WriteRune(r)
		if isVoiceBoundary(r) {
			if s := strings.TrimSpace(b.String()); s != "" {
				sentences = append(sentences, s)
			}
			b.Reset()
		}
	}
	if s := strings.TrimSpace(b.String()); s != "" {
		sentences = append(sentences, s)
	}
	return sentences
}

// truncateVoiceText 按整句累加，超过 max 就停在上一句；首句本身超长时保留整句，不切半句。
func truncateVoiceText(text string, max int) (string, bool) {
	text = strings.TrimSpace(text)
	if max <= 0 || len([]rune(text)) <= max {
		return text, false
	}
	sentences := splitVoiceSentences(text)
	var b strings.Builder
	count := 0
	for _, sentence := range sentences {
		length := len([]rune(sentence))
		if count > 0 && count+length > max {
			break
		}
		b.WriteString(sentence)
		count += length
		if count >= max {
			break
		}
	}
	trimmed := strings.TrimSpace(b.String())
	if trimmed == "" || trimmed == text {
		// 整段只有一句且超长：优先按逗号/顿号截取完整小句；仍超限才硬切到上限。
		if clause := truncateByClauses(text, max); clause != "" && len([]rune(clause)) <= max {
			return clause, true
		}
		runes := []rune(text)
		if len(runes) > max {
			return strings.TrimSpace(string(runes[:max])), true
		}
		return text, false
	}
	return trimmed, true
}

// truncateByClauses 按逗号/顿号等小句边界累加，返回不超过 max 的最长前缀。
func truncateByClauses(text string, max int) string {
	var b strings.Builder
	count := 0
	lastGood := ""
	for _, r := range text {
		b.WriteRune(r)
		count++
		if r == '，' || r == '、' || r == ',' || r == '；' || r == ';' {
			if count <= max {
				lastGood = strings.TrimSpace(b.String())
			}
		}
		if count >= max {
			break
		}
	}
	return lastGood
}

func wavDurationMs(data []byte) int64 {
	info, err := parseWAV(data)
	if err != nil {
		return 0
	}
	bytesPerSecond := info.sampleRate * info.channels * info.bits / 8
	if bytesPerSecond <= 0 {
		return 0
	}
	return int64(len(info.data)) * 1000 / int64(bytesPerSecond)
}

// detectVoiceLanguage 日志/兜底用；严格判断请用 detectVoiceLanguageConfident。
func detectVoiceLanguage(text string) string {
	if language, ok := detectVoiceLanguageConfident(text); ok {
		return language
	}
	return "en"
}

// detectVoiceLanguageConfident 只返回可靠判断：假名→ja、汉字→zh、纯拉丁→en；
// 其他文字（西里尔/阿拉伯等）或只有符号时返回空，明确交给翻译模型处理。
func detectVoiceLanguageConfident(text string) (string, bool) {
	for _, r := range text {
		if unicode.In(r, unicode.Hiragana, unicode.Katakana) {
			return "ja", true
		}
	}
	for _, r := range text {
		if unicode.In(r, unicode.Han) {
			return "zh", true
		}
	}
	hasLatin := false
	hasOtherLetter := false
	for _, r := range text {
		if !unicode.IsLetter(r) {
			continue
		}
		if unicode.In(r, unicode.Latin) {
			hasLatin = true
		} else {
			hasOtherLetter = true
		}
	}
	if hasLatin && !hasOtherLetter {
		return "en", true
	}
	return "", false
}

// capFirstVoicePiece 只压缩第一段到 limit 字以内，优先在逗号/顿号处断开，避免第一声等太久。
func capFirstVoicePiece(pieces []voicePiece, limit int) []voicePiece {
	if len(pieces) == 0 || limit <= 0 {
		return pieces
	}
	runes := []rune(pieces[0].text)
	if len(runes) <= limit {
		return pieces
	}
	cut := limit
	for i := limit - 1; i >= 6; i-- {
		switch runes[i] {
		case '，', '、', ',', '；', ';', '。', '！', '？':
			cut = i + 1
			break
		default:
			continue
		}
		break
	}
	first := strings.TrimSpace(string(runes[:cut]))
	rest := strings.TrimSpace(string(runes[cut:]))
	out := []voicePiece{{text: first, language: pieces[0].language}}
	if rest != "" {
		out = append(out, voicePiece{text: rest, language: pieces[0].language})
	}
	return append(out, pieces[1:]...)
}

// splitVoiceChunks 按句切分并打包成 ≤limit 字的块；单句过长时硬切。
// 日语通常比中文长，先按源文切块，译文超出时再切一次。
func splitVoiceChunks(text string, limit int) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if limit <= 0 {
		limit = 40
	}
	var sentences []string
	var b strings.Builder
	count := 0
	for _, r := range text {
		b.WriteRune(r)
		count++
		if isVoiceBoundary(r) || count >= limit {
			if s := strings.TrimSpace(b.String()); s != "" {
				sentences = append(sentences, s)
			}
			b.Reset()
			count = 0
		}
	}
	if s := strings.TrimSpace(b.String()); s != "" {
		sentences = append(sentences, s)
	}

	var chunks []string
	current := ""
	currentLen := 0
	for _, sentence := range sentences {
		length := len([]rune(sentence))
		if current == "" {
			current = sentence
			currentLen = length
			continue
		}
		if currentLen+length <= limit {
			current += sentence
			currentLen += length
			continue
		}
		chunks = append(chunks, current)
		current = sentence
		currentLen = length
	}
	if current != "" {
		chunks = append(chunks, current)
	}
	return chunks
}

func isVoiceBoundary(r rune) bool {
	switch r {
	case '。', '！', '？', '!', '?', '；', ';', '\n':
		return true
	}
	return false
}

// ---- 可朗读文本清洗 ----

var (
	voiceCodeBlockRe   = regexp.MustCompile("```[\\s\\S]*?```")
	voiceInlineCodeRe  = regexp.MustCompile("`[^`\\n]*`")
	voiceMDLinkRe      = regexp.MustCompile(`\[([^\]]*)\]\([^)\s]*\)`)
	voiceBareURLRe     = regexp.MustCompile(`(?:https?://|www\.)[^\s，。！？、；：）】》]+`)
	voiceHTMLTagRe     = regexp.MustCompile(`</?[a-zA-Z][^>]*>`)
	voiceHeadingRe     = regexp.MustCompile(`(?m)^[ \t]{0,3}(?:#{1,6}|>)[ \t]*`)
	voiceBracketPairRe = regexp.MustCompile(`[（(][^（）()]*[）)]`)
	voiceEmojiRe       = regexp.MustCompile(`[\x{1F000}-\x{1FAFF}\x{2600}-\x{27BF}\x{FE00}-\x{FE0F}\x{200D}]`)
	voiceKaomojiRe     = regexp.MustCompile(`\^_\^|>_<|QAQ|qwq|QwQ|orz|OTZ|TAT|T_T|xd|xD`)
	voiceSpaceRunRe    = regexp.MustCompile(`[ \t]{2,}`)
	// voiceActionPunct 括号里出现这些字符就视为正文，不再当动作描写删掉。
	voiceActionPunct = regexp.MustCompile(`[，。！？、；：,.!?;:…—~]`)
)

// voiceSpeakable 把一段展示文本转成可朗读文本，仅用于 TTS 输入。
// 规则刻意保守：拿不准的一律保留，避免把正经台词吃掉；清洗后为空表示这段不该读。
func voiceSpeakable(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	// 1) 代码整段丢弃：先删代码块，再删行内代码
	text = voiceCodeBlockRe.ReplaceAllString(text, " ")
	text = voiceInlineCodeRe.ReplaceAllString(text, " ")
	// 2) 链接保留文字、丢地址；裸地址只丢地址本身
	text = voiceMDLinkRe.ReplaceAllString(text, "$1")
	text = voiceBareURLRe.ReplaceAllString(text, " ")
	// 3) HTML 标签
	text = voiceHTMLTagRe.ReplaceAllString(text, " ")
	// 4) Markdown 符号
	text = voiceHeadingRe.ReplaceAllString(text, "")
	text = strings.ReplaceAll(text, "**", "")
	text = strings.ReplaceAll(text, "__", "")
	// 5) emoji 与常见颜文字
	text = voiceEmojiRe.ReplaceAllString(text, "")
	text = voiceKaomojiRe.ReplaceAllString(text, "")
	// 6) 括号动作描写：内容短且不含标点才删（如「（叹气）」「(笑)」）
	text = voiceBracketPairRe.ReplaceAllStringFunc(text, func(m string) string {
		inner := strings.TrimPrefix(m, "（")
		inner = strings.TrimPrefix(inner, "(")
		inner = strings.TrimSuffix(inner, "）")
		inner = strings.TrimSuffix(inner, ")")
		inner = strings.TrimSpace(inner)
		if len([]rune(inner)) > 8 || voiceActionPunct.MatchString(inner) {
			return m
		}
		return " "
	})
	// 7) 空白压缩、逐行去空白后再拼回一行
	lines := make([]string, 0, 4)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(voiceSpaceRunRe.ReplaceAllString(line, " "))
		if line != "" {
			lines = append(lines, line)
		}
	}
	text = strings.Join(lines, " ")
	return strings.TrimSpace(text)
}

// translationLooksLikeTarget 轻量校验译文是否真的换成了目标语言；防止模型原样返回中文。
func translationLooksLikeTarget(text, target string) bool {
	hasHan, hasKana, hasLatin := false, false, false
	for _, r := range text {
		switch {
		case unicode.In(r, unicode.Han):
			hasHan = true
		case unicode.In(r, unicode.Hiragana, unicode.Katakana):
			hasKana = true
		case unicode.In(r, unicode.Latin):
			hasLatin = true
		}
	}
	switch target {
	case "ja":
		return hasKana
	case "zh":
		return hasHan
	case "en":
		return hasLatin && !hasHan && !hasKana
	default:
		return true
	}
}

// translationTooShort 译文相对原文明显过短，视为漏译。
// 中日信息密度接近，正常翻译只会更长；低于原文六成通常意味着整句或从句被吞。
// 只对中文/日语目标生效：英语按词计，字符数天然更短，不能用同一比例。
func translationTooShort(source, translated, target string) bool {
	if target != "ja" && target != "zh" {
		return false
	}
	sourceLen := len([]rune(strings.TrimSpace(source)))
	if sourceLen < 8 {
		return false
	}
	translatedLen := len([]rune(strings.TrimSpace(translated)))
	return float64(translatedLen) < float64(sourceLen)*voiceTranslateMinLenRatio
}

// translationTooLong 译文相对原文异常膨胀，视为翻译模型把提示词/说明当成了译文。
// 只对中文/日语目标生效；短原文的正常译文远小于 40 字，出现整段说明必然漏掉了原文。
func translationTooLong(source, translated, target string) bool {
	if target != "ja" && target != "zh" {
		return false
	}
	translatedLen := len([]rune(strings.TrimSpace(translated)))
	if translatedLen < voiceTranslateMaxLenFloor {
		return false
	}
	sourceLen := len([]rune(strings.TrimSpace(source)))
	return float64(translatedLen) > float64(sourceLen)*voiceTranslateMaxLenRatio
}

func translateFallbackReason(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case strings.Contains(err.Error(), "为空"):
		return "empty"
	case strings.Contains(err.Error(), "语言检查"):
		return "not_translated"
	case errors.Is(err, errTranslateTooShort):
		return "translate_len_guard"
	case errors.Is(err, errTranslateTooLong):
		return "translate_len_guard_too_long"
	default:
		return "error"
	}
}

type wavPCM struct {
	data       []byte
	sampleRate int
	channels   int
	bits       int
}

// concatWAV 把多段同规格 WAV 的 PCM 数据拼成一个 WAV；TTS 每段都是 32k/单声道/PCM16。
func concatWAV(parts [][]byte) ([]byte, error) {
	if len(parts) == 0 {
		return nil, fmt.Errorf("合成音频为空")
	}
	if len(parts) == 1 {
		return parts[0], nil
	}
	first, err := parseWAV(parts[0])
	if err != nil {
		return nil, err
	}
	pcm := make([]byte, 0, len(first.data)*len(parts))
	pcm = append(pcm, first.data...)
	for _, part := range parts[1:] {
		info, err := parseWAV(part)
		if err != nil {
			return nil, err
		}
		if info.sampleRate != first.sampleRate || info.channels != first.channels || info.bits != first.bits {
			return nil, fmt.Errorf("WAV 规格不一致: %d/%d/%d vs %d/%d/%d",
				info.sampleRate, info.channels, info.bits,
				first.sampleRate, first.channels, first.bits)
		}
		pcm = append(pcm, info.data...)
	}

	header := make([]byte, 44)
	copy(header[0:4], "RIFF")
	binary.LittleEndian.PutUint32(header[4:8], uint32(36+len(pcm)))
	copy(header[8:12], "WAVE")
	copy(header[12:16], "fmt ")
	binary.LittleEndian.PutUint32(header[16:20], 16)
	binary.LittleEndian.PutUint16(header[20:22], 1)
	binary.LittleEndian.PutUint16(header[22:24], uint16(first.channels))
	binary.LittleEndian.PutUint32(header[24:28], uint32(first.sampleRate))
	byteRate := first.sampleRate * first.channels * first.bits / 8
	binary.LittleEndian.PutUint32(header[28:32], uint32(byteRate))
	blockAlign := first.channels * first.bits / 8
	binary.LittleEndian.PutUint16(header[32:34], uint16(blockAlign))
	binary.LittleEndian.PutUint16(header[34:36], uint16(first.bits))
	copy(header[36:40], "data")
	binary.LittleEndian.PutUint32(header[40:44], uint32(len(pcm)))
	return append(header, pcm...), nil
}

func parseWAV(data []byte) (wavPCM, error) {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return wavPCM{}, fmt.Errorf("不是 WAV 数据")
	}
	var info wavPCM
	pos := 12
	for pos+8 <= len(data) {
		id := string(data[pos : pos+4])
		size := int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		payload := pos + 8
		if payload+size > len(data) {
			break
		}
		switch id {
		case "fmt ":
			if size >= 16 {
				info.channels = int(binary.LittleEndian.Uint16(data[payload+2 : payload+4]))
				info.sampleRate = int(binary.LittleEndian.Uint32(data[payload+4 : payload+8]))
				info.bits = int(binary.LittleEndian.Uint16(data[payload+14 : payload+16]))
			}
		case "data":
			info.data = data[payload : payload+size]
		}
		pos = payload + size
		if size%2 == 1 {
			pos++
		}
	}
	if len(info.data) == 0 || info.sampleRate == 0 || info.channels == 0 || info.bits == 0 {
		return wavPCM{}, fmt.Errorf("WAV 缺少 fmt/data")
	}
	return info, nil
}

// voiceMarkerRe 匹配模型自己写的投递标记：(语音)、（语音）、【语音】、[语音]，兼容 (voice)。
var voiceMarkerRe = regexp.MustCompile(`(?:\(|（|\[|【)\s*(?:语音|voice)(?:消息|回复|条)?\s*(?:\)|）|\]|】)`)

// voiceMessageFormatRe 匹配模型照抄出来的整条语音格式："[语音：文本]"（兼容旧格式 "[语音：（文本）]"）。
var voiceMessageFormatRe = regexp.MustCompile(`\[语音：([^\]]*)\]`)

// stripVoiceMarkers 去掉"(语音)"这类标记，语音回退成文字时只发正文。
// 模型有时会照抄历史里的 "[语音：...]"，这里还原成冒号后的正文，
// 避免语音失败降级后把一条空壳标记发给用户。
// 旧记录可能写成 "[语音：（...）]"，解析时只剥一层成对圆括号，不写回。
// 真正发语音时由 voiceMessageText 生成 "[语音：...]"，不经过这里。
func stripVoiceMarkers(text string) string {
	if text == "" {
		return text
	}
	text = voiceMessageFormatRe.ReplaceAllStringFunc(text, func(marker string) string {
		inner := strings.TrimSuffix(strings.TrimPrefix(marker, "[语音："), "]")
		return trimVoiceParens(inner)
	})
	cleaned := strings.TrimSpace(voiceMarkerRe.ReplaceAllString(text, ""))
	if cleaned == "" {
		// 整条只有标记时保留原文，避免把回复清成空消息。
		return strings.TrimSpace(text)
	}
	return cleaned
}

// trimVoiceParens 剥掉旧语音占位文本外层的成对圆括号（全角/半角各一层）。
// 只在解析历史/模型照抄文本时使用，不写回、不改存量数据。
// 去掉外层后若内部仍含闭合括号，说明原文不是"整体被一对括号包住"，此时保持原样，
// 避免把 "（前半）（后半）" 这类正常台词截成半截。
func trimVoiceParens(text string) string {
	text = strings.TrimSpace(text)
	for _, pair := range [][2]string{{"（", "）"}, {"(", ")"}} {
		if !strings.HasPrefix(text, pair[0]) || !strings.HasSuffix(text, pair[1]) ||
			len(text) < len(pair[0])+len(pair[1]) {
			continue
		}
		inner := strings.TrimSpace(text[len(pair[0]) : len(text)-len(pair[1])])
		if strings.Contains(inner, pair[1]) {
			continue
		}
		text = inner
	}
	return text
}

// platformVoiceSupported 群聊只有驱动实现了 VoiceSender 才值得合成；否则直接文字。
func platformVoiceSupported() bool {
	if platform.DefaultPlatformDriver == nil {
		return false
	}
	_, ok := platform.DefaultPlatformDriver.(platform.VoiceSender)
	return ok
}

// voiceTextPreview 截断原文，仅用于日志，避免长段刷屏。
func voiceTextPreview(text string, limit int) string {
	runes := []rune(strings.TrimSpace(text))
	if limit <= 0 || len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit]) + "…"
}

// voiceFallbackReason 把底层错误归一成日志里的固定原因。
func voiceFallbackReason(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errVoiceSkipped):
		return "translate_failed"
	case errors.Is(err, errVoiceUnreadable):
		return "not_speakable"
	case errors.Is(err, tts.ErrNotReady):
		return "tts_not_ready"
	case errors.Is(err, tts.ErrVoiceNotConfigured):
		return "voice_not_configured"
	case strings.Contains(err.Error(), "未启用"):
		return "tts_disabled"
	case strings.Contains(err.Error(), "空音频"):
		return "empty_audio"
	default:
		return "tts_error"
	}
}

// voiceFallbackLines 回复器整轮为空时的候选台词：短、能直接念、不含任何流程/术语。
// 轮换取用，避免每轮都一模一样。
var voiceFallbackLines = []string{
	"嗯…我刚走神了一下，你再说一遍好么？",
	"抱歉，刚才没接上，你再说一次呀。",
	"诶？我一下没反应过来，你再说一遍好吗？",
}

var voiceFallbackCursor uint32

// voiceFallbackLine 回复器整轮为空时的最短可用台词。
// 优先取入站明确要求念出来的内容（"跟我念：X"之类）；取不到就从候选池轮换。
// 绝不把决策层的 Thought/reason 当台词：那是"已按要求用语音回复，无需重复调用"
// 这类流程说明的来源，念出来不是人设台词。
func voiceFallbackLine(inbound string) string {
	if line := spokenQuotedLine(inbound); line != "" {
		return line
	}
	idx := atomic.AddUint32(&voiceFallbackCursor, 1)
	return voiceFallbackLines[int(idx)%len(voiceFallbackLines)]
}

// spokenQuotedLine 只在入站明确要求"念出来"时提取台词：
// 必须出现"跟我念/念一遍/跟我说/你来说"，且冒号后是一句可念的短文本。
func spokenQuotedLine(inbound string) string {
	for _, cue := range []string{"跟我念", "念一遍", "跟我说", "你来说"} {
		if !strings.Contains(inbound, cue) {
			continue
		}
		idx := strings.LastIndexAny(inbound, "：:")
		if idx < 0 {
			continue
		}
		_, size := utf8.DecodeRuneInString(inbound[idx:])
		line := strings.Trim(strings.TrimSpace(inbound[idx+size:]), "“”\"'「」")
		if line != "" && len([]rune(line)) <= 40 && !looksLikeFlowStatement(line) {
			return line
		}
	}
	return ""
}

// flowStatementMarkers 决策/流程说明里才会成句出现的词；正常台词几乎不会用到。
var flowStatementMarkers = []string{
	"按要求", "无需", "本轮", "调用", "指令", "决策", "复读",
	"用语音回复", "已用语音", "已发送语音", "好的，我用语音",
}

// looksLikeFlowStatement 判断一段文本是不是"流程/决策说明"而不是可念的台词。
// 用于语音轮兜底取值与合成前拦截（线上出现过"已按要求用语音回复，无需重复调用"被合成）。
func looksLikeFlowStatement(text string) bool {
	for _, marker := range flowStatementMarkers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// voiceTranslateHint 目标语言不是中文且翻译链路可用时，提示模型先用中文写台词。
// 翻译不可用时不加这句，避免让模型以为系统会替它翻译；提示只保留一句，别挤占回复上下文。
func voiceTranslateHint(language string, translatorAvailable bool) string {
	language = strings.TrimSpace(language)
	if language == "" || language == "zh" || !translatorAvailable {
		return ""
	}
	return fmt.Sprintf("台词请先用中文写自然（口语、短句），系统会翻译成%s后再合成语音；不要混入其它语言。",
		voiceLanguageName(language))
}

func voiceLanguageName(language string) string {
	switch language {
	case "zh":
		return "中文"
	case "ja":
		return "日语"
	case "en":
		return "英语"
	case "mixed":
		return "多语言"
	default:
		return language
	}
}

// voicePieceTexts 返回实际送去合成的分段文本（翻译后），供落库核对。
func voicePieceTexts(pieces []voicePiece) []string {
	texts := make([]string, 0, len(pieces))
	for _, piece := range pieces {
		if text := strings.TrimSpace(piece.text); text != "" {
			texts = append(texts, text)
		}
	}
	return texts
}

// voiceMessageTextForPieces 把本轮所有语音分段拼成一条通用语音消息文本。
// 多段只记一条：一轮语音回复就是一个逻辑消息，音频附件也挂在同一条气泡上。
func voiceMessageTextForPieces(pieces []voicePiece) string {
	if len(pieces) == 0 {
		return ""
	}
	languages := make(map[string]bool, len(pieces))
	for _, piece := range pieces {
		if piece.language != "" {
			languages[piece.language] = true
		}
	}
	language := ""
	switch len(languages) {
	case 0:
	case 1:
		for lang := range languages {
			language = lang
		}
	default:
		language = "mixed"
	}
	return voiceMessageText(voicePieceTexts(pieces), language)
}

// voiceMessageText 生成形如 "[语音：こんにちは]" 的单行表示。
// 冒号后只放本次真正送去合成的文本（多段按合成顺序拼接），不加语言前缀、不加圆括号，
// 也不允许从模板/常量/示例/入站消息里取文本。
func voiceMessageText(texts []string, language string) string {
	var spoken strings.Builder
	previous := ""
	for _, text := range texts {
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		if spoken.Len() > 0 {
			if language == "en" || (language == "mixed" && voiceLatinBoundary(previous, text)) {
				spoken.WriteString(" ")
			}
		}
		spoken.WriteString(text)
		previous = text
	}
	if spoken.Len() == 0 {
		return ""
	}
	return fmt.Sprintf("[语音：%s]", spoken.String())
}

// voiceLatinBoundary 判断两段文本拼接处是否需要空格（仅拉丁字母/数字相邻时）。
func voiceLatinBoundary(left, right string) bool {
	leftRunes := []rune(strings.TrimSpace(left))
	rightRunes := []rune(strings.TrimSpace(right))
	if len(leftRunes) == 0 || len(rightRunes) == 0 {
		return false
	}
	return voiceLatinWordRune(leftRunes[len(leftRunes)-1]) && voiceLatinWordRune(rightRunes[0])
}

func voiceLatinWordRune(r rune) bool {
	return unicode.In(r, unicode.Latin) || unicode.IsDigit(r)
}

// voiceReplyContent 语音成功时用语音文本表示，失败/无语音时保留原文。
func voiceReplyContent(original, voiceMessage string) string {
	if message := strings.TrimSpace(voiceMessage); message != "" {
		return message
	}
	return original
}

// pipelineReplyContent 生成 SSE pipeline_end 里的回复摘要：
// 已合成语音时用统一语音格式（不截断，避免破坏 "[语音：...]"），否则沿用原文摘要。
func pipelineReplyContent(resp *ProcessResponse) string {
	if resp == nil {
		return ""
	}
	if resp.Voice != nil {
		if message := strings.TrimSpace(resp.Voice.MessageText); message != "" {
			return message
		}
	}
	return types.Truncate(resp.Content, 50)
}

// attachLocalVoice 本地聊天：合成成功后挂成本轮的 audio 附件并返回语音消息文本与音频落盘完成时刻；
// 失败只记日志、返回空字符串，调用方保留原文。
func (bot *ChatBot) attachLocalVoice(ctx context.Context, session *privateChatSession, text string, intent *types.VoiceRequest, turnStarted time.Time) (string, time.Time) {
	if bot.voiceOutput == nil || intent == nil || !intent.Requested {
		return "", time.Time{}
	}
	started := time.Now()
	firstChunkMs := int64(-1)
	firstAudioMs := int64(-1)
	firstAudioFromToolMs := int64(-1)
	toolCallMs := int64(-1)
	if !intent.TriggeredAt.IsZero() {
		toolCallMs = intent.TriggeredAt.Sub(turnStarted).Milliseconds()
	}
	saved := 0
	var saveErr error
	var audioReadyAt time.Time
	result, err := bot.voiceOutput.SynthesizeProgressive(ctx, text, intent, func(chunk VoiceChunk) {
		if firstChunkMs < 0 {
			firstChunkMs = time.Since(started).Milliseconds()
			firstAudioMs = time.Since(turnStarted).Milliseconds()
			if !intent.TriggeredAt.IsZero() {
				firstAudioFromToolMs = time.Since(intent.TriggeredAt).Milliseconds()
			}
		}
		attachment, err := saveGeneratedAudio(chunk.Audio, chunk.Format)
		if err != nil {
			if saveErr == nil {
				saveErr = err
			}
			logger.Sugar.Warnw("[语音输出] 分段落盘失败",
				"index", chunk.Index, "total", chunk.Total, "error", err)
			return
		}
		// 这一段音频真正落盘就绪的时刻，即该条语音消息的发出时间。
		savedAt := time.Now()
		audioReadyAt = savedAt
		// 落库只有一个 ImageURLs 字段：把时长写进 URL 查询串，历史映射才能还原语音时长，
		// 又不需要改表结构。媒体读取按路径取 id，忽略查询串。
		if chunk.DurationMs > 0 {
			attachment.URL = fmt.Sprintf("%s?duration_ms=%d", attachment.URL, chunk.DurationMs)
		}
		session.AddAttachment(attachment)
		// 每段落盘后立即推 SSE，前端按 index 追加气泡；最终回复不再重复推。
		session.EmitVoiceChunk(chunk.Index, chunk.Total, attachment, chunk.DurationMs, chunk.MessageText, savedAt.UnixMilli())
		saved++
	})
	if err != nil {
		logger.Sugar.Warnw("[语音输出] voice_fallback",
			"scope", "local", "voice_fallback", voiceFallbackReason(err), "error", err)
		return "", time.Time{}
	}
	if saveErr != nil {
		logger.Sugar.Warnw("[语音输出] voice_fallback",
			"scope", "local", "voice_fallback", "save_failed", "error", saveErr)
		return "", time.Time{}
	}
	if saved == 0 {
		logger.Sugar.Warnw("[语音输出] voice_fallback",
			"scope", "local", "voice_fallback", "empty_audio")
		return "", time.Time{}
	}
	logger.Sugar.Infow("[语音输出] 分段渐进下发",
		"scope", "local", "pieces", result.Pieces, "saved", saved,
		"language", result.Language, "format", result.Format,
		"message_text", result.MessageText,
		"tool_call_ms", toolCallMs,
		"first_chunk_ms", firstChunkMs,
		"first_audio_ms", firstAudioMs,
		"first_audio_from_tool_ms", firstAudioFromToolMs,
		"total_ms", time.Since(started).Milliseconds())
	return result.MessageText, audioReadyAt
}

// voiceMinBudget 语音阶段至少需要的剩余预算。
// 语音在回复之后才合成，本轮的决策预算（decision_timeout）常已被规划器与等引擎耗掉：
// 实测有一次只剩 1.7s，翻译引擎刚加载就报 context deadline exceeded，整轮语音被丢。
// 剩余不足这个值时改用不继承 deadline 的 ctx；正常轮次仍跟随父 ctx 取消。
const voiceMinBudget = 30 * time.Second

// voiceStageContext 给语音阶段一段自己的预算，避免被上游快耗尽的 deadline 拖死。
func voiceStageContext(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if deadline, ok := parent.Deadline(); ok && time.Until(deadline) < voiceMinBudget {
		logger.Sugar.Warnw("[语音输出] 本轮预算不足，语音改用独立超时",
			"remaining_ms", time.Until(deadline).Milliseconds())
		parent = context.WithoutCancel(parent)
	}
	return context.WithTimeout(parent, timeout)
}

// groupVoice 群聊：合成到临时文件，交给驱动决定能不能发语音条；失败由调用方降级文字。
func (bot *ChatBot) groupVoice(parent context.Context, text string, intent *types.VoiceRequest) *VoiceOutput {
	if bot.voiceOutput == nil || intent == nil || !intent.Requested {
		return nil
	}
	started := time.Now()
	timeout := time.Duration(bot.voiceOutput.config.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	// 接本轮 ctx：用户/上游取消（超时、消息撤回触发的中止）能立刻停掉 TTS，
	// 同时保留 60s 局部上限，避免语音合成无限占用 GPU；预算已被上游耗尽时由
	// voiceStageContext 换成独立超时，否则翻译引擎连加载都来不及。
	ctx, cancel := voiceStageContext(parent, timeout)
	defer cancel()
	result, err := bot.voiceOutput.SynthesizeProgressive(ctx, text, intent, nil)
	if err != nil {
		logger.Sugar.Warnw("[语音输出] voice_fallback",
			"scope", "group", "voice_fallback", voiceFallbackReason(err), "error", err)
		return nil
	}
	audio, err := concatWAV(result.Parts)
	if err != nil {
		logger.Sugar.Warnw("[语音输出] voice_fallback",
			"scope", "group", "voice_fallback", "concat_failed", "error", err)
		return nil
	}
	format := result.Format
	path, err := saveVoiceFile(audio, format)
	if err != nil {
		logger.Sugar.Warnw("[语音输出] voice_fallback",
			"scope", "group", "voice_fallback", "save_failed", "error", err)
		return nil
	}
	logger.Sugar.Infow("[语音输出] 群聊语音已合成",
		"language", result.Language, "format", format, "bytes", len(audio), "path", path,
		"message_text", result.MessageText,
		"duration_ms", time.Since(started).Milliseconds())
	return &VoiceOutput{Path: path, Format: format, Language: result.Language, MessageText: result.MessageText}
}

// saveGeneratedAudio 把合成本地聊天的音频落盘并返回前端可直接播放的附件。
func saveGeneratedAudio(data []byte, format string) (webui.LocalChatAttachment, error) {
	if len(data) == 0 {
		return webui.LocalChatAttachment{}, fmt.Errorf("合成音频为空")
	}
	ext := normalizeAudioExt(format)
	hash := sha256.Sum256(data)
	id := hex.EncodeToString(hash[:8]) + "." + ext
	if err := os.MkdirAll(localChatMediaDir, 0o755); err != nil {
		return webui.LocalChatAttachment{}, fmt.Errorf("创建媒体目录失败: %w", err)
	}
	path := filepath.Join(localChatMediaDir, id)
	if _, err := os.Stat(path); os.IsNotExist(err) {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return webui.LocalChatAttachment{}, fmt.Errorf("写入音频失败: %w", err)
		}
	}
	meta := localChatMediaMeta{
		ID:        id,
		Kind:      "audio",
		MIME:      audioMIME(ext),
		CreatedAt: time.Now().UnixMilli(),
	}
	if payload, err := json.Marshal(meta); err == nil {
		_ = os.WriteFile(path+".json", payload, 0o644)
	}
	return webui.LocalChatAttachment{
		Kind:    "audio",
		URL:     localChatMediaURL + id,
		MediaID: id,
	}, nil
}

// saveVoiceFile 群聊驱动需要一个文件路径；放在独立目录，不和本地聊天媒体混用。
func saveVoiceFile(data []byte, format string) (string, error) {
	if len(data) == 0 {
		return "", fmt.Errorf("合成音频为空")
	}
	ext := normalizeAudioExt(format)
	hash := sha256.Sum256(data)
	dir := paths.Join("data", "tts_voice")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建语音目录失败: %w", err)
	}
	path := filepath.Join(dir, hex.EncodeToString(hash[:8])+"."+ext)
	if _, err := os.Stat(path); os.IsNotExist(err) {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return "", fmt.Errorf("写入语音失败: %w", err)
		}
	}
	// NapCat 是独立进程，相对路径会被解析到它自己的 cwd，必须给绝对路径。
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("解析语音绝对路径失败: %w", err)
	}
	return abs, nil
}

func normalizeAudioExt(format string) string {
	ext := strings.ToLower(strings.TrimSpace(format))
	if len(ext) == 0 || len(ext) > 8 {
		return "wav"
	}
	for _, r := range ext {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return "wav"
		}
	}
	if ext == "wave" {
		return "wav"
	}
	return ext
}

func audioMIME(ext string) string {
	switch ext {
	case "mp3":
		return "audio/mpeg"
	case "ogg":
		return "audio/ogg"
	default:
		return "audio/wav"
	}
}

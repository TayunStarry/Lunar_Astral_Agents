package broadcaster

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"

	assets "LunarSubsystem/AssetsEmbed"
	"LunarSubsystem/SelenodeRuntime/speech"
)

// ==== 统一合成执行层 ====
//
// Synthesize 是播报链路的唯一合成入口（HTTP 端点与进程内调用共用）：
//   1. cacheLookup     先查统一合成缓存；命中直接返回，不触碰引擎槽位；
//   2. resolveEngine   解析本次调用的引擎（请求覆写 → models.yaml 的 voice_cloning 用途）；
//   3. ensureSlot      槽位对齐——目标引擎未在位时执行「卸载在位 → 加载目标」热切换；
//   4. synthSpeech     经本模块 speech 的统一语音 ABI 执行合成；
//   5. cacheStore      成功结果回写缓存，并向同一请求的等待者广播（单飞防击穿）。

// Synthesize 按统一参数执行合成，返回响应载荷与 HTTP 状态码
func Synthesize(req TTSRequest) (map[string]any, int) {
	return SynthesizeContext(context.Background(), req)
}

// SynthesizeContext 与 Synthesize 相同，但把调用方 context 传进引擎，
// 供参考文本缺失时的 ASR 自动转写使用（请求取消即停止等待）。
func SynthesizeContext(ctx context.Context, req TTSRequest) (map[string]any, int) {
	// 维护态：一律拒绝（缓存命中同样不响应），避免维护期间拉起 TTS 模型
	if Paused() {
		return errPayload(errMaintenanceMessage), http.StatusServiceUnavailable
	}

	threshold, maxChunk, chunkTimeout := resolveSplitPolicy()
	chunks := prepareTTSChunks(req.Text, threshold, maxChunk)
	if len(chunks) <= 1 {
		// 空文本、短文本及未超过段长上限的文本原样进入原有直接合成路径。
		return synthesizeSingleFunc(ctx, req)
	}

	engine := resolveEngine(req.Engine)
	if engine == EngineQwen || engine == EngineQwenDesign {
		// 必须在完整文本上剥离，避免情感标记恰好被切片边界拆开。
		preparedText := StripEmotionTags(req.Text)
		chunks = prepareTTSChunks(preparedText, threshold, maxChunk)
		if len(chunks) == 1 {
			// 剥离控制标记后已无需切片；仍把原始请求交给旧路径处理。
			return synthesizeSingleFunc(ctx, req)
		}
		req.Text = preparedText
		req.emotionTagsPrepared = true
	}

	logLongTextChunks(chunks, threshold)
	if engine != EngineQwenDesign {
		refAudio, err := resolveReferenceAudio(req, assets.VoiceLunarTemplate)
		if err != nil {
			return errPayload(err.Error()), http.StatusBadRequest
		}
		req.resolvedRefAudio = refAudio
	}
	payload, status := synthesizeLongText(ctx, req, chunks, chunkTimeout)
	payload["engine"] = engine
	return payload, status
}

// synthesizeSingleContext 执行一次单段文本合成，保留原有缓存与单飞语义。
func synthesizeSingleContext(ctx context.Context, req TTSRequest) (map[string]any, int) {
	engine := resolveEngine(req.Engine)
	cacheKey := buildSynthCacheKey(engine, req)

	// 缓存命中：直接返回，不加载/切换任何引擎
	if !req.DisableCache {
		if audio, hit := synthCache.Get(cacheKey); hit {
			return synthPayload(engine, audio, 0, true), http.StatusOK
		}
	}

	// 单飞：同一请求的并发调用共享一次合成，避免缓存击穿
	inflight, exists := synthCache.GetOrCreateInflight(cacheKey)
	if exists {
		audio, err := inflight.Wait(ctx)
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, context.Canceled) {
				status = http.StatusRequestTimeout
			} else if errors.Is(err, context.DeadlineExceeded) {
				status = http.StatusGatewayTimeout
			}
			return errPayload(err.Error()), status
		}
		return synthPayload(engine, audio, 0, false), http.StatusOK
	}
	defer synthCache.RemoveInflight(cacheKey)

	payload, status, elapsed := synthesizeOnce(ctx, engine, req)
	audio, _ := payload["audio"].(string)
	if status == http.StatusOK && audio != "" {
		synthCache.Set(cacheKey, audio)
		inflight.Complete(audio, nil)
	} else {
		msg, _ := payload["error"].(string)
		if msg == "" {
			msg = "TTS 合成失败"
		}
		inflight.Complete("", errors.New(msg))
	}

	payload["engine"] = engine
	payload["elapsed_ms"] = elapsed
	payload["cached"] = false
	return payload, status
}

// synthesizeOnce 槽位对齐并执行一次实际合成（缓存未命中路径）
func synthesizeOnce(ctx context.Context, engine string, req TTSRequest) (map[string]any, int, int64) {
	if err := lockSlotContext(ctx); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, context.Canceled) {
			status = http.StatusRequestTimeout
		} else if errors.Is(err, context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
		}
		return errPayload(err.Error()), status, 0
	}
	defer unlockSlot()

	// 排队等待期间若已经取消/超时，不再加载模型或进入原生合成。
	if err := ctx.Err(); err != nil {
		return errPayload(err.Error()), http.StatusGatewayTimeout, 0
	}

	// 维护态可能在「入口检查 → 拿到槽位锁」之间置位：拿锁后二次确认。
	if Paused() {
		return errPayload(errMaintenanceMessage), http.StatusServiceUnavailable, 0
	}

	// 槽位对齐：单载语义——本次调用选中的引擎必须是在位的唯一引擎
	if err := ensureSlot(engine); err != nil {
		return errPayload(err.Error()), http.StatusInternalServerError, 0
	}

	setSlot(engine, int32(stateSynthesizing))
	defer func() {
		// panic 沿调用栈继续交给长文本执行点捕获，但不能让状态永久停在合成中。
		if slotStateVal.Load() == int32(stateSynthesizing) {
			setSlot(engine, int32(stateReady))
		}
	}()
	start := time.Now()
	payload, status := synthesizeWithEngine(ctx, engine, req)
	setSlot(engine, int32(stateReady))
	return payload, status, time.Since(start).Milliseconds()
}

// synthPayload 缓存 / 单飞命中时的统一成功载荷
func synthPayload(engine, audio string, elapsedMS int64, cached bool) map[string]any {
	return map[string]any{
		"success":    true,
		"audio":      audio,
		"engine":     engine,
		"elapsed_ms": elapsedMS,
		"cached":     cached,
	}
}

// SynthesizeBase64 进程内合成入口：返回 base64 WAV 音频（Go 人格层语音合成使用）
func SynthesizeBase64(req TTSRequest) (string, error) {
	payload, status := Synthesize(req)
	if status != http.StatusOK {
		msg, _ := payload["error"].(string)
		if msg == "" {
			msg = "TTS 合成失败"
		}
		return "", errors.New(msg)
	}
	audio, _ := payload["audio"].(string)
	return audio, nil
}

// synthesizeWithEngine 引擎分发（槽位已对齐、slotLockCh 持有中调用）
func synthesizeWithEngine(ctx context.Context, engine string, req TTSRequest) (map[string]any, int) {
	return synthSpeech(ctx, engine, req)
}

// errPayload 统一错误响应载荷
func errPayload(msg string) map[string]any {
	return map[string]any{"success": false, "error": msg}
}

// ptrOr 返回指针指向的值；指针为 nil（请求未携带）时回退配置默认值。
func ptrOr[T any](req *T, def T) T {
	if req != nil {
		return *req
	}
	return def
}

// synthSpeech 统一语音层适配：统一参数 → speech.Request → WAV。
//
// 效果默认值跟着模型条目走（本次引擎对应的语音用途解析出的模型：voice_cloning / voice_design /
// voice_fallback）：语言、音色关键词、
// 参考音频转写、种子与后处理开关都按本次引擎解析到的模型取值，请求里显式给出的优先。
func synthSpeech(ctx context.Context, engine string, req TTSRequest) (map[string]any, int) {
	// QwenDesign 不使用参考音频；其余引擎缺省使用内嵌模板音色。
	refAudio := req.resolvedRefAudio
	if engine != EngineQwenDesign && len(refAudio) == 0 {
		var err error
		refAudio, err = resolveReferenceAudio(req, assets.VoiceLunarTemplate)
		if err != nil {
			return errPayload(err.Error()), http.StatusBadRequest
		}
	}

	ttsModel, _ := speech.Resolve(engine)
	instruct := req.Instruct
	if engine == EngineQwenDesign {
		if instruct == "" {
			instruct = EmotionInstructForMood(req.Mood)
		}
		if instruct == "" {
			instruct = ttsModel.Instruct
		}
		if instruct == "" {
			return errPayload("VoiceDesign 引擎需要 instruct 指令，或提供可映射的 mood"), http.StatusBadRequest
		}
	}

	text := req.Text
	if !req.emotionTagsPrepared && (engine == EngineQwen || engine == EngineQwenDesign) {
		// 克隆/设计引擎不识别内联情感标签，剥离后再朗读。
		text = StripEmotionTags(text)
	}

	lang := firstNonEmpty(req.Lang, ttsModel.Language)
	result, err := speech.Synthesize(engine, speech.Request{
		Text:              text,
		Lang:              lang,
		Instruct:          firstNonEmpty(instruct, ttsModel.Instruct),
		RefAudio:          refAudio,
		RefText:           firstNonEmpty(req.RefText, ttsModel.RefText),
		RefLang:           req.RefLang,
		NoiseScale:        req.NoiseScale,
		Speed:             req.Speed,
		LanguageID:        req.LanguageID,
		Temperature:       req.Temperature,
		TopK:              req.TopK,
		TopP:              req.TopP,
		MaxTokens:         req.MaxTokens,
		RepetitionPenalty: req.RepetitionPenalty,
		Threads:           req.Threads,
		Seed:              ptrOr(req.Seed, ttsModel.Seed),
		DisablePostproc:   ptrOr(req.DisablePostproc, ttsModel.DisablePostproc),
	})
	if err != nil {
		return errPayload(err.Error()), http.StatusInternalServerError
	}

	wav := EncodePCMToWAV(result.Samples, result.SampleRate)
	voice := firstNonEmpty(req.Instruct, ttsModel.Instruct)
	if voice == "" && len(refAudio) > 0 {
		voice = "clone"
	}
	return map[string]any{
		"success":     true,
		"audio":       base64.StdEncoding.EncodeToString(wav),
		"voice":       voice,
		"sample_rate": result.SampleRate,
	}, http.StatusOK
}

// firstNonEmpty 返回第一个去空白后非空的取值；全空时为空串。
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

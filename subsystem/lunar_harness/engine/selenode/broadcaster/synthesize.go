package broadcaster

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/assets"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/selenode/speech"
	"LunarSubsystem/LunarHarness/internal/textutil"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// ==== 统一合成执行层 ====
//
// Synthesize 是播报链路的唯一合成入口（HTTP 端点与进程内调用共用）：
//   1. cacheLookup     先查统一合成缓存；命中直接返回，不触碰引擎槽位；
//   2. resolveEngine   解析本次调用的引擎（请求覆写 → models.yaml default_tts）；
//   3. ensureSlot      槽位对齐——目标引擎未在位时执行「卸载在位 → 加载目标」热切换；
//   4. synthSpeech     经 engine/selenode/speech 的统一语音 ABI 执行合成；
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
		audio, err := inflight.Wait()
		if err != nil {
			return errPayload(err.Error()), http.StatusInternalServerError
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
	slotMu.Lock()
	defer slotMu.Unlock()

	// 维护态可能在「入口检查 → 拿到槽位锁」之间置位：拿锁后二次确认。
	if Paused() {
		return errPayload(errMaintenanceMessage), http.StatusServiceUnavailable, 0
	}

	// 槽位对齐：单载语义——本次调用选中的引擎必须是在位的唯一引擎
	if err := ensureSlot(engine); err != nil {
		return errPayload(err.Error()), http.StatusInternalServerError, 0
	}

	setSlot(engine, int32(stateSynthesizing))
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

// SynthesizeBase64 进程内合成入口：返回 base64 WAV 音频（Go 思维链语音合成使用）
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

// synthesizeWithEngine 引擎分发（槽位已对齐、slotMu 持有中调用）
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
func synthSpeech(ctx context.Context, engine string, req TTSRequest) (map[string]any, int) {
	// QwenDesign 不使用参考音频；GPT-SoVITS 必须由调用方提供参考音频（不接受模板音色兜底）；
	// 其余引擎缺省使用内嵌模板音色。
	var refAudio []byte
	if engine != EngineQwenDesign {
		fallback := assets.VoiceLunarTemplate
		if engine == EngineGPTSovits {
			fallback = ""
		}
		var err error
		refAudio, err = resolveReferenceAudio(req, fallback)
		if err != nil {
			return errPayload(err.Error()), http.StatusBadRequest
		}
	}

	// GPT-SoVITS 不做「文字描述音色」：必须整段参考音频 + 参考文本。
	// 参考文本缺失时用月枢 ASR 转写参考音频自动补齐；转写不可用才要求手填。
	if engine == EngineGPTSovits {
		if len(refAudio) == 0 {
			return errPayload("GPT-SoVITS 需要参考音频（5 ~ 15 秒清晰人声 WAV）"), http.StatusBadRequest
		}
		if strings.TrimSpace(req.RefText) == "" {
			transcript, err := transcribeReference(ctx, refAudio)
			if err != nil {
				return errPayload("GPT-SoVITS 参考文本为空，自动转写失败：" + err.Error()), http.StatusBadGateway
			}
			req.RefText = transcript
		}
	}

	instruct := req.Instruct
	if engine == EngineQwenDesign {
		if instruct == "" {
			instruct = EmotionInstructForMood(req.Mood)
		}
		if instruct == "" {
			return errPayload("VoiceDesign 引擎需要 instruct 指令，或提供可映射的 mood"), http.StatusBadRequest
		}
	}

	text := req.Text
	if engine == EngineQwen || engine == EngineQwenDesign || engine == EngineGPTSovits {
		// 克隆/设计引擎不识别内联情感标签，剥离后再朗读。
		text = StripEmotionTags(text)
	}

	lang := textutil.FirstNonEmpty(req.Lang, config.TTSLang)
	result, err := speech.Synthesize(engine, speech.Request{
		Text:              text,
		Lang:              lang,
		Instruct:          textutil.FirstNonEmpty(instruct, config.TTSInstruct),
		RefAudio:          refAudio,
		RefText:           textutil.FirstNonEmpty(req.RefText, config.TTSRefText),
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
		Seed:              ptrOr(req.Seed, config.TTSSeed),
		DisablePostproc:   ptrOr(req.DisablePostproc, config.TTSDisablePostproc),
	})
	if err != nil {
		return errPayload(err.Error()), http.StatusInternalServerError
	}

	wav := EncodePCMToWAV(result.Samples, result.SampleRate)
	voice := textutil.FirstNonEmpty(req.Instruct, config.TTSInstruct)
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

// transcribeReference 用月枢 ASR 转写参考音频，返回参考文本。
// GPT-SoVITS 只接受 WAV 参考音频，因此这里先校验容器再交给原生 ASR。
func transcribeReference(ctx context.Context, data []byte) (string, error) {
	if !agentbase.NativeASREnabled() {
		return "", fmt.Errorf("语音转写引擎未启用")
	}
	if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return "", fmt.Errorf("参考音频不是 WAV 容器，无法自动转写")
	}
	asrCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	text, err := agentbase.Transcribe(asrCtx, base64.StdEncoding.EncodeToString(data), "wav")
	if err != nil {
		return "", err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("ASR 未识别出文字")
	}
	return text, nil
}

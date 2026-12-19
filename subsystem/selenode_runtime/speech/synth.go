package speech

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
	"LunarSubsystem/SelenodeRuntime/runtime"
)

// Synthesize 按引擎名执行一次语音合成。
func Synthesize(name string, req Request) (Result, error) {
	model, ok := Resolve(name)
	if !ok {
		return Result{}, fmt.Errorf("未找到语音模型: %s", name)
	}
	return SynthesizeWithModel(model, req)
}

// SynthesizeWithModel 使用调用方自己的模型清单执行语音合成。
// 模型清单与产品数据由调用方持有，运行时只共享原生库能力。
func SynthesizeWithModel(model hconfig.Model, req Request) (Result, error) {
	// 模型配置里的 language / instruct 作为默认值，请求显式指定时优先。
	if req.Lang == "" {
		req.Lang = model.Language
	}
	if req.Instruct == "" && len(req.TokenHidden) == 0 {
		req.Instruct = model.Instruct
	}
	if len(req.TokenHidden) > 0 {
		if req.Text != "" || req.TokenHiddenWidth <= 0 || req.BridgePath == "" {
			return Result{}, fmt.Errorf("hidden 语音请求需要空 Text、正 hidden 宽度和 bridge 路径")
		}
		if len(req.TokenHidden)%req.TokenHiddenWidth != 0 {
			return Result{}, fmt.Errorf("hidden 浮点行数不完整: values=%d width=%d",
				len(req.TokenHidden), req.TokenHiddenWidth)
		}
		if req.Instruct != "" {
			return Result{}, fmt.Errorf("hidden 正文不能同时使用 instruct")
		}
	}
	// Qwen 音色克隆：speaker embedding 与解码采样共用一个磁盘缓存，
	// 命中时随请求下发，原生层不再重跑 audio encoder。
	refKey := ""
	if model.Engine == EngineQwen && !model.VoiceDesign && len(req.RefAudio) > 0 {
		refKey = speakerCacheKey(model.ID, req.RefAudio)
	}
	payload, err := buildRequest(model, req, refKey)
	if err != nil {
		return Result{}, err
	}
	raw, err := runtime.SpeechSynthesize(model.ID, payload)
	if err != nil {
		return Result{}, err
	}
	result, err := parseResult(raw)
	if err != nil {
		return Result{}, err
	}
	// 首次编码的 embedding 由原生层回传，这里写进统一缓存供重启后复用。
	if refKey != "" {
		if embedding, ok := parseSpeakerEmbedding(raw); ok {
			storeSpeakerEmbedding(refKey, embedding)
		}
	}
	return result, nil
}

// buildRequest 把统一请求转换为原生 JSON 字段。
// 未设置的数值/字符串一律不下发，否则会覆盖原生默认值：
// 例如 max_tokens=0 会被当作音频 token 上限 0，导致零帧、合成必然失败。
func buildRequest(model hconfig.Model, req Request, refKey string) (string, error) {
	out := map[string]any{
		"text": req.Text,
	}
	if len(req.TokenHidden) > 0 {
		raw := make([]byte, len(req.TokenHidden)*4)
		for i, value := range req.TokenHidden {
			binary.LittleEndian.PutUint32(raw[i*4:i*4+4], math.Float32bits(value))
		}
		out["token_hidden_b64"] = base64.StdEncoding.EncodeToString(raw)
		out["bridge_path"] = req.BridgePath
	}
	if req.Lang != "" {
		out["lang"] = req.Lang
	}
	if req.Instruct != "" {
		out["instruct"] = req.Instruct
	}
	if req.Temperature > 0 {
		out["temperature"] = req.Temperature
	}
	if req.TopK > 0 {
		out["top_k"] = req.TopK
	}
	if req.TopP > 0 {
		out["top_p"] = req.TopP
	}
	if req.MaxTokens > 0 {
		out["max_tokens"] = req.MaxTokens
	}
	if req.RepetitionPenalty > 0 {
		out["repetition_penalty"] = req.RepetitionPenalty
	}
	if req.Threads > 0 {
		out["threads"] = req.Threads
	}
	if req.LanguageID > 0 {
		out["language_id"] = req.LanguageID
	}
	if req.NoiseScale > 0 {
		out["noise_scale"] = req.NoiseScale
	}
	if req.Speed > 0 {
		out["speed"] = req.Speed
	}
	if req.RefLang != "" {
		out["ref_lang"] = req.RefLang
	}
	switch model.Engine {
	case EngineOmniVoice:
		// OmniVoice 接收 24kHz 单声道 float32，而不是 WAV 容器。
		if len(req.RefAudio) > 0 {
			samples, err := cachedRefSamples(req.RefAudio)
			if err != nil {
				return "", fmt.Errorf("参考音频解码失败: %w", err)
			}
			if len(samples) == 0 {
				return "", fmt.Errorf("参考音频为空")
			}
			out["ref_pcm_b64"] = encodePCM(samples)
			out["ref_n_samples"] = len(samples)
			out["ref_text"] = req.RefText
		}
		if req.Seed != 0 {
			out["seed"] = req.Seed
		}
		out["postproc"] = !req.DisablePostproc
	default:
		// Qwen 直接接收完整 WAV 字节。
		if len(req.RefAudio) > 0 {
			out["ref_wav_b64"] = base64.StdEncoding.EncodeToString(req.RefAudio)
			out["ref_wav_key"] = referenceHash(req.RefAudio)
			if refKey != "" {
				if embedding, ok := lookupSpeakerEmbedding(refKey); ok {
					out["speaker_embedding_b64"] = encodePCM(embedding)
				}
			}
		}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return "", fmt.Errorf("序列化语音请求失败: %w", err)
	}
	return string(raw), nil
}

// parseResult 解析原生返回的 base64 PCM。
func parseResult(raw string) (Result, error) {
	var out struct {
		SamplesB64 string `json:"samples_b64"`
		NSamples   int    `json:"n_samples"`
		SampleRate int    `json:"sample_rate"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return Result{}, fmt.Errorf("解析语音结果失败: %w", err)
	}
	data, err := base64.StdEncoding.DecodeString(out.SamplesB64)
	if err != nil {
		return Result{}, fmt.Errorf("语音 PCM base64 解码失败: %w", err)
	}
	if len(data)%4 != 0 {
		return Result{}, fmt.Errorf("语音 PCM 长度非法: %d", len(data))
	}
	samples := make([]float32, len(data)/4)
	for i := range samples {
		samples[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[i*4:]))
	}
	if len(samples) == 0 {
		return Result{}, fmt.Errorf("语音结果为空")
	}
	rate := out.SampleRate
	if rate <= 0 {
		rate = SampleRate
	}
	return Result{Samples: samples, SampleRate: rate}, nil
}

// encodePCM 把 float32 采样编码为小端字节再 base64。
func encodePCM(samples []float32) string {
	buf := make([]byte, len(samples)*4)
	for i, v := range samples {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(v))
	}
	return base64.StdEncoding.EncodeToString(buf)
}

// Languages 返回指定引擎支持的语言列表。
func Languages(name string) ([]Language, error) {
	model, ok := Resolve(name)
	if !ok {
		return nil, fmt.Errorf("未找到语音模型: %s", name)
	}
	raw, err := runtime.SpeechLanguages(model.ID)
	if err != nil {
		return nil, err
	}
	var out struct {
		Languages []Language `json:"languages"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("解析语言列表失败: %w", err)
	}
	return out.Languages, nil
}

// Version 返回指定引擎的构建版本。
func Version(name string) string {
	model, ok := Resolve(name)
	if !ok {
		return ""
	}
	raw, err := runtime.SpeechVersion(model.ID)
	if err != nil {
		return ""
	}
	var out struct {
		Version string `json:"version"`
	}
	if json.Unmarshal([]byte(raw), &out) != nil {
		return ""
	}
	return out.Version
}

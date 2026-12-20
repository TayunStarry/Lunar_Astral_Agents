package runtime

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
	"LunarSubsystem/SelenodeRuntime/ggufmeta"
	"LunarSubsystem/SelenodeRuntime/priorirouting"
)

const (
	priorChatCacheKey     = "priori-routing-tool"
	priorVisionCacheKey   = "priori-routing-vision-embed"
	priorVisionPrompt     = "描述这张图片"
	priorTranscribePrompt = "请准确转写这段音频中的语音内容，只输出转写文本，不要解释。"
)

// resolvePriorModelLocked 返回当前绑定的先验路由工具模型与用途键。
// 调用方需持有 mu 读锁。模型必须是 kind=tool。
func resolvePriorModelLocked() (hconfig.Model, string, bool) {
	if cfg == nil {
		return hconfig.Model{}, "", false
	}
	if _, ok := cfg.Mapping[hconfig.RolePrioriRouting]; !ok {
		return hconfig.Model{}, "", false
	}
	m, ok := cfg.Find(hconfig.RolePrioriRouting)
	if !ok || m.Kind != hconfig.KindTool {
		return hconfig.Model{}, "", false
	}
	return m, hconfig.RolePrioriRouting, true
}

// PriorEnabled 报告先验路由工具是否已配置（priori_routing 绑定了
// kind=tool 的模型）。为 true 时记忆库/搜索可走工具模型轻量链路。
func PriorEnabled() bool {
	mu.RLock()
	defer mu.RUnlock()
	_, _, ok := resolvePriorModelLocked()
	return ok
}

// loraRolesFromModel 从 PR08v2 单文件 GGUF 根元数据读取角色 → LoRA ID 映射。
// 映射由模型文件自身发布（priori.module.adapter.<role>.lora_id），不依赖外部配置；
// 三个标准适配器角色（asr/abstract/route）缺一不可（fail-closed）。
func loraRolesFromModel(modelPath string) (map[string]string, error) {
	path := strings.TrimSpace(modelPath)
	if path == "" {
		return nil, fmt.Errorf("先验路由工具缺少模型路径")
	}
	raw, err := ggufmeta.ReadStrings(path, "priori.module.adapter.")
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(priorirouting.LoRARoles))
	for suffix, id := range raw {
		if !strings.HasSuffix(suffix, ".lora_id") {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(suffix, ".lora_id")))
		id = strings.TrimSpace(id)
		if role != "" && id != "" {
			out[role] = id
		}
	}
	for _, role := range priorirouting.LoRARoles {
		if out[role] == "" {
			return nil, fmt.Errorf("模型 %s 缺少 PR08v2 适配器元数据 priori.module.adapter.%s.lora_id", path, role)
		}
	}
	return out, nil
}

// priorRuntimeCache 按模型文件指纹缓存先验路由服务与 LoRA 映射。
// 工具模型体积小但元数据读取仍需打开 GGUF，不能放在每次请求的热路径上重复做。
var (
	priorCacheMu sync.Mutex
	priorCache   struct {
		key   string
		svc   *priorirouting.Service
		loras map[string]string
	}
)

// priorCacheKey 用模型路径 + 文件大小 + 修改时间生成缓存键，文件被替换时自动失效。
func priorCacheKey(modelPath string) string {
	if st, err := os.Stat(modelPath); err == nil {
		return fmt.Sprintf("%s|%d|%d", modelPath, st.Size(), st.ModTime().UnixNano())
	}
	return modelPath
}

// ensurePriorArtifacts 返回缓存的先验路由服务与角色映射；未命中时读取一次 GGUF 并构建。
// 调用方不得修改返回的 map。
func ensurePriorArtifacts(model hconfig.Model, role string) (*priorirouting.Service, map[string]string, error) {
	key := priorCacheKey(model.Model)
	priorCacheMu.Lock()
	defer priorCacheMu.Unlock()
	if priorCache.key == key && priorCache.svc != nil {
		return priorCache.svc, priorCache.loras, nil
	}
	loras, err := loraRolesFromModel(model.Model)
	if err != nil {
		return nil, nil, fmt.Errorf("读取先验路由工具 LoRA 元数据失败: %w", err)
	}
	svc, err := priorirouting.New(&runtimePriorBackend{}, priorirouting.Config{
		Model: role,
		Loras: loras,
	})
	if err != nil {
		return nil, nil, err
	}
	priorCache.key, priorCache.svc, priorCache.loras = key, svc, loras
	return svc, loras, nil
}

// defaultPriorLoRA 返回当前先验路由单文件随附的指定角色 LoRA ID。
func defaultPriorLoRA(role string) string {
	mu.RLock()
	model, modelRole, ok := resolvePriorModelLocked()
	mu.RUnlock()
	if !ok {
		return ""
	}
	_, loras, err := ensurePriorArtifacts(model, modelRole)
	if err != nil {
		return ""
	}
	return loras[role]
}

// priorServiceLocked 返回先验路由服务；调用方需持有 mu 读锁。
func priorServiceLocked() (*priorirouting.Service, error) {
	model, role, ok := resolvePriorModelLocked()
	if !ok {
		return nil, fmt.Errorf("先验路由工具未配置：请在 models.yaml 将 priori_routing 绑定到 kind=tool 模型")
	}
	svc, _, err := ensurePriorArtifacts(model, role)
	if err != nil {
		return nil, err
	}
	return svc, nil
}

// PriorInvoke 通过统一 type 协议调用先验路由工具（唯一入口）。
// 返回统一 JSON 信封；工具模型只运行在 CPU 槽位，不会卸载 GPU 主模型。
// 服务不可用时也返回携带 ERR_BACKEND_UNAVAILABLE 的标准 JSON 错误信封。
func PriorInvoke(ctx context.Context, rawJSON string) (string, error) {
	mu.RLock()
	svc, err := priorServiceLocked()
	mu.RUnlock()
	if err != nil {
		var probe struct {
			Type priorirouting.RequestType `json:"type"`
		}
		_ = json.Unmarshal([]byte(rawJSON), &probe)
		perr := priorirouting.NewProtocolError(priorirouting.ErrorCodeBackendUnavailable, "service",
			priorirouting.ErrBackendUnavailable, err, nil, "先验路由服务不可用: %v", err)
		resp := priorirouting.ErrorResponse(probe.Type, "", perr)
		if body, mErr := json.Marshal(resp); mErr == nil {
			return string(body), err
		}
		return "", err
	}
	return svc.InvokeJSON(ctx, []byte(rawJSON))
}

// runtimePriorBackend 把 priorirouting.Backend 接到 Selenode 原生调用。
//
// 所有文本/视觉/音频/生成能力都走同一个工具模型句柄（CPU 槽位）：
//   - 文本嵌入：ht_embedding；
//   - 视觉嵌入与图片指令：ht_chat + 图片内容片段（return_token_hidden 用于向量）；
//   - 语音转写：ht_chat + input_audio 片段，音频经 ASR mmproj 与 audio adapter
//     直接投影为 Qwen3.5 token，不经过转写文本再分词；
//   - 人声提取：由先验路由工具模型句柄内的 selenode_spleeter 子能力执行（懒加载）。
type runtimePriorBackend struct{}

func (runtimePriorBackend) EmbedText(_ context.Context, model, text string, normalize bool) ([]float64, error) {
	vec, err := embedNative(model, text)
	if err != nil {
		return nil, err
	}
	if normalize {
		normalizeFloat64(vec)
	}
	return vec, nil
}

func normalizeFloat64(vec []float64) {
	var sum float64
	for _, v := range vec {
		sum += v * v
	}
	if sum == 0 {
		return
	}
	inv := 1 / math.Sqrt(sum)
	for i := range vec {
		vec[i] *= inv
	}
}

func (runtimePriorBackend) EmbedVision(_ context.Context, model string, req priorirouting.VisionEmbedRequest) ([]float64, error) {
	mime := strings.TrimSpace(req.ImageMime)
	if mime == "" {
		mime = "image/png"
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		prompt = priorVisionPrompt
	}
	body := map[string]any{
		"messages": []any{
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "text", "text": prompt},
					map[string]any{
						"type": "image_url",
						"image_url": map[string]any{
							"url": "data:" + mime + ";base64," + req.ImageBase64,
						},
					},
				},
			},
		},
		"thinking":            false,
		"max_tokens":          1,
		"temperature":         0.0,
		"top_p":               1.0,
		"top_k":               1,
		"repeat_penalty":      1.0,
		"return_token_hidden": true,
		"cache_key":           priorVisionCacheKey,
		"cache_priority":      0,
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	raw, err := Chat(model, string(payload), nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		TokenHiddenB64   string `json:"token_hidden_b64"`
		TokenHiddenWidth int    `json:"token_hidden_width"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("解析视觉嵌入响应失败: %w", err)
	}
	if out.TokenHiddenB64 == "" || out.TokenHiddenWidth <= 0 {
		return nil, fmt.Errorf("模型未返回 token_hidden，无法生成视觉嵌入")
	}
	bytesData, err := base64.StdEncoding.DecodeString(out.TokenHiddenB64)
	if err != nil {
		return nil, fmt.Errorf("视觉嵌入向量解码失败: %w", err)
	}
	width := out.TokenHiddenWidth
	if len(bytesData) < width*4 {
		return nil, fmt.Errorf("视觉嵌入向量长度不足: %d 字节，宽度 %d", len(bytesData), width)
	}
	vec := make([]float64, width)
	for i := 0; i < width; i++ {
		bits := binary.LittleEndian.Uint32(bytesData[i*4 : i*4+4])
		vec[i] = float64(math.Float32frombits(bits))
	}
	if req.Normalize {
		normalizeFloat64(vec)
	}
	return vec, nil
}

// priorInvokeDecode 通过唯一统一入口 PriorInvoke 调用能力并提取标准信封中的 result。
func priorInvokeDecode(ctx context.Context, payload map[string]any, result any) error {
	rawReq, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	rawResp, err := PriorInvoke(ctx, string(rawReq))
	if err != nil {
		return err
	}
	var env struct {
		OK     bool                     `json:"ok"`
		Error  *priorirouting.ErrorInfo `json:"error"`
		Result json.RawMessage          `json:"result"`
	}
	if err := json.Unmarshal([]byte(rawResp), &env); err != nil {
		return fmt.Errorf("解析统一协议响应失败: %w", err)
	}
	if !env.OK {
		if env.Error != nil && strings.TrimSpace(env.Error.Message) != "" {
			return fmt.Errorf("%s: %s", env.Error.Code, env.Error.Message)
		}
		return fmt.Errorf("先验路由调用失败")
	}
	if result == nil || len(env.Result) == 0 {
		return nil
	}
	if err := json.Unmarshal(env.Result, result); err != nil {
		return fmt.Errorf("解析先验路由结果失败: %w", err)
	}
	return nil
}

func (runtimePriorBackend) Transcribe(_ context.Context, model string, req priorirouting.TranscribeRequest) (string, error) {
	audioB64 := strings.TrimSpace(req.AudioBase64)
	format := strings.TrimSpace(req.AudioFormat)
	if format == "" {
		format = "wav"
	}
	if audioB64 == "" {
		path := strings.TrimSpace(req.WAVPath)
		if path == "" {
			return "", fmt.Errorf("语音转写缺少音频输入")
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("读取音频失败: %w", err)
		}
		audioB64 = base64.StdEncoding.EncodeToString(raw)
		format = "wav"
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		prompt = priorTranscribePrompt
	}
	if lang := strings.TrimSpace(req.Language); lang != "" {
		prompt += " 语言提示：" + lang
	}
	body := map[string]any{
		"messages": []any{
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "text", "text": prompt},
					map[string]any{
						"type": "input_audio",
						"input_audio": map[string]any{
							"data":   audioB64,
							"format": format,
						},
					},
				},
			},
		},
		"thinking":       false,
		"max_tokens":     512,
		"temperature":    0.0,
		"top_p":          1.0,
		"top_k":          1,
		"repeat_penalty": 1.0,
		"cache_key":      priorChatCacheKey,
		"cache_priority": 1,
	}
	loraID := strings.TrimSpace(req.LoRA)
	if loraID == "" {
		loraID = defaultPriorLoRA("asr")
	}
	if loraID != "" {
		body["lora_id"] = loraID
	}
	// PR08v2：转写请求结构上不携带 n-gram 开关，绝不下发 engram 字段。
	payload, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	raw, err := Chat(model, string(payload), nil)
	if err != nil {
		return "", err
	}
	var out struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return "", fmt.Errorf("解析转写响应失败: %w", err)
	}
	return strings.TrimSpace(out.Text), nil
}

func buildPriorMessages(messages []priorirouting.Message) []any {
	out := make([]any, 0, len(messages))
	for _, msg := range messages {
		role := msg.Role
		if role == "" {
			role = "user"
		}
		out = append(out, map[string]any{"role": role, "content": msg.Content})
	}
	return out
}

func (runtimePriorBackend) Chat(_ context.Context, model string, req priorirouting.ChatRequest) (priorirouting.ChatResponse, error) {
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 256
	}
	body := map[string]any{
		"messages":       buildPriorMessages(req.Messages),
		"thinking":       req.Thinking,
		"max_tokens":     maxTokens,
		"temperature":    req.Temperature,
		"top_p":          1.0,
		"top_k":          1,
		"repeat_penalty": 1.05,
		"cache_key":      priorChatCacheKey,
		"cache_priority": 1,
	}
	if req.Reverse != nil {
		if req.Reverse.Count <= 0 || len(req.Reverse.Vectors) == 0 ||
			len(req.Reverse.Vectors)%req.Reverse.Count != 0 {
			return priorirouting.ChatResponse{}, fmt.Errorf("reverse 向量数量与长度不匹配")
		}
		dim := len(req.Reverse.Vectors) / req.Reverse.Count
		raw := make([]byte, 0, len(req.Reverse.Vectors)*4)
		var buf [4]byte
		for _, v := range req.Reverse.Vectors {
			binary.LittleEndian.PutUint32(buf[:], math.Float32bits(float32(v)))
			raw = append(raw, buf[:]...)
		}
		body["reverse_embedding_b64"] = base64.StdEncoding.EncodeToString(raw)
		body["reverse_vector_count"] = req.Reverse.Count
		body["reverse_modality"] = req.Reverse.Modality
		body["reverse_vector_dim"] = dim
		// reverse 不使用跨请求 KV 快照，且强制关闭 n-gram；repeat_penalty 设为 1.0
		// 与训练评估的贪心解码口径一致。
		delete(body, "cache_key")
		delete(body, "cache_priority")
		delete(body, "engram")
		body["repeat_penalty"] = 1.0
	}
	if strings.TrimSpace(req.LoRA) != "" {
		body["lora_id"] = req.LoRA
	}
	if req.Ngram && req.Reverse == nil {
		body["engram"] = true
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return priorirouting.ChatResponse{}, err
	}
	raw, err := Chat(model, string(payload), nil)
	if err != nil {
		return priorirouting.ChatResponse{}, err
	}
	var out struct {
		Text                string  `json:"text"`
		EngramHits          int     `json:"engram_hits"`
		EngramEntries       int     `json:"engram_entries"`
		EngramGateMean      float64 `json:"engram_gate_mean"`
		EngramTop1Changed   uint64  `json:"engram_top1_changed"`
		ReverseUsed         bool    `json:"reverse_used"`
		ReverseSoftTokens   int     `json:"reverse_soft_tokens"`
		ReverseModality     string  `json:"reverse_modality"`
		ReverseNgramBlocked bool    `json:"reverse_ngram_blocked"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return priorirouting.ChatResponse{}, fmt.Errorf("解析生成响应失败: %w", err)
	}
	return priorirouting.ChatResponse{
		Text:                out.Text,
		NgramHits:           out.EngramHits,
		NgramEntries:        out.EngramEntries,
		NgramGateMean:       out.EngramGateMean,
		NgramTop1Changed:    out.EngramTop1Changed,
		ReverseUsed:         out.ReverseUsed,
		ReverseSoftTokens:   out.ReverseSoftTokens,
		ReverseModality:     out.ReverseModality,
		ReverseNgramBlocked: out.ReverseNgramBlocked,
	}, nil
}

// Separate 调用 selenode_spleeter（CPU）提取人声，并把 16 kHz 单声道结果写成 WAV
// 文件（供单独输出或继续送入语音转写 / 歌词匹配）。
func (runtimePriorBackend) Separate(_ context.Context, model string, req priorirouting.SeparateRequest) (priorirouting.SeparateResult, error) {
	path := strings.TrimSpace(req.WAVPath)
	if path == "" {
		return priorirouting.SeparateResult{}, fmt.Errorf("人声提取缺少 audio_path")
	}
	reqJSON, err := json.Marshal(map[string]any{"audio_path": path})
	if err != nil {
		return priorirouting.SeparateResult{}, err
	}
	raw, err := separateNative(model, string(reqJSON))
	if err != nil {
		return priorirouting.SeparateResult{}, err
	}
	var out struct {
		SampleRate int    `json:"sample_rate"`
		NSamples   int    `json:"n_samples"`
		SamplesB64 string `json:"samples_b64"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return priorirouting.SeparateResult{}, fmt.Errorf("解析人声提取响应失败: %w", err)
	}
	if out.SampleRate != 16000 {
		return priorirouting.SeparateResult{}, fmt.Errorf("人声提取采样率异常: %d", out.SampleRate)
	}
	pcm, err := base64.StdEncoding.DecodeString(out.SamplesB64)
	if err != nil {
		return priorirouting.SeparateResult{}, fmt.Errorf("人声样本解码失败: %w", err)
	}
	if len(pcm) == 0 || len(pcm)%4 != 0 {
		return priorirouting.SeparateResult{}, fmt.Errorf("人声样本长度异常: %d", len(pcm))
	}
	n := len(pcm) / 4
	samples := make([]float32, n)
	for i := 0; i < n; i++ {
		samples[i] = math.Float32frombits(binary.LittleEndian.Uint32(pcm[i*4 : i*4+4]))
	}
	wav := encodePCM16WAV16k(samples)

	outDir := strings.TrimSpace(req.OutputDir)
	fileName := "vocals.wav"
	if outDir == "" {
		outDir = filepath.Join(os.TempDir(), "priori-routing-tool")
		fileName = fmt.Sprintf("vocals-%d.wav", time.Now().UnixNano())
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return priorirouting.SeparateResult{}, fmt.Errorf("创建人声输出目录失败: %w", err)
	}
	outPath := filepath.Join(outDir, fileName)
	if err := os.WriteFile(outPath, wav, 0o644); err != nil {
		return priorirouting.SeparateResult{}, fmt.Errorf("写出人声文件失败: %w", err)
	}
	return priorirouting.SeparateResult{VocalsPath: outPath}, nil
}

// encodePCM16WAV16k 把 16 kHz 单声道 float32 样本编码为标准 PCM16 WAV。
func encodePCM16WAV16k(samples []float32) []byte {
	const (
		channels   = 1
		sampleRate = 16000
		bits       = 16
	)
	dataBytes := len(samples) * 2
	wav := make([]byte, 44+dataBytes)
	copy(wav[0:4], "RIFF")
	binary.LittleEndian.PutUint32(wav[4:8], uint32(36+dataBytes))
	copy(wav[8:16], "WAVEfmt ")
	binary.LittleEndian.PutUint32(wav[16:20], 16)
	binary.LittleEndian.PutUint16(wav[20:22], 1)
	binary.LittleEndian.PutUint16(wav[22:24], channels)
	binary.LittleEndian.PutUint32(wav[24:28], sampleRate)
	binary.LittleEndian.PutUint32(wav[28:32], sampleRate*channels*bits/8)
	binary.LittleEndian.PutUint16(wav[32:34], channels*bits/8)
	binary.LittleEndian.PutUint16(wav[34:36], bits)
	copy(wav[36:40], "data")
	binary.LittleEndian.PutUint32(wav[40:44], uint32(dataBytes))
	for i, f := range samples {
		if f > 1 {
			f = 1
		} else if f < -1 {
			f = -1
		}
		s := int16(f * 32767)
		binary.LittleEndian.PutUint16(wav[44+i*2:44+i*2+2], uint16(s))
	}
	return wav
}

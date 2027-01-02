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
	priorChatCacheKey     = "lunar-quadcore-tool"
	priorTranscribePrompt = "请准确转写这段音频中的语音内容，只输出转写文本，不要解释。"
)

// resolveToolRoleModelLocked 返回指定用途键绑定的工具模型。调用方需持有 mu 读锁。
func resolveToolRoleModelLocked(role string) (hconfig.Model, bool) {
	if cfg == nil {
		return hconfig.Model{}, false
	}
	if _, ok := cfg.Mapping[role]; !ok {
		return hconfig.Model{}, false
	}
	m, ok := cfg.Find(role)
	if !ok || m.Kind != hconfig.KindTool {
		return hconfig.Model{}, false
	}
	return m, true
}

// resolvePriorModelLocked 返回当前绑定的嵌入工具模型与用途键。
// 调用方需持有 mu 读锁。模型必须是 kind=tool 且能力为嵌入（tool_role 留空或 embed）。
func resolvePriorModelLocked() (hconfig.Model, string, bool) {
	m, ok := resolveToolRoleModelLocked(hconfig.RoleDefaultTool)
	if !ok || (m.ToolRole != "" && m.ToolRole != hconfig.ToolRoleEmbed) {
		return hconfig.Model{}, "", false
	}
	return m, hconfig.RoleDefaultTool, true
}

// PriorEnabled 报告工具模型是否已配置（default_tool 绑定了 kind=tool 的模型）。
func PriorEnabled() bool {
	mu.RLock()
	defer mu.RUnlock()
	_, _, ok := resolvePriorModelLocked()
	return ok
}

// loraRolesFromModel 从 PR11 单文件 GGUF 根元数据读取角色 → LoRA ID 映射。
// 映射由模型文件自身发布（priori.module.adapter.<role>.lora_id），不依赖外部配置；
// PR11 只有 asr 一个适配器角色（fail-closed），abstract / route 已移除。
func loraRolesFromModel(modelPath string) (map[string]string, error) {
	path := strings.TrimSpace(modelPath)
	if path == "" {
		return nil, fmt.Errorf("Lunar-QuadCore 工具模型缺少模型路径")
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
			return nil, fmt.Errorf("模型 %s 缺少 PR11 适配器元数据 priori.module.adapter.%s.lora_id", path, role)
		}
	}
	return out, nil
}

// priorRuntimeCache 按模型文件指纹缓存工具服务与 LoRA 映射。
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

// priorRoleFingerprint 返回某工具用途键当前绑定模型的缓存指纹；未绑定时明确标出。
func priorRoleFingerprint(role string) string {
	m, ok := resolveToolRoleModelLocked(role)
	if !ok {
		return role + "=<missing>"
	}
	return role + "=" + priorCacheKey(m.Model)
}

// priorSplitConfigLocked 构造工具服务配置：旧版单权重统一模型（tool_role 为空）保留
// LoRA 与 core 语言化；拆分的 embeddinggemma-2 槽使用独立 ASR/spleeter 模型、无 LoRA，
// 反向印象走确定性模板。
func priorSplitConfigLocked(model hconfig.Model, role string) (priorirouting.Config, map[string]string, string, error) {
	if model.ToolRole == "" {
		loras, err := loraRolesFromModel(model.Model)
		if err != nil {
			return priorirouting.Config{}, nil, "", fmt.Errorf("读取工具模型 LoRA 元数据失败: %w", err)
		}
		cfg := priorirouting.Config{Model: role, Loras: loras}
		key := priorCacheKey(model.Model) + "|legacy|" + role
		return cfg, loras, key, nil
	}
	asrRole := hconfig.RoleDefaultToolASR
	if _, ok := resolveToolRoleModelLocked(asrRole); !ok {
		asrRole = role
	}
	spleeterRole := hconfig.RoleDefaultToolSpleeter
	if _, ok := resolveToolRoleModelLocked(spleeterRole); !ok {
		spleeterRole = role
	}
	cfg := priorirouting.Config{
		Model:          role,
		ASRModel:       asrRole,
		SpleeterModel:  spleeterRole,
		NoLoRA:         true,
		DisableChat:    true,
		TextEmbedStyle: "gemma",
	}
	key := priorCacheKey(model.Model) + "|split|" + role + "|" + priorRoleFingerprint(asrRole) + "|" +
		priorRoleFingerprint(spleeterRole)
	return cfg, nil, key, nil
}

// ensurePriorArtifacts 返回缓存的服务与角色映射；未命中时读取一次 GGUF 并构建。
func ensurePriorArtifacts(model hconfig.Model, role string) (*priorirouting.Service, map[string]string, error) {
	priorCacheMu.Lock()
	defer priorCacheMu.Unlock()
	svcCfg, loras, key, err := priorSplitConfigLocked(model, role)
	if err != nil {
		return nil, nil, err
	}
	if priorCache.key == key && priorCache.svc != nil {
		return priorCache.svc, priorCache.loras, nil
	}
	svc, err := priorirouting.New(&runtimePriorBackend{}, svcCfg)
	if err != nil {
		return nil, nil, err
	}
	priorCache.key, priorCache.svc, priorCache.loras = key, svc, loras
	return svc, loras, nil
}

// defaultPriorLoRA 返回当前 PR11 单文件随附的指定角色 LoRA ID。
func defaultPriorLoRA(role string) string {
	mu.RLock()
	defer mu.RUnlock()
	model, modelRole, ok := resolvePriorModelLocked()
	if !ok {
		return ""
	}
	_, loras, err := ensurePriorArtifacts(model, modelRole)
	if err != nil {
		return ""
	}
	return loras[role]
}

// priorServiceLocked 返回工具服务；调用方需持有 mu 读锁。
func priorServiceLocked() (*priorirouting.Service, error) {
	model, role, ok := resolvePriorModelLocked()
	if !ok {
		return nil, fmt.Errorf("工具模型未配置：请在 models.yaml 将 default_tool 绑定到 kind=tool 模型")
	}
	svc, _, err := ensurePriorArtifacts(model, role)
	if err != nil {
		return nil, err
	}
	return svc, nil
}

// PriorInvoke 通过统一 type 协议调用 PR11 工具模型（唯一入口）。
// 返回统一 JSON 信封；工具模型只运行在 CPU 槽位，不会卸载 GPU 主模型。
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
			priorirouting.ErrBackendUnavailable, err, nil, "工具模型服务不可用: %v", err)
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
// 所有能力走同一个 PR11 工具模型句柄（CPU 槽位），由本层按任务显式分发：
//   - 文本嵌入：ht_embedding（PR11 embed.text 投影）；
//   - 图像嵌入：ht_embed_image（PR11 embed.image 对齐）；
//   - 逐向量反向：ht_reverse_concepts（reverse.concept）→ ht_chat（core 语言化）；
//   - 语音转写：ht_chat + input_audio + adapter.asr；
//   - 人声分离：ht_separate（tool.spleeter）。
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

func (runtimePriorBackend) EmbedImage(_ context.Context, model string, req priorirouting.VisionEmbedRequest) (priorirouting.VisionEmbedResult, error) {
	if strings.TrimSpace(req.ImageDataURL) == "" {
		return priorirouting.VisionEmbedResult{}, fmt.Errorf("图像嵌入缺少图片数据")
	}
	rawJSON, err := embedImageNativeJSON(model, req.ImageDataURL)
	if err != nil {
		return priorirouting.VisionEmbedResult{}, err
	}
	var out priorirouting.VisionEmbedResult
	if err := json.Unmarshal([]byte(rawJSON), &out); err != nil {
		return priorirouting.VisionEmbedResult{}, fmt.Errorf("解析图像嵌入响应失败: %w", err)
	}
	return out, nil
}

func (runtimePriorBackend) ReverseConcepts(_ context.Context, model string, req priorirouting.ReverseConceptRequest) (priorirouting.ReverseConceptResult, error) {
	if len(req.Vectors) == 0 {
		return priorirouting.ReverseConceptResult{}, fmt.Errorf("反向概念缺少向量")
	}
	dim := len(req.Vectors[0])
	if dim <= 0 {
		return priorirouting.ReverseConceptResult{}, fmt.Errorf("反向向量维度非法")
	}
	raw := make([]byte, 0, len(req.Vectors)*dim*4)
	var buf [4]byte
	for i, vec := range req.Vectors {
		if len(vec) != dim {
			return priorirouting.ReverseConceptResult{}, fmt.Errorf("第 %d 个向量维度 %d 与首个 %d 不一致", i, len(vec), dim)
		}
		for _, v := range vec {
			binary.LittleEndian.PutUint32(buf[:], math.Float32bits(float32(v)))
			raw = append(raw, buf[:]...)
		}
	}
	body := map[string]any{
		"vectors_b64": base64.StdEncoding.EncodeToString(raw),
		"count":       len(req.Vectors),
		"dim":         dim,
		"modality":    req.Modality,
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return priorirouting.ReverseConceptResult{}, err
	}
	outJSON, err := reverseConceptsNative(model, string(payload))
	if err != nil {
		return priorirouting.ReverseConceptResult{}, err
	}
	var out priorirouting.ReverseConceptResult
	if err := json.Unmarshal([]byte(outJSON), &out); err != nil {
		return priorirouting.ReverseConceptResult{}, fmt.Errorf("解析反向概念响应失败: %w", err)
	}
	return out, nil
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
		return fmt.Errorf("工具模型调用失败")
	}
	if result == nil || len(env.Result) == 0 {
		return nil
	}
	if err := json.Unmarshal(env.Result, result); err != nil {
		return fmt.Errorf("解析工具模型结果失败: %w", err)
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
	// 拆分槽的 ASR 成员（Qwen3-ASR）直接走原生 ht_transcribe，不需要 LoRA/生成主干。
	mu.RLock()
	asrModel, asrOK := resolveToolRoleModelLocked(model)
	mu.RUnlock()
	if asrOK && asrModel.ToolRole == hconfig.ToolRoleASR {
		return transcribeToolNative(model, audioB64, format)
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

// transcribeToolNative 用独立 ASR 工具模型（Qwen3-ASR）执行原生 ht_transcribe。
func transcribeToolNative(modelID, wavBase64, format string) (string, error) {
	s, l, ok := pinEngine()
	if !ok {
		return "", fmt.Errorf("统一推理引擎未初始化")
	}
	defer leaveEngine()
	h, release, err := s.Acquire(modelID)
	if err != nil {
		return "", err
	}
	defer release()
	payload, err := json.Marshal(map[string]any{
		"audio":  wavBase64,
		"format": format,
	})
	if err != nil {
		return "", err
	}
	raw, err := l.Transcribe(h, string(payload))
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
		maxTokens = 64
	}
	// PR11 反向印象语言化：贪心解码、repeat_penalty=1.0、thinking=false，
	// 不使用跨请求 KV 快照（避免不同向量的提示互相污染，与 PR10 评测口径一致）。
	body := map[string]any{
		"messages":       buildPriorMessages(req.Messages),
		"thinking":       req.Thinking,
		"max_tokens":     maxTokens,
		"temperature":    req.Temperature,
		"top_p":          1.0,
		"top_k":          1,
		"repeat_penalty": 1.0,
		"cache_priority": 0,
	}
	if strings.TrimSpace(req.LoRA) != "" {
		body["lora_id"] = req.LoRA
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
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return priorirouting.ChatResponse{}, fmt.Errorf("解析生成响应失败: %w", err)
	}
	return priorirouting.ChatResponse{Text: out.Text}, nil
}

// Separate 调用 selenode_spleeter（CPU）提取人声，并把 16 kHz 单声道结果写成 WAV 文件。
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
		outDir = filepath.Join(os.TempDir(), "lunar-quadcore-tool")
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
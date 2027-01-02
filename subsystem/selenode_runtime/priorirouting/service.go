package priorirouting

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Service Lunar-QuadCore PR11 显式四能力服务的唯一入口：类型解析、能力规划与统一分派。
type Service struct {
	backend Backend
	cfg     Config
}

// New 创建服务；backend 必须非空。
func New(backend Backend, cfg Config) (*Service, error) {
	if backend == nil {
		return nil, errors.New("priorirouting: backend 不能为空")
	}
	return &Service{backend: backend, cfg: cfg.normalized()}, nil
}

// EmbedResult 图文嵌入结果（文本与图片共用同一 1024 维 L2 向量空间）。
// 按输入顺序（先文本后图片）逐项输出到 Embeddings；单输入时 Embedding 保留首条向量。
// IgnoredVectorInputs 记录混合输入中被自动清洗过滤掉的向量条目数量。
type EmbedResult struct {
	Modality            string             `json:"modality"`
	Embedding           []float64          `json:"embedding,omitempty"`
	Embeddings          [][]float64        `json:"embeddings,omitempty"`
	Modalities          []string           `json:"modalities,omitempty"`
	Count               int                `json:"count"`
	Dim                 int                `json:"dim"`
	Normalized          bool               `json:"normalized"`
	IgnoredVectorInputs int                `json:"ignored_vector_inputs"`
	Frames              []VisionEmbedFrame `json:"frames,omitempty"`
}

// TranscribeResult 语音转写结果。
type TranscribeResult struct {
	Text       string `json:"text"`
	VocalsPath string `json:"vocals_path,omitempty"`
}

// ReverseVectorResult 单个向量的反向语义理解结果（独立概念头 + 独立记忆检索 + 独立语言化）。
type ReverseVectorResult struct {
	Index            int      `json:"index"`
	Modality         string   `json:"modality"`
	Impression       string   `json:"impression"`
	Concepts         []string `json:"concepts"`
	MemoryRef        string   `json:"memory_ref"`
	MemorySimilarity float64  `json:"memory_similarity"`
	TopConceptProb   float64  `json:"top_concept_prob,omitempty"`
}

// ReverseResult 逐向量反向理解结果：每个输入向量独立输出一条自然语言“印象”，不做多向量融合。
type ReverseResult struct {
	Modality    string                `json:"modality"`
	VectorCount int                   `json:"vector_count"`
	Dim         int                   `json:"dim"`
	Results     []ReverseVectorResult `json:"results"`
}

// Invoke 执行一次统一入口调用（原始 JSON 请求）。无论成功或失败，返回的 Response
// 都已填充统一信封所需的 ok/type/requested_type/route/error/elapsed_ms 字段。
func (s *Service) Invoke(ctx context.Context, raw []byte) (Response, error) {
	start := time.Now()
	resp := Response{
		OK:    false,
		Route: RoutePlan{Backend: "cpu", Tier: "explicit"},
	}
	if s != nil {
		resp.Route.Model = s.cfg.Model
	}
	fail := func(err error) (Response, error) {
		resp.OK = false
		resp.Error = ErrorInfoOf(err)
		resp.ElapsedMS = time.Since(start).Milliseconds()
		return resp, err
	}
	if s == nil || s.backend == nil {
		return fail(NewProtocolError(ErrorCodeInternal, "service", nil, errors.New("priorirouting: 服务未初始化"), nil, "工具模型服务未初始化"))
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !json.Valid(raw) {
		return fail(NewProtocolError(ErrorCodeInvalidJSON, "decode", ErrInvalidJSON, nil, nil, "请求不是合法 JSON"))
	}
	var req InvokeRequest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return fail(NewProtocolError(ErrorCodeInvalidRequest, "decode", ErrInvalidRequest, err, nil, "请求字段不符合统一协议: %v", err))
	}
	resp.RequestedType = RequestType(strings.TrimSpace(string(req.Type)))
	resp.Type = strings.TrimSpace(string(req.Type))
	if resp.RequestedType == "" {
		return fail(InvalidRequest("type", "缺少必填字段 type（可选值：%s）", AllowedTypeList()))
	}
	capability, ok := resp.RequestedType.Capability()
	if !ok {
		return fail(NewProtocolError(ErrorCodeUnsupportedType, "type", ErrUnsupportedType, nil,
			map[string]any{"type": string(req.Type), "allowed": ValidTypes()},
			"不支持的 type %q；可选值严格限定为 %s（显式能力调用，不支持自动路由）", req.Type, AllowedTypeList()))
	}
	plan, err := s.planCapability(req, capability)
	if err != nil {
		return fail(err)
	}
	resp.Type = string(capability)
	resp.Route = plan

	var result any
	switch capability {
	case CapEmbed:
		result, err = s.handleEmbed(ctx, req, plan)
	case CapASR:
		result, err = s.handleASR(ctx, req, plan)
	case CapSpleeter:
		result, err = s.handleSpleeter(ctx, req, plan)
	case CapReverse:
		result, err = s.handleReverse(ctx, req, plan)
	default:
		err = NewProtocolError(ErrorCodeUnsupportedType, "dispatch", ErrUnsupportedType, nil,
			map[string]any{"type": string(capability)}, "未注册的能力: %s", capability)
	}
	if err != nil {
		return fail(err)
	}
	resp.OK = true
	resp.Result = result
	resp.ElapsedMS = time.Since(start).Milliseconds()
	return resp, nil
}

// InvokeJSON 是统一出口：始终返回合法 JSON 响应信封（包括所有业务/协议错误），
// 仅当 JSON 编码本身异常时才返回 error。
func (s *Service) InvokeJSON(ctx context.Context, raw []byte) (string, error) {
	resp, _ := s.Invoke(ctx, raw)
	out, err := json.Marshal(resp)
	if err != nil {
		fallback := Response{
			OK: false,
			Route: RoutePlan{
				Backend: "cpu",
			},
			Error: &ErrorInfo{Code: ErrorCodeInternal, Message: err.Error()},
		}
		if b, mErr := json.Marshal(fallback); mErr == nil {
			return string(b), nil
		}
		return "{}", err
	}
	return string(out), nil
}

func decodeParams(raw json.RawMessage, dst any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return NewProtocolError(ErrorCodeInvalidRequest, "params", ErrInvalidRequest, err, nil, "params 解析失败: %v", err)
	}
	return nil
}

// countIgnoredVectors 统计 embed 混合输入里会被自动清洗忽略的向量条目数。
func countIgnoredVectors(in Input) int {
	n := 0
	if len(in.Embedding) > 0 {
		n++
	}
	n += len(in.Embeddings)
	if len(in.Vector) > 0 {
		n++
	}
	n += len(in.Vectors)
	for _, group := range in.VectorSets {
		n += len(group)
	}
	return n
}

// collectEmbedInputs 收集文本与图片输入（保持字段语义；text/texts 与 image_base64/images 可同时存在）。
func collectEmbedInputs(req InvokeRequest, modality string) (texts, images []string) {
	if modality == "" || modality == "auto" || modality == "text" {
		if len(req.Input.Texts) > 0 {
			for _, t := range req.Input.Texts {
				if strings.TrimSpace(t) != "" {
					texts = append(texts, strings.TrimSpace(t))
				}
			}
		}
		if t := strings.TrimSpace(req.Input.Text); t != "" {
			texts = append(texts, t)
		}
	}
	if modality == "" || modality == "auto" || modality == "image" {
		if len(req.Input.Images) > 0 {
			for _, im := range req.Input.Images {
				if strings.TrimSpace(im) != "" {
					images = append(images, strings.TrimSpace(im))
				}
			}
		}
		if im := strings.TrimSpace(req.Input.ImageBase64); im != "" {
			images = append(images, im)
		}
	}
	return texts, images
}

// handleEmbed PR11 能力 1 + 能力 3：
// 单段/多段文本、单张/多帧图片逐项输出嵌入向量数组；混合输入中的向量字段自动清洗忽略。
func (s *Service) handleEmbed(ctx context.Context, req InvokeRequest, plan RoutePlan) (any, error) {
	var params EmbedParams
	if err := decodeParams(req.Params, &params); err != nil {
		return nil, err
	}
	modality := strings.ToLower(strings.TrimSpace(params.Modality))
	if modality == "" {
		modality = "auto"
	}
	if modality != "auto" && modality != "text" && modality != "image" {
		return nil, InvalidRequest("embed.params", "params.modality 只能是 auto/text/image，实际: %q", params.Modality)
	}
	ignored := countIgnoredVectors(req.Input)
	texts, images := collectEmbedInputs(req, modality)
	if len(texts) == 0 && len(images) == 0 {
		return nil, InvalidRequest("embed", "清洗后没有可处理的文本（text/texts）或图片（image_base64/images）输入（向量字段会被忽略）")
	}
	if modality == "text" && len(texts) == 0 {
		return nil, InvalidRequest("embed.text", "embed 文本模态缺少 input.text 或 input.texts")
	}
	if modality == "image" && len(images) == 0 {
		return nil, InvalidRequest("embed.image", "embed 图片模态缺少 input.image_base64 或 input.images")
	}
	out := EmbedResult{Normalized: true, IgnoredVectorInputs: ignored}

	if len(texts) > 0 {
		for _, text := range texts {
			text = embedTextForModel(s.cfg.TextEmbedStyle, params.Purpose, text)
			vec, err := s.backend.EmbedText(ctx, plan.Model, text, true)
			if err != nil {
				return nil, NewProtocolError(ErrorCodeEmbedFailed, "embed.text", ErrEmbedFailed, err, nil, "文本嵌入失败: %v", err)
			}
			if len(vec) == 0 {
				return nil, NewProtocolError(ErrorCodeEmbedFailed, "embed.text", ErrEmbedFailed, errors.New("返回空向量"), nil, "文本嵌入返回空向量")
			}
			if out.Dim != 0 && len(vec) != out.Dim {
				return nil, NewProtocolError(ErrorCodeEmbedFailed, "embed.text", ErrEmbedFailed,
					errors.New("向量维度不一致"), nil, "文本嵌入维度 %d 与前面向量维度 %d 不一致", len(vec), out.Dim)
			}
			out.Dim = len(vec)
			out.Embeddings = append(out.Embeddings, vec)
			out.Modalities = append(out.Modalities, "text")
		}
	}

	for idx, imageInput := range images {
		frames, err := PrepareImageFrames(imageInput, req.Input.ImageMime)
		if err != nil {
			return nil, NewProtocolError(ErrorCodeImagePreprocess, "embed.image.frames", ErrImagePreprocess, err,
				map[string]any{"image_index": idx}, "第 %d 张图片解码失败: %v", idx, err)
		}
		for fi, dataURL := range frames {
			res, err := s.backend.EmbedImage(ctx, plan.Model, VisionEmbedRequest{ImageDataURL: dataURL})
			if err != nil {
				detail := map[string]any{"image_index": idx, "frame_index": fi, "vector_count": len(out.Embeddings)}
				return nil, NewProtocolError(ErrorCodeEmbedFailed, "embed.image", ErrEmbedFailed, err, detail,
					"第 %d 张图片第 %d 帧嵌入失败: %v", idx, fi, err)
			}
			if len(res.Embeddings) == 0 {
				return nil, NewProtocolError(ErrorCodeEmbedFailed, "embed.image", ErrEmbedFailed, errors.New("返回空向量"), nil, "图片嵌入返回空向量")
			}
			for k, vec := range res.Embeddings {
				if out.Dim != 0 && len(vec) != out.Dim {
					return nil, NewProtocolError(ErrorCodeEmbedFailed, "embed.image", ErrEmbedFailed,
						errors.New("向量维度不一致"), nil, "图片嵌入维度 %d 与前面向量维度 %d 不一致", len(vec), out.Dim)
				}
				out.Dim = len(vec)
				out.Embeddings = append(out.Embeddings, vec)
				out.Modalities = append(out.Modalities, "image")
				if k < len(res.Frames) {
					out.Frames = append(out.Frames, res.Frames[k])
				} else {
					out.Frames = append(out.Frames, VisionEmbedFrame{})
				}
			}
		}
	}

	out.Count = len(out.Embeddings)
	if out.Count == 0 {
		return nil, NewProtocolError(ErrorCodeEmbedFailed, "embed", ErrEmbedFailed, errors.New("没有输出向量"), nil, "embed 未产生任何嵌入向量")
	}
	out.Embedding = out.Embeddings[0]
	switch {
	case len(texts) > 0 && len(images) > 0:
		out.Modality = "mixed"
	case len(images) > 0:
		out.Modality = "image"
	default:
		out.Modality = "text"
	}
	return out, nil
}

// handleASR 统一 asr 能力：可选前置 spleeter 提取人声，再走 adapter.asr。
func (s *Service) handleASR(ctx context.Context, req InvokeRequest, plan RoutePlan) (any, error) {
	var params TranscribeParams
	if err := decodeParams(req.Params, &params); err != nil {
		return nil, err
	}
	audioB64 := strings.TrimSpace(req.Input.AudioBase64)
	wavPath := strings.TrimSpace(req.Input.WAVPath)
	if audioB64 == "" && wavPath == "" {
		return nil, InvalidRequest("asr", "asr 需要 input.audio_base64 或 input.wav_path")
	}
	format := strings.TrimSpace(req.Input.AudioFormat)
	if format == "" {
		format = "wav"
	}
	vocalsPath := ""
	if params.VocalsOnly {
		if wavPath == "" {
			return nil, InvalidRequest("asr.vocals_only", "asr 的 vocals_only 需要 input.wav_path")
		}
		sep, err := s.backend.Separate(ctx, s.cfg.SpleeterModel, SeparateRequest{WAVPath: wavPath, Stems: "vocals"})
		if err != nil {
			return nil, NewProtocolError(ErrorCodeSpleeterFailed, "asr.vocals_only", ErrSpleeterFailed, err, nil, "前置人声提取失败: %v", err)
		}
		vocalsPath = sep.VocalsPath
		if vocalsPath == "" {
			return nil, NewProtocolError(ErrorCodeSpleeterFailed, "asr.vocals_only", ErrSpleeterFailed, errors.New("未返回 vocals_path"), nil, "人声提取未返回 vocals_path")
		}
		wavPath = vocalsPath
		audioB64 = ""
	}
	text, err := s.backend.Transcribe(ctx, plan.Model, TranscribeRequest{
		AudioBase64: audioB64,
		AudioFormat: format,
		WAVPath:     wavPath,
		Language:    params.Language,
		Prompt:      params.Prompt,
		LoRA:        plan.LoRA,
	})
	if err != nil {
		return nil, NewProtocolError(ErrorCodeASRFailed, "asr", ErrASRFailed, err, nil, "语音转写失败: %v", err)
	}
	return TranscribeResult{Text: text, VocalsPath: vocalsPath}, nil
}

// handleSpleeter 统一 spleeter 能力：人声提取。
func (s *Service) handleSpleeter(ctx context.Context, req InvokeRequest, plan RoutePlan) (any, error) {
	var params SpleeterParams
	if err := decodeParams(req.Params, &params); err != nil {
		return nil, err
	}
	wavPath := strings.TrimSpace(req.Input.WAVPath)
	if wavPath == "" {
		return nil, InvalidRequest("spleeter", "spleeter 缺少 input.wav_path")
	}
	stems := strings.TrimSpace(params.Stems)
	if stems == "" {
		stems = "vocals"
	}
	if stems != "vocals" {
		return nil, InvalidRequest("spleeter.params", "未知 stems %q（仅支持 vocals）", stems)
	}
	res, err := s.backend.Separate(ctx, plan.Model, SeparateRequest{
		WAVPath:   wavPath,
		OutputDir: params.OutputDir,
		Stems:     stems,
	})
	if err != nil {
		return nil, NewProtocolError(ErrorCodeSpleeterFailed, "spleeter", ErrSpleeterFailed, err, nil, "人声提取失败: %v", err)
	}
	res.Stems = stems
	return res, nil
}

// collectReverseVectors 按输入字段顺序收集所有待反向理解的向量（单向量、批量向量与向量集合展平）。
func collectReverseVectors(in Input) ([][]float64, error) {
	out := make([][]float64, 0, 4)
	appendOne := func(v []float64) error {
		if len(v) == 0 {
			return nil
		}
		out = append(out, v)
		return nil
	}
	if err := appendOne(in.Embedding); err != nil {
		return nil, err
	}
	for _, v := range in.Embeddings {
		if err := appendOne(v); err != nil {
			return nil, err
		}
	}
	if err := appendOne(in.Vector); err != nil {
		return nil, err
	}
	for _, v := range in.Vectors {
		if err := appendOne(v); err != nil {
			return nil, err
		}
	}
	for _, group := range in.VectorSets {
		for _, v := range group {
			if err := appendOne(v); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// embedTextForModel 按嵌入模型风格拼装文本任务指令：
// EmbeddingGemma 2 的官方检索指令只加在文本侧，查询与文档使用非对称前缀；
// 未提供 purpose 时用对称相似度任务前缀。旧版统一工具模型保持原文。
func embedTextForModel(style, purpose, text string) string {
	if strings.ToLower(strings.TrimSpace(style)) != "gemma" {
		return text
	}
	switch strings.ToLower(strings.TrimSpace(purpose)) {
	case "query":
		return "task: search result | query: " + text
	case "document", "doc":
		return "title: none | text: " + text
	default:
		return "task: sentence similarity | query: " + text
	}
}

func reverseMemoryRef(raw string) string {
	ref := strings.TrimSpace(raw)
	ref = strings.ReplaceAll(ref, "\n", " ")
	runes := []rune(ref)
	if len(runes) > 90 {
		runes = runes[:90]
	}
	return string(runes)
}

// buildReverseUserPrompt 与 PR10 build_reverse_prompt 的 user 文本逐字一致；
// 聊天模板（add_generation_prompt / enable_thinking=false）由 core 的 ht_chat 统一应用。
func buildReverseUserPrompt(concepts []string, memoryRef, modality string) string {
	kw := strings.Join(concepts, "、")
	ref := reverseMemoryRef(memoryRef)
	switch modality {
	case "image":
		return "语义关键词：" + kw + "。\n相近语义参考：" + ref + "\n" +
			"请写一句自然通顺的中文画面印象（不超过60字）：概括关键词与参考共同指向的主体、场景和氛围；" +
			"若参考出现具体人物数量或引号文字而关键词未支持，不要照抄数量或文字；不要编造新细节。"
	case "text":
		return "语义关键词：" + kw + "。\n相近语义参考：" + ref + "\n" +
			"请写一句自然通顺的中文文本印象（不超过60字）：概括关键词与参考共同指向的人物、场景或话题；" +
			"“琉璃”“月华”等可能是人名，不要按字面物品理解；不要编造新细节。"
	default:
		return "语义关键词：" + kw + "。\n相近语义参考：" + ref + "\n" +
			"请写一句自然通顺的中文语义印象（不超过60字）：概括关键词与参考共同指向的主体、场景或话题，" +
			"不要照抄参考中未被关键词支持的具体数量或引文，不要编造新细节。"
	}
}

// composeReverseImpression 无生成主干时（工具槽由嵌入模型承接）的确定性印象：
// 取概念头高分关键词并附同模态 top1 记忆参考，整句不超过 60 字。
func composeReverseImpression(concepts []string, memoryRef, modality string) string {
	label := "语义印象"
	switch modality {
	case "image":
		label = "画面印象"
	case "text":
		label = "文本印象"
	}
	clean := make([]string, 0, 4)
	for _, c := range concepts {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		clean = append(clean, c)
		if len(clean) == 4 {
			break
		}
	}
	kw := strings.Join(clean, "、")
	if kw == "" {
		kw = "未提取到明确概念"
	}
	prefix := label + "：" + kw
	ref := strings.NewReplacer("\n", " ", "\r", " ").Replace(strings.TrimSpace(memoryRef))
	if ref != "" {
		const tailMarker = "；相近记忆："
		remain := 60 - len([]rune(prefix)) - len([]rune(tailMarker))
		if remain >= 8 {
			refRunes := []rune(ref)
			if len(refRunes) > remain {
				refRunes = refRunes[:remain]
			}
			return prefix + tailMarker + string(refRunes)
		}
	}
	runes := []rune(prefix)
	if len(runes) > 60 {
		runes = runes[:60]
	}
	return string(runes)
}

// handleReverse PR11 能力 2：每个输入向量独立执行概念头 + 同模态记忆检索 + core 语言化，
// 输出与输入向量一一对应的自然语言“印象”列表，不做多向量均值融合。
func (s *Service) handleReverse(ctx context.Context, req InvokeRequest, plan RoutePlan) (any, error) {
	var params ReverseParams
	if err := decodeParams(req.Params, &params); err != nil {
		return nil, err
	}
	modality := strings.ToLower(strings.TrimSpace(params.Modality))
	if modality == "" {
		modality = "auto"
	}
	if modality != "auto" && modality != "text" && modality != "image" {
		return nil, InvalidRequest("reverse.params", "params.modality 只能是 auto/text/image，实际: %q", params.Modality)
	}
	vectors, err := collectReverseVectors(req.Input)
	if err != nil {
		return nil, err
	}
	if len(vectors) == 0 {
		return nil, InvalidRequest("reverse", "reverse 需要至少一个嵌入向量（embedding/embeddings/vector/vectors/vector_sets）")
	}
	dim := len(vectors[0])
	if dim <= 0 {
		return nil, InvalidRequest("reverse", "嵌入向量不能为空")
	}
	for i, v := range vectors {
		if len(v) != dim {
			return nil, InvalidRequest("reverse", "第 %d 个向量维度 %d 与首个向量维度 %d 不一致", i, len(v), dim)
		}
	}
	concepts, err := s.backend.ReverseConcepts(ctx, plan.Model, ReverseConceptRequest{Vectors: vectors, Modality: modality})
	if err != nil {
		return nil, NewProtocolError(ErrorCodeReverseFailed, "reverse.concepts", ErrReverseFailed, err, nil, "反向概念推理失败: %v", err)
	}
	if len(concepts.Results) != len(vectors) {
		return nil, NewProtocolError(ErrorCodeReverseFailed, "reverse.concepts", ErrReverseFailed,
			errors.New("反向概念结果数量与输入向量数量不一致"), nil,
			"反向概念返回 %d 条，与输入向量数 %d 不一致", len(concepts.Results), len(vectors))
	}
	maxTokens := params.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 64
	}
	if maxTokens > 256 {
		maxTokens = 256
	}
	temperature := 0.0
	if params.Temperature != nil {
		temperature = *params.Temperature
	}
	results := make([]ReverseVectorResult, 0, len(vectors))
	for i := range vectors {
		item := concepts.Results[i]
		itemModality := strings.ToLower(strings.TrimSpace(item.Modality))
		if itemModality == "" {
			itemModality = modality
		}
		var impression string
		if s.cfg.DisableChat {
			impression = composeReverseImpression(item.Concepts, item.MemoryRef, itemModality)
		} else {
			user := buildReverseUserPrompt(item.Concepts, item.MemoryRef, itemModality)
			chat, err := s.backend.Chat(ctx, plan.Model, ChatRequest{
				Messages:    []Message{{Role: "user", Content: user}},
				MaxTokens:   maxTokens,
				Temperature: temperature,
				Thinking:    false,
			})
			if err != nil {
				return nil, NewProtocolError(ErrorCodeReverseFailed, "reverse.language", ErrReverseFailed, err,
					map[string]any{"index": i}, "第 %d 个向量反向印象语言化失败: %v", i, err)
			}
			impression = strings.TrimSpace(chat.Text)
		}
		if impression == "" {
			impression = "（未形成明确语义印象）"
		}
		results = append(results, ReverseVectorResult{
			Index:            i,
			Modality:         itemModality,
			Impression:       impression,
			Concepts:         item.Concepts,
			MemoryRef:        item.MemoryRef,
			MemorySimilarity: item.MemorySimilarity,
			TopConceptProb:   item.TopConceptProb,
		})
	}
	return ReverseResult{
		Modality:    modality,
		VectorCount: len(vectors),
		Dim:         dim,
		Results:     results,
	}, nil
}
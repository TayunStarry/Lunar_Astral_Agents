package priorirouting

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Service 先验路由工具的唯一服务层入口：类型解析、能力规划与统一分派。
type Service struct {
	backend Backend
	cfg     Config
}

// New 创建先验路由服务；backend 必须非空。
func New(backend Backend, cfg Config) (*Service, error) {
	if backend == nil {
		return nil, errors.New("priorirouting: backend 不能为空")
	}
	return &Service{backend: backend, cfg: cfg.normalized()}, nil
}

// EmbedResult 嵌入结果（文本与图片共用同一 1024 维向量空间）。
// 单输入时 Embedding 保留首条向量；批量/多帧输入按输入顺序输出到 Embeddings。
type EmbedResult struct {
	Modality          string                 `json:"modality"`
	Embedding         []float64              `json:"embedding,omitempty"`
	Embeddings        [][]float64            `json:"embeddings,omitempty"`
	Modalities        []string               `json:"modalities,omitempty"`
	Dim               int                    `json:"dim"`
	Normalized        bool                   `json:"normalized"`
	ImagePreprocess   *ImagePreprocessInfo   `json:"image_preprocess,omitempty"`
	ImagePreprocesses []ImagePreprocessInfo  `json:"image_preprocesses,omitempty"`
}

// TranscribeResult 语音转写结果。
type TranscribeResult struct {
	Text       string `json:"text"`
	VocalsPath string `json:"vocals_path,omitempty"`
}

// ReverseResult 嵌入向量反向理解结果：对输入向量对应内容的粗粒度全局印象。
type ReverseResult struct {
	Impression        string               `json:"impression"`
	Modality          string               `json:"modality"`
	VectorCount       int                  `json:"vector_count"`
	TotalWindows      int                  `json:"total_windows,omitempty"`
	SoftTokens        int                  `json:"soft_tokens"`
	AlignerApplied    bool                 `json:"aligner_applied"`
	ImagePreprocess   *ImagePreprocessInfo `json:"image_preprocess,omitempty"`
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
		return fail(NewProtocolError(ErrorCodeInternal, "service", nil, errors.New("priorirouting: 服务未初始化"), nil, "先验路由服务未初始化"))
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
	case CapAbstract:
		result, err = s.handleAbstract(ctx, req, plan)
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

func boolOr(v *bool, def bool) bool {
	if v == nil {
		return def
	}
	return *v
}

// prepareImage 走引擎层 Backend.PrepareImage 做图片尺寸预处理（>768 自动缩放）。
func (s *Service) prepareImage(ctx context.Context, plan RoutePlan, imageBase64, imageMime string) (PreparedImage, error) {
	prepared, err := s.backend.PrepareImage(ctx, plan.Model, ImagePrepareRequest{
		ImageBase64: imageBase64,
		ImageMime:   imageMime,
		MaxEdge:     PreprocessImageMaxEdge,
	})
	if err != nil {
		return PreparedImage{}, NewProtocolError(ErrorCodeImagePreprocess, "embed.image.preprocess", ErrImagePreprocess, err,
			nil, "图片预处理失败: %v", err)
	}
	if strings.TrimSpace(prepared.ImageBase64) == "" {
		return PreparedImage{}, NewProtocolError(ErrorCodeImagePreprocess, "embed.image.preprocess", ErrImagePreprocess,
			errors.New("图片预处理返回空数据"), nil, "图片预处理返回空数据")
	}
	if strings.TrimSpace(prepared.ImageMime) == "" {
		prepared.ImageMime = strings.TrimSpace(imageMime)
		if prepared.ImageMime == "" {
			prepared.ImageMime = "image/png"
		}
	}
	if prepared.Info.MaxEdge == 0 {
		prepared.Info.MaxEdge = PreprocessImageMaxEdge
	}
	return prepared, nil
}

// handleEmbed 统一 embed 能力：支持单条/多条文本、单张/多帧图片。
// input.embedding(s) 字段在 embed 能力中被自动忽略（只处理文本/图片输入）。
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
	texts := make([]string, 0, 1)
	if len(req.Input.Texts) > 0 {
		for _, t := range req.Input.Texts {
			if strings.TrimSpace(t) != "" {
				texts = append(texts, strings.TrimSpace(t))
			}
		}
	} else if strings.TrimSpace(req.Input.Text) != "" {
		texts = append(texts, strings.TrimSpace(req.Input.Text))
	}
	images := make([]string, 0, 1)
	if len(req.Input.Images) > 0 {
		for _, im := range req.Input.Images {
			if strings.TrimSpace(im) != "" {
				images = append(images, strings.TrimSpace(im))
			}
		}
	} else if strings.TrimSpace(req.Input.ImageBase64) != "" {
		images = append(images, strings.TrimSpace(req.Input.ImageBase64))
	}
	hasText, hasImage := len(texts) > 0, len(images) > 0
	if hasText && hasImage {
		return nil, NewProtocolError(ErrorCodeModalityAmbiguous, "embed", ErrModalityAmbiguous, nil,
			map[string]any{"hint": "一次 embed 调用只接受文本输入或图片输入其中一种；向量字段会被忽略"},
			"embed 输入同时包含文本与图片，无法确定模态")
	}
	if modality == "auto" {
		switch {
		case hasImage:
			modality = "image"
		case hasText:
			modality = "text"
		default:
			return nil, InvalidRequest("embed", "embed 缺少文本（text/texts）或图片（image_base64/images）输入")
		}
	}
	normalize := boolOr(params.Normalize, true)
	out := EmbedResult{Normalized: normalize}
	if modality == "text" {
		if !hasText {
			return nil, InvalidRequest("embed.text", "embed 文本模态缺少 input.text 或 input.texts")
		}
		for _, text := range texts {
			vec, err := s.backend.EmbedText(ctx, plan.Model, text, normalize)
			if err != nil {
				return nil, NewProtocolError(ErrorCodeEmbedFailed, "embed.text", ErrEmbedFailed, err, nil, "文本嵌入失败: %v", err)
			}
			if len(vec) == 0 {
				return nil, NewProtocolError(ErrorCodeEmbedFailed, "embed.text", ErrEmbedFailed, errors.New("返回空向量"), nil, "文本嵌入返回空向量")
			}
			out.Embeddings = append(out.Embeddings, vec)
			out.Modalities = append(out.Modalities, "text")
		}
		out.Modality = "text"
		out.Dim = len(out.Embeddings[0])
		out.Embedding = out.Embeddings[0]
		return out, nil
	}
	if !hasImage {
		return nil, InvalidRequest("embed.image", "embed 图片模态缺少 input.image_base64 或 input.images")
	}
	prompt := strings.TrimSpace(params.Prompt)
	if prompt == "" {
		prompt = "描述这张图片"
	}
	for idx, imageB64 := range images {
		prepared, err := s.prepareImage(ctx, plan, imageB64, req.Input.ImageMime)
		if err != nil {
			if len(images) > 1 {
				return nil, NewProtocolError(ErrorCodeImagePreprocess, "embed.image.preprocess", ErrImagePreprocess, err,
					map[string]any{"index": idx}, "第 %d 帧图片预处理失败: %v", idx, err)
			}
			return nil, err
		}
		vec, err := s.backend.EmbedVision(ctx, plan.Model, VisionEmbedRequest{
			ImageBase64: prepared.ImageBase64,
			ImageMime:   prepared.ImageMime,
			Prompt:      prompt,
			Normalize:   normalize,
			Preprocess:  &prepared.Info,
		})
		if err != nil {
			detail := map[string]any{"index": idx, "vector_count": idx}
			if len(images) > 1 {
				detail["partial_dim"] = out.Dim
			}
			return nil, NewProtocolError(ErrorCodeEmbedFailed, "embed.image", ErrEmbedFailed, err, detail,
				"第 %d 帧图片嵌入失败: %v", idx, err)
		}
		if len(vec) == 0 {
			return nil, NewProtocolError(ErrorCodeEmbedFailed, "embed.image", ErrEmbedFailed, errors.New("返回空向量"), nil, "图片嵌入返回空向量")
		}
		info := prepared.Info
		out.ImagePreprocesses = append(out.ImagePreprocesses, info)
		if out.ImagePreprocess == nil {
			infoCopy := info
			out.ImagePreprocess = &infoCopy
		}
		out.Embeddings = append(out.Embeddings, vec)
		out.Modalities = append(out.Modalities, "image")
	}
	out.Modality = "image"
	out.Dim = len(out.Embeddings[0])
	out.Embedding = out.Embeddings[0]
	return out, nil
}

// handleASR 统一 asr 能力：可选前置 spleeter 提取人声，但转写请求本身不携带 n-gram。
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
		sep, err := s.backend.Separate(ctx, plan.Model, SeparateRequest{WAVPath: wavPath, Stems: "vocals"})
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

func buildTextMessages(system, user string) []Message {
	messages := make([]Message, 0, 2)
	if strings.TrimSpace(system) != "" {
		messages = append(messages, Message{Role: "system", Content: system})
	}
	messages = append(messages, Message{Role: "user", Content: user})
	return messages
}

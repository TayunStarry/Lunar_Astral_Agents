package priorirouting

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Service 先验路由工具的服务层：规划路由并分派到 Backend。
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

// EmbedResult 嵌入结果（文本嵌入与视觉嵌入共用同一向量空间与维度）。
type EmbedResult struct {
	Embedding  []float64 `json:"embedding"`
	Dim        int       `json:"dim"`
	Normalized bool      `json:"normalized"`
}

// TranscribeResult 语音转写结果。
type TranscribeResult struct {
	Text       string `json:"text"`
	VocalsPath string `json:"vocals_path,omitempty"`
}

// ChatResult 轻量生成结果。
type ChatResult struct {
	Text              string  `json:"text"`
	EngramHits        int     `json:"engram_hits,omitempty"`
	EngramEntries     int     `json:"engram_entries,omitempty"`
	EngramGateMean    float64 `json:"engram_gate_mean,omitempty"`
	EngramTop1Changed uint64  `json:"engram_top1_changed,omitempty"`
}

// Invoke 执行一次显式参数化调用（原始 JSON 请求）。
func (s *Service) Invoke(ctx context.Context, raw []byte) (Response, error) {
	if s == nil || s.backend == nil {
		return Response{}, errors.New("priorirouting: 服务未初始化")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var req InvokeRequest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return Response{}, fmt.Errorf("%w: %v", ErrInvalidRequest, err)
	}
	plan, err := s.Plan(req)
	if err != nil {
		return Response{}, err
	}
	start := time.Now()
	var result any
	switch req.Task {
	case CapTextEmbed:
		result, err = s.handleTextEmbed(ctx, req, plan)
	case CapVisionEmbed:
		result, err = s.handleVisionEmbed(ctx, req, plan)
	case CapASRTranscribe:
		result, err = s.handleTranscribe(ctx, req, plan)
	case CapVisionChat:
		result, err = s.handleVisionChat(ctx, req, plan)
	case CapEngramChat, CapWatchImpression, CapWatchSelect, CapWatchKeywords:
		result, err = s.handleEngramChat(ctx, req, plan)
	case CapVocalSeparate:
		result, err = s.handleVocalSeparate(ctx, req, plan)
	case CapSearchRoute:
		result, err = s.handleSearchRoute(ctx, req, plan)
	case CapSearchDigest:
		result, err = s.handleSearchDigest(ctx, req, plan)
	default:
		err = fmt.Errorf("%w: %q", ErrUnsupportedTask, req.Task)
	}
	if err != nil {
		return Response{}, err
	}
	return Response{
		Task:      req.Task,
		Route:     plan,
		Result:    result,
		ElapsedMS: time.Since(start).Milliseconds(),
	}, nil
}

// InvokeJSON 与 Invoke 相同，但返回 JSON 编码后的响应（便于 HTTP / 原生桥接）。
func (s *Service) InvokeJSON(ctx context.Context, raw []byte) (string, error) {
	resp, err := s.Invoke(ctx, raw)
	if err != nil {
		return "", err
	}
	out, err := json.Marshal(resp)
	if err != nil {
		return "", err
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
		return fmt.Errorf("%w: params 解析失败: %v", ErrInvalidRequest, err)
	}
	return nil
}

func boolOr(v *bool, def bool) bool {
	if v == nil {
		return def
	}
	return *v
}

func floatOr(v *float64, def float64) float64 {
	if v == nil {
		return def
	}
	return *v
}

func (s *Service) handleTextEmbed(ctx context.Context, req InvokeRequest, plan RoutePlan) (any, error) {
	text := strings.TrimSpace(req.Input.Text)
	if text == "" {
		return nil, fmt.Errorf("%w: text_embed 缺少 input.text", ErrInvalidRequest)
	}
	var params TextEmbedParams
	if err := decodeParams(req.Params, &params); err != nil {
		return nil, err
	}
	normalize := boolOr(params.Normalize, true)
	vec, err := s.backend.EmbedText(ctx, plan.Model, text, normalize)
	if err != nil {
		return nil, fmt.Errorf("文本嵌入失败: %w", err)
	}
	if len(vec) == 0 {
		return nil, errors.New("文本嵌入返回空向量")
	}
	return EmbedResult{Embedding: vec, Dim: len(vec), Normalized: normalize}, nil
}

func (s *Service) handleVisionEmbed(ctx context.Context, req InvokeRequest, plan RoutePlan) (any, error) {
	if strings.TrimSpace(req.Input.ImageBase64) == "" {
		return nil, fmt.Errorf("%w: vision_embed 缺少 input.image_base64", ErrInvalidRequest)
	}
	var params VisionEmbedParams
	if err := decodeParams(req.Params, &params); err != nil {
		return nil, err
	}
	prompt := strings.TrimSpace(params.Prompt)
	if prompt == "" {
		prompt = "描述这张图片"
	}
	normalize := boolOr(params.Normalize, true)
	vec, err := s.backend.EmbedVision(ctx, plan.Model, VisionEmbedRequest{
		ImageBase64: req.Input.ImageBase64,
		ImageMime:   req.Input.ImageMime,
		Prompt:      prompt,
		Normalize:   normalize,
	})
	if err != nil {
		return nil, fmt.Errorf("视觉嵌入失败: %w", err)
	}
	if len(vec) == 0 {
		return nil, errors.New("视觉嵌入返回空向量")
	}
	return EmbedResult{Embedding: vec, Dim: len(vec), Normalized: normalize}, nil
}

func (s *Service) handleTranscribe(ctx context.Context, req InvokeRequest, plan RoutePlan) (any, error) {
	var params TranscribeParams
	if err := decodeParams(req.Params, &params); err != nil {
		return nil, err
	}
	audioB64 := strings.TrimSpace(req.Input.AudioBase64)
	wavPath := strings.TrimSpace(req.Input.WAVPath)
	if audioB64 == "" && wavPath == "" {
		return nil, fmt.Errorf("%w: asr_transcribe 需要 input.audio_base64 或 input.wav_path", ErrInvalidRequest)
	}
	format := strings.TrimSpace(req.Input.AudioFormat)
	if format == "" {
		format = "wav"
	}
	vocalsPath := ""
	if params.VocalsOnly {
		if wavPath == "" {
			return nil, fmt.Errorf("%w: vocals_only 需要 input.wav_path", ErrInvalidRequest)
		}
		sep, err := s.backend.Separate(ctx, plan.Model, SeparateRequest{
			WAVPath: wavPath,
			Stems:   "vocals",
		})
		if err != nil {
			return nil, fmt.Errorf("前置人声提取失败: %w", err)
		}
		vocalsPath = sep.VocalsPath
		if vocalsPath == "" {
			return nil, errors.New("人声提取未返回 vocals_path")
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
		Engram:      plan.Engram,
	})
	if err != nil {
		return nil, fmt.Errorf("语音转写失败: %w", err)
	}
	return TranscribeResult{Text: text, VocalsPath: vocalsPath}, nil
}

func defaultVisionPrompt(prompt string) string {
	if p := strings.TrimSpace(prompt); p != "" {
		return p
	}
	return "用简洁的中文描述这张图片的内容。"
}

func (s *Service) handleVisionChat(ctx context.Context, req InvokeRequest, plan RoutePlan) (any, error) {
	var params VisionChatParams
	if err := decodeParams(req.Params, &params); err != nil {
		return nil, err
	}
	messages := make([]Message, 0, 3)
	if strings.TrimSpace(params.System) != "" {
		messages = append(messages, Message{Role: "system", Content: params.System})
	}
	if len(req.Input.Messages) > 0 {
		messages = append(messages, req.Input.Messages...)
	} else {
		if strings.TrimSpace(req.Input.ImageBase64) == "" {
			return nil, fmt.Errorf("%w: vision_chat 缺少 input.image_base64", ErrInvalidRequest)
		}
		messages = append(messages, Message{
			Role:        "user",
			Content:     defaultVisionPrompt(req.Input.Prompt),
			ImageBase64: req.Input.ImageBase64,
			ImageMime:   req.Input.ImageMime,
			AudioBase64: req.Input.AudioBase64,
			AudioFormat: req.Input.AudioFormat,
		})
	}
	hasImage := false
	for _, m := range messages {
		if strings.TrimSpace(m.ImageBase64) != "" {
			hasImage = true
			break
		}
	}
	if !hasImage {
		return nil, fmt.Errorf("%w: vision_chat 消息中缺少图片", ErrInvalidRequest)
	}
	maxTokens := req.Options.MaxTokens
	if params.MaxTokens > 0 {
		maxTokens = params.MaxTokens
	}
	if maxTokens <= 0 {
		maxTokens = 128
	}
	temperature := 0.0
	if params.Temperature != nil {
		temperature = *params.Temperature
	} else if req.Options.Temperature != nil {
		temperature = *req.Options.Temperature
	}
	out, err := s.backend.Chat(ctx, plan.Model, ChatRequest{
		Messages:    messages,
		LoRA:        plan.LoRA,
		Engram:      plan.Engram,
		MaxTokens:   maxTokens,
		Temperature: temperature,
		Thinking:    false,
	})
	if err != nil {
		return nil, fmt.Errorf("图片指令失败: %w", err)
	}
	return ChatResult{Text: out.Text}, nil
}

func buildTextMessages(system, user string) []Message {
	messages := make([]Message, 0, 2)
	if strings.TrimSpace(system) != "" {
		messages = append(messages, Message{Role: "system", Content: system})
	}
	messages = append(messages, Message{Role: "user", Content: user})
	return messages
}

func (s *Service) handleEngramChat(ctx context.Context, req InvokeRequest, plan RoutePlan) (any, error) {
	var params EngramChatParams
	if err := decodeParams(req.Params, &params); err != nil {
		return nil, err
	}
	messages := req.Input.Messages
	if len(messages) == 0 {
		text := strings.TrimSpace(req.Input.Text)
		if text == "" {
			return nil, fmt.Errorf("%w: engram_chat 缺少 input.text 或 input.messages", ErrInvalidRequest)
		}
		messages = buildTextMessages(params.System, text)
	}
	maxTokens := req.Options.MaxTokens
	if params.MaxTokens > 0 {
		maxTokens = params.MaxTokens
	}
	if maxTokens <= 0 {
		maxTokens = 256
	}
	temperature := 0.0
	if params.Temperature != nil {
		temperature = *params.Temperature
	} else if req.Options.Temperature != nil {
		temperature = *req.Options.Temperature
	}
	out, err := s.backend.Chat(ctx, plan.Model, ChatRequest{
		Messages:    messages,
		LoRA:        plan.LoRA,
		Engram:      plan.Engram,
		MaxTokens:   maxTokens,
		Temperature: temperature,
		Thinking:    false,
	})
	if err != nil {
		return nil, fmt.Errorf("Engram 生成失败: %w", err)
	}
	return ChatResult{
		Text:              out.Text,
		EngramHits:        out.EngramHits,
		EngramEntries:     out.EngramEntries,
		EngramGateMean:    out.EngramGateMean,
		EngramTop1Changed: out.EngramTop1Changed,
	}, nil
}

func (s *Service) handleVocalSeparate(ctx context.Context, req InvokeRequest, plan RoutePlan) (any, error) {
	var params VocalSeparateParams
	if err := decodeParams(req.Params, &params); err != nil {
		return nil, err
	}
	wavPath := strings.TrimSpace(req.Input.WAVPath)
	if wavPath == "" {
		return nil, fmt.Errorf("%w: vocal_separate 缺少 input.wav_path", ErrInvalidRequest)
	}
	stems := strings.TrimSpace(params.Stems)
	if stems == "" {
		stems = "vocals"
	}
	if stems != "vocals" {
		return nil, fmt.Errorf("%w: 未知 stems %q（仅支持 vocals）", ErrInvalidRequest, stems)
	}
	res, err := s.backend.Separate(ctx, plan.Model, SeparateRequest{
		WAVPath:   wavPath,
		OutputDir: params.OutputDir,
		Stems:     stems,
	})
	if err != nil {
		return nil, fmt.Errorf("人声提取失败: %w", err)
	}
	res.Stems = stems
	return res, nil
}

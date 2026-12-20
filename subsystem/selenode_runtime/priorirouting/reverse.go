package priorirouting

import (
	"context"
	"errors"
	"strings"
)

// reverse.go PR08v2 嵌入向量反向理解（type="reverse"）统一入口实现。
//
// 输入可以是三种等价来源之一：
//   1. input.embedding / input.embeddings：已算好的向量（文本窗口或图片原始视觉向量）；
//   2. input.image_base64：引擎先做 768 边长预处理并走 vision 嵌入，再交给 adapter.reverse；
//   3. input.text：按语义符号分窗后逐窗嵌入，再交给 adapter.reverse。
//
// 所有模式最终都调用同一个 backend.Chat 入口：C++ 层用 adapter.reverse 投影器把向量
// 转成 soft token 前缀注入主干，由 core + adapter.abstract 生成粗粒度全局印象。
// 本能力 Ngram 恒为 false（policy 禁止显式开启），后端层也会在 reverse 路径强制关闭。

const (
	// 与训练侧 train_impression_v3.py 完全一致的提示词（训练模板只有 user 消息，无 system）。
	impressionPrompt = "以下是某个内容在语义空间中的嵌入向量。请只用一句简短中文说出它对应的整体语义印象（只概括主题，不需要细节、数字或分条列举）："
	// MaxReverseWindows 单次送入主干的窗口向量上限（64 窗口 = 512 soft tokens）。
	MaxReverseWindows = 64
)

func (s *Service) handleReverse(ctx context.Context, req InvokeRequest, plan RoutePlan) (any, error) {
	var params ReverseParams
	if err := decodeParams(req.Params, &params); err != nil {
		return nil, err
	}
	modality := strings.ToLower(strings.TrimSpace(params.Modality))
	if modality == "" {
		if strings.TrimSpace(req.Input.ImageBase64) != "" {
			modality = "image"
		} else {
			modality = "text"
		}
	}
	if modality != "text" && modality != "image" {
		return nil, InvalidRequest("reverse.params", "params.modality 只能是 text 或 image，实际: %q", params.Modality)
	}

	hasEmbedding := len(req.Input.Embedding) > 0 || len(req.Input.Embeddings) > 0
	hasImage := strings.TrimSpace(req.Input.ImageBase64) != ""
	hasText := strings.TrimSpace(req.Input.Text) != ""
	sources := 0
	if hasEmbedding {
		sources++
	}
	if hasImage {
		sources++
	}
	if hasText {
		sources++
	}
	if sources == 0 {
		return nil, InvalidRequest("reverse", "reverse 需要 input.text、input.image_base64、input.embedding 或 input.embeddings 之一")
	}
	if sources > 1 {
		return nil, InvalidRequest("reverse", "reverse 输入来源互斥：一次只能提供 text、image_base64 或 embedding(s) 其中一种")
	}
	if modality == "image" && hasText {
		return nil, InvalidRequest("reverse", "params.modality=image 不能与 input.text 同时使用")
	}
	if modality == "text" && hasImage {
		return nil, InvalidRequest("reverse", "input.image_base64 必须使用 params.modality=image（缺省自动判断）")
	}

	var (
		vectors      []float64
		count        int
		totalWindows int
		imgInfo      *ImagePreprocessInfo
	)
	switch {
	case hasEmbedding:
		rawVecs := req.Input.Embeddings
		if len(req.Input.Embedding) > 0 {
			if len(req.Input.Embeddings) > 0 {
				return nil, InvalidRequest("reverse", "input.embedding 与 input.embeddings 只能提供一个")
			}
			rawVecs = [][]float64{req.Input.Embedding}
		}
		dim := 0
		for i, vec := range rawVecs {
			if len(vec) == 0 {
				return nil, InvalidRequest("reverse.embeddings", "第 %d 个嵌入向量为空", i+1)
			}
			if dim == 0 {
				dim = len(vec)
			} else if len(vec) != dim {
				return nil, InvalidRequest("reverse.embeddings", "第 %d 个嵌入向量维度 %d 与首个向量 %d 不一致", i+1, len(vec), dim)
			}
		}
		count = len(rawVecs)
		if count > MaxReverseWindows {
			return nil, InvalidRequest("reverse.embeddings", "嵌入向量数量 %d 超过上限 %d", count, MaxReverseWindows)
		}
		vectors = make([]float64, 0, count*dim)
		for _, vec := range rawVecs {
			vectors = append(vectors, vec...)
		}
	case hasImage:
		if modality != "image" {
			return nil, InvalidRequest("reverse", "图片输入必须使用 params.modality=image（缺省自动判断）")
		}
		prepared, err := s.prepareImage(ctx, plan, req.Input.ImageBase64, req.Input.ImageMime)
		if err != nil {
			return nil, err
		}
		vec, err := s.backend.EmbedVision(ctx, plan.Model, VisionEmbedRequest{
			ImageBase64: prepared.ImageBase64,
			ImageMime:   prepared.ImageMime,
			Prompt:      "描述这张图片",
			Normalize:   true,
			Preprocess:  &prepared.Info,
		})
		if err != nil {
			return nil, NewProtocolError(ErrorCodeReverseFailed, "reverse.image.embed", ErrReverseFailed, err, nil, "图片嵌入失败: %v", err)
		}
		if len(vec) == 0 {
			return nil, NewProtocolError(ErrorCodeReverseFailed, "reverse.image.embed", ErrReverseFailed,
				errors.New("返回空向量"), nil, "图片嵌入为空")
		}
		vectors, count = vec, 1
		info := prepared.Info
		imgInfo = &info
	default: // hasText
		cleaned := CleanSourceText(req.Input.Text)
		windows := SplitTextWindows(cleaned)
		if len(windows) == 0 {
			return nil, InvalidRequest("reverse", "input.text 分窗后没有可用文本窗口")
		}
		totalWindows = len(windows)
		used := windows
		if len(used) > MaxReverseWindows {
			// 长文按等距抽窗覆盖全文，并在响应中同时给出 total_windows 与 vector_count。
			used = make([]string, 0, MaxReverseWindows)
			for i := 0; i < MaxReverseWindows; i++ {
				idx := int((int64(i) * int64(len(windows)-1)) / int64(MaxReverseWindows-1))
				used = append(used, windows[idx])
			}
		}
		dim := 0
		vecs := make([][]float64, len(used))
		for i, w := range used {
			vec, err := s.backend.EmbedText(ctx, plan.Model, w, true)
			if err != nil {
				return nil, NewProtocolError(ErrorCodeReverseFailed, "reverse.embed_window", ErrReverseFailed, err,
					map[string]any{"window": i + 1}, "文本窗口 %d 嵌入失败: %v", i+1, err)
			}
			if len(vec) == 0 {
				return nil, NewProtocolError(ErrorCodeReverseFailed, "reverse.embed_window", ErrReverseFailed,
					errors.New("返回空向量"), map[string]any{"window": i + 1}, "文本窗口 %d 嵌入为空", i+1)
			}
			if dim == 0 {
				dim = len(vec)
			} else if len(vec) != dim {
				return nil, NewProtocolError(ErrorCodeReverseFailed, "reverse.embed_window", ErrReverseFailed,
					errors.New("窗口向量维度不一致"), map[string]any{"window": i + 1}, "文本窗口 %d 嵌入维度不一致", i+1)
			}
			vecs[i] = vec
		}
		count = len(vecs)
		vectors = make([]float64, 0, count*dim)
		for _, vec := range vecs {
			vectors = append(vectors, vec...)
		}
	}

	maxTokens := req.Options.MaxTokens
	if params.MaxTokens > 0 {
		maxTokens = params.MaxTokens
	}
	if maxTokens <= 0 {
		maxTokens = 64
	}
	temperature := 0.0
	if params.Temperature != nil {
		temperature = *params.Temperature
	} else if req.Options.Temperature != nil {
		temperature = *req.Options.Temperature
	}
	if temperature < 0 {
		return nil, InvalidRequest("reverse.params", "temperature 不能为负数")
	}
	out, err := s.backend.Chat(ctx, plan.Model, ChatRequest{
		Messages:    buildTextMessages("", impressionPrompt), // 与训练侧 chat_ids(tok, None, IMPRESSION_PROMPT) 严格一致（无 system）
		LoRA:        plan.LoRA,
		Ngram:       false, // reverse 恒不启用 n-gram；plan 中也为 false
		MaxTokens:   maxTokens,
		Temperature: temperature,
		Thinking:    false,
		Reverse: &ReversePrefix{
			Vectors:  vectors,
			Count:    count,
			Modality: modality,
		},
	})
	if err != nil {
		return nil, NewProtocolError(ErrorCodeReverseFailed, "reverse", ErrReverseFailed, err, nil, "嵌入向量反向理解失败: %v", err)
	}
	if !out.ReverseUsed {
		return nil, NewProtocolError(ErrorCodeReverseFailed, "reverse", ErrReverseFailed,
			errors.New("后端未执行 reverse 前缀注入"), nil, "嵌入向量反向理解失败：后端未装载 adapter.reverse 投影器")
	}
	impression := strings.TrimSpace(out.Text)
	if impression == "" {
		return nil, NewProtocolError(ErrorCodeReverseFailed, "reverse", ErrReverseFailed,
			errors.New("生成结果为空"), nil, "嵌入向量反向理解返回空印象")
	}
	return ReverseResult{
		Impression:      impression,
		Modality:        modality,
		VectorCount:     count,
		TotalWindows:    totalWindows,
		SoftTokens:      out.ReverseSoftTokens,
		AlignerApplied:  modality == "image",
		NgramUsed:       false,
		NgramBlocked:    out.ReverseNgramBlocked,
		ImagePreprocess: imgInfo,
	}, nil
}
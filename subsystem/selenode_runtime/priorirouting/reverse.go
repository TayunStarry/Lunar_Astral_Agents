package priorirouting

import (
	"context"
	"errors"
	"math"
	"strings"
)

// reverse.go PR09（Lunar-UniTool）嵌入向量反向理解（type="reverse"）统一入口实现。
//
// 输入可以是三种等价来源之一：
//   1. input.embedding / input.embeddings：已算好的已对齐向量（文本向量或图片经 embed 对齐后的向量）；
//   2. input.image_base64：引擎先做 768 边长预处理并走 vision 嵌入与对齐器，再交给 adapter.reverse；
//   3. input.text：按语义符号分窗后逐窗嵌入，再交给 adapter.reverse。
//
// 所有模式最终都调用同一个 backend.Chat 入口：C++ 层用 adapter.reverse 投影器把向量
// 转成 soft token 前缀注入主干，由 core + adapter.abstract 生成粗粒度全局印象。
// 送入后端的向量一律已对齐到文本语义空间，reverse 前缀统一按 text 模式投影。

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
		backendCount int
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
		// 向量集合语义融合：逐向量 L2 归一化后取均值质心，再整体归一化，作为单个融合窗口送入投影器。
		// 不直接把多枚独立向量拆成多个 soft-token 窗口，避免无关向量在语言模型内互相干扰导致印象漂移。
		fusion := make([]float64, dim)
		for _, vec := range rawVecs {
			var norm2 float64
			for _, x := range vec {
				norm2 += x * x
			}
			inv := 1.0
			if norm2 > 0 {
				inv = 1.0 / math.Sqrt(norm2)
			}
			for j, x := range vec {
				fusion[j] += x * inv
			}
		}
		var fusionNorm2 float64
		for _, x := range fusion {
			fusionNorm2 += x * x
		}
		if fusionNorm2 <= 0 {
			return nil, InvalidRequest("reverse.embeddings", "嵌入向量集合归一化后为零向量")
		}
		fusionInv := 1.0 / math.Sqrt(fusionNorm2)
		for j := range fusion {
			fusion[j] *= fusionInv
		}
		vectors = fusion
		backendCount = 1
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
		backendCount = 1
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
		backendCount = count
		vectors = make([]float64, 0, count*dim)
		for _, vec := range vecs {
			vectors = append(vectors, vec...)
		}
	}
	if backendCount <= 0 {
		backendCount = count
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
	// PR09：所有 embed 输出与外部传入的向量都已是对齐后的文本语义空间表示，
	// 无论来源是图片还是文本，reverse 前缀统一按 text 模式投影，禁止二次对齐。
	out, err := s.backend.Chat(ctx, plan.Model, ChatRequest{
		Messages:    buildTextMessages("", impressionPrompt), // 与训练侧 chat_ids(tok, None, IMPRESSION_PROMPT) 严格一致（无 system）
		LoRA:        plan.LoRA,
		MaxTokens:   maxTokens,
		Temperature: temperature,
		Thinking:    false,
		Reverse: &ReversePrefix{
			Vectors:  vectors,
			Count:    backendCount,
			Modality: "text",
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
		ImagePreprocess: imgInfo,
	}, nil
}
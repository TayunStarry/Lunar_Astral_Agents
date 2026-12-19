package priorirouting

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
)

// MemoryVectorizer 把新版记忆库的向量化入口接到先验路由工具：
// 文本与图片共用同一模型句柄、同一向量空间（维度等于文本主干 hidden 1024），
// 表情包等视觉内容入库时直接输出视觉嵌入，不再先由独立视觉模型转写文本、
// 再调用独立嵌入模型生成向量。
type MemoryVectorizer struct {
	Service *Service
}

// EmbedText 生成文本嵌入（float32 便于记忆库存储）。
func (m *MemoryVectorizer) EmbedText(ctx context.Context, text string) ([]float32, error) {
	if m == nil || m.Service == nil {
		return nil, fmt.Errorf("记忆库向量化未接入先验路由工具")
	}
	normalize := true
	raw, err := json.Marshal(InvokeRequest{
		Task:   CapTextEmbed,
		Input:  Input{Text: text},
		Params: mustMarshal(TextEmbedParams{Normalize: &normalize}),
	})
	if err != nil {
		return nil, err
	}
	resp, err := m.Service.Invoke(ctx, raw)
	if err != nil {
		return nil, err
	}
	emb, ok := resp.Result.(EmbedResult)
	if !ok {
		return nil, fmt.Errorf("文本嵌入返回类型异常: %T", resp.Result)
	}
	return float64To32(emb.Embedding), nil
}

// EmbedImage 生成视觉嵌入（直接对图片本体编码，不生成中间转写文本）。
func (m *MemoryVectorizer) EmbedImage(ctx context.Context, image []byte, mime string) ([]float32, error) {
	if m == nil || m.Service == nil {
		return nil, fmt.Errorf("记忆库视觉向量化未接入先验路由工具")
	}
	if len(image) == 0 {
		return nil, fmt.Errorf("图片内容为空")
	}
	normalize := true
	raw, err := json.Marshal(InvokeRequest{
		Task: CapVisionEmbed,
		Input: Input{
			ImageBase64: base64.StdEncoding.EncodeToString(image),
			ImageMime:   mime,
		},
		Params: mustMarshal(VisionEmbedParams{Normalize: &normalize}),
	})
	if err != nil {
		return nil, err
	}
	resp, err := m.Service.Invoke(ctx, raw)
	if err != nil {
		return nil, err
	}
	emb, ok := resp.Result.(EmbedResult)
	if !ok {
		return nil, fmt.Errorf("视觉嵌入返回类型异常: %T", resp.Result)
	}
	return float64To32(emb.Embedding), nil
}

func mustMarshal(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return raw
}

func float64To32(in []float64) []float32 {
	out := make([]float32, len(in))
	for i, v := range in {
		out[i] = float32(v)
	}
	return out
}

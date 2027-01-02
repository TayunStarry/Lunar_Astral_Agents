package agentbase

// prior.go PR09 能力调用薄封装。
//
// 宿主侧所有工具模型能力（asr / embed / abstract / spleeter）都通过同一份统一协议 JSON
// 交给 PriorInvoke，禁止按能力拆分独立接入点。本文件只负责构造标准请求与解析统一信封，
// 不含任何模型调用或旁路逻辑。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

// priorEnvelope PR09 统一响应信封。
type priorEnvelope struct {
	OK     bool            `json:"ok"`
	Type   string          `json:"type"`
	Error  *priorErrorInfo `json:"error,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
}

type priorErrorInfo struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// priorCall 统一调用：序列化请求 → PriorInvoke → 校验信封 → 解析 result。
func priorCall(ctx context.Context, request map[string]any, result any) error {
	if !NativePriorInvokeEnabled() {
		return fmt.Errorf("进程内先验路由工具未启用")
	}
	rawReq, err := json.Marshal(request)
	if err != nil {
		return fmt.Errorf("组装先验路由请求失败: %w", err)
	}
	rawResp, err := PriorInvoke(ctx, string(rawReq))
	if err != nil {
		return err
	}
	var env priorEnvelope
	if err := json.Unmarshal([]byte(rawResp), &env); err != nil {
		return fmt.Errorf("解析先验路由响应失败: %w", err)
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

type priorEmbedResult struct {
	Modality  string    `json:"modality"`
	Embedding []float64 `json:"embedding"`
}

// PriorEmbed 文本嵌入（统一 type=embed，默认对称相似度语义）。
func PriorEmbed(ctx context.Context, text string) ([]float64, error) {
	return PriorEmbedWithPurpose(ctx, text, "")
}

// PriorEmbedWithPurpose 带用途的文本嵌入：purpose 为 query（检索查询）或
// document（入库文档）。EmbeddingGemma 2 等带任务指令的模型据此加前缀，
// 旧版统一工具模型忽略该字段。
func PriorEmbedWithPurpose(ctx context.Context, text, purpose string) ([]float64, error) {
	params := map[string]any{"modality": "text"}
	if p := strings.TrimSpace(purpose); p != "" {
		params["purpose"] = p
	}
	request := map[string]any{
		"type":   "embed",
		"input":  map[string]any{"text": text},
		"params": params,
	}
	var result priorEmbedResult
	if err := priorCall(ctx, request, &result); err != nil {
		return nil, err
	}
	if len(result.Embedding) == 0 {
		return nil, fmt.Errorf("先验路由 embed 返回空向量")
	}
	return result.Embedding, nil
}

// PriorEmbedImage 图片嵌入（统一 type=embed，模态 image）。
func PriorEmbedImage(ctx context.Context, image []byte, mime string) ([]float32, error) {
	if len(image) == 0 {
		return nil, fmt.Errorf("图片内容为空")
	}
	if strings.TrimSpace(mime) == "" {
		mime = "image/png"
	}
	request := map[string]any{
		"type": "embed",
		"input": map[string]any{
			"image_base64": base64.StdEncoding.EncodeToString(image),
			"image_mime":   mime,
		},
		"params": map[string]any{"modality": "image"},
	}
	var result priorEmbedResult
	if err := priorCall(ctx, request, &result); err != nil {
		return nil, err
	}
	if len(result.Embedding) == 0 {
		return nil, fmt.Errorf("先验路由图片 embed 返回空向量")
	}
	out := make([]float32, len(result.Embedding))
	for i, v := range result.Embedding {
		out[i] = float32(v)
	}
	return out, nil
}

type priorTranscribeResult struct {
	Text       string `json:"text"`
	VocalsPath string `json:"vocals_path,omitempty"`
}

// PriorTranscribe 语音转写（统一 type=asr）。
func PriorTranscribe(ctx context.Context, audioBase64, format string) (string, error) {
	if strings.TrimSpace(audioBase64) == "" {
		return "", fmt.Errorf("音频内容为空")
	}
	if strings.TrimSpace(format) == "" {
		format = "wav"
	}
	request := map[string]any{
		"type": "asr",
		"input": map[string]any{
			"audio_base64": audioBase64,
			"audio_format": format,
		},
	}
	var result priorTranscribeResult
	if err := priorCall(ctx, request, &result); err != nil {
		return "", err
	}
	return result.Text, nil
}

// PriorReverseItem 单个向量的反向理解结果。
type PriorReverseItem struct {
	Index            int      `json:"index"`
	Modality         string   `json:"modality"`
	Impression       string   `json:"impression"`
	Concepts         []string `json:"concepts"`
	MemoryRef        string   `json:"memory_ref"`
	MemorySimilarity float64  `json:"memory_similarity"`
	TopConceptProb   float64  `json:"top_concept_prob"`
}

// PriorReverseResult 逐向量反向理解结果。
type PriorReverseResult struct {
	Modality    string             `json:"modality"`
	VectorCount int                `json:"vector_count"`
	Dim         int                `json:"dim"`
	Results     []PriorReverseItem `json:"results"`
}

// PriorReverse 逐向量反向理解（统一 type=reverse，文本模态）。
// 输入为记忆库中的原始向量；返回每个向量独立的概念、参考文本与置信度。
func PriorReverse(ctx context.Context, vectors [][]float32) (PriorReverseResult, error) {
	if len(vectors) == 0 {
		return PriorReverseResult{}, fmt.Errorf("反向理解缺少输入向量")
	}
	encoded := make([][]float64, len(vectors))
	for i, vec := range vectors {
		if len(vec) == 0 {
			return PriorReverseResult{}, fmt.Errorf("第 %d 个向量为空", i)
		}
		encoded[i] = make([]float64, len(vec))
		for j, v := range vec {
			encoded[i][j] = float64(v)
		}
	}
	request := map[string]any{
		"type":   "reverse",
		"input":  map[string]any{"vectors": encoded},
		"params": map[string]any{"modality": "text", "max_tokens": 64, "temperature": 0},
	}
	var result PriorReverseResult
	if err := priorCall(ctx, request, &result); err != nil {
		return PriorReverseResult{}, err
	}
	if len(result.Results) != len(vectors) {
		return PriorReverseResult{}, fmt.Errorf("反向理解返回 %d 条，与输入向量数 %d 不一致", len(result.Results), len(vectors))
	}
	return result, nil
}

type priorSeparateResult struct {
	VocalsPath string `json:"vocals_path,omitempty"`
	Stems      string `json:"stems,omitempty"`
}

// PriorSeparate 人声提取（统一 type=spleeter），返回写出的 16k 人声 WAV 路径。
func PriorSeparate(ctx context.Context, wavPath, outputDir string) (string, error) {
	if strings.TrimSpace(wavPath) == "" {
		return "", fmt.Errorf("缺少整曲音频路径")
	}
	request := map[string]any{
		"type":  "spleeter",
		"input": map[string]any{"wav_path": wavPath},
	}
	if strings.TrimSpace(outputDir) != "" {
		request["params"] = map[string]any{"output_dir": outputDir, "stems": "vocals"}
	}
	var result priorSeparateResult
	if err := priorCall(ctx, request, &result); err != nil {
		return "", err
	}
	if strings.TrimSpace(result.VocalsPath) == "" {
		return "", fmt.Errorf("先验路由 spleeter 未返回 vocals_path")
	}
	return result.VocalsPath, nil
}

package agentbase

// prior.go PR08v2 能力调用薄封装。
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

// priorEnvelope PR08v2 统一响应信封。
type priorEnvelope struct {
	OK    bool            `json:"ok"`
	Type  string          `json:"type"`
	Error *priorErrorInfo `json:"error,omitempty"`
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

// PriorEmbed 文本嵌入（统一 type=embed）。
func PriorEmbed(ctx context.Context, text string) ([]float64, error) {
	request := map[string]any{
		"type":   "embed",
		"input":  map[string]any{"text": text},
		"params": map[string]any{"modality": "text"},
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
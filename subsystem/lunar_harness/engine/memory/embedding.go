package memory

// embedding.go 嵌入服务调用：压缩后的唯一 HTTP 入口。

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
)

// embeddingRequest /v1/embeddings 请求体。
type embeddingRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

// embeddingResponse /v1/embeddings 响应体。
type embeddingResponse struct {
	Data []struct {
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// embedTexts 批量嵌入（document 语义：裸文本）。
func (d *Store) embedTexts(ctx context.Context, model string, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	embeddingURL := strings.TrimSpace(config.AgentEmbeddingURL)
	if embeddingURL == "" {
		return nil, fmt.Errorf("嵌入服务 base_url 未配置")
	}
	body, err := json.Marshal(embeddingRequest{Model: model, Input: texts})
	if err != nil {
		return nil, fmt.Errorf("序列化嵌入请求失败: %w", err)
	}
	apiURL := strings.TrimRight(embeddingURL, "/") + "/embeddings"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("创建嵌入请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	client := d.httpClient
	if client == nil {
		client = &http.Client{Timeout: 120 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求嵌入服务失败: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("读取嵌入响应失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		var errResp embeddingResponse
		if json.Unmarshal(raw, &errResp) == nil && errResp.Error != nil && errResp.Error.Message != "" {
			return nil, fmt.Errorf("嵌入服务错误 (HTTP %d): %s", resp.StatusCode, errResp.Error.Message)
		}
		return nil, fmt.Errorf("嵌入服务返回异常状态码 %d: %s", resp.StatusCode, string(raw))
	}
	var parsed embeddingResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("解析嵌入响应失败: %w", err)
	}
	if len(parsed.Data) != len(texts) {
		return nil, fmt.Errorf("嵌入响应数量不匹配: 期望 %d, 实际 %d", len(texts), len(parsed.Data))
	}
	result := make([][]float32, len(parsed.Data))
	for index, item := range parsed.Data {
		if len(item.Embedding) == 0 {
			return nil, fmt.Errorf("嵌入响应第 %d 项向量为空", index)
		}
		result[index] = item.Embedding
	}
	return result, nil
}

// embedText 嵌入单条文本。
func (d *Store) embedText(ctx context.Context, model, text string) ([]float32, error) {
	vectors, err := d.embedTexts(ctx, model, []string{text})
	if err != nil {
		return nil, err
	}
	return vectors[0], nil
}

// queryInstruction Qwen3-Embedding 检索指令。
const queryInstruction = "Given a web search query, retrieve relevant passages that answer the query"

// embedQuery 嵌入查询文本（query 语义：带检索指令前缀）。
func (d *Store) embedQuery(ctx context.Context, model, text string) ([]float32, error) {
	return d.embedText(ctx, model, "Instruct: "+queryInstruction+"\nQuery:"+text)
}

// embeddingOnlyClient 记忆库之外的嵌入入口复用同一个 HTTP 客户端。
var embeddingOnlyClient = &http.Client{Timeout: 120 * time.Second}

// EmbedDocuments 用当前嵌入模型嵌入一组文档文本（document 语义）。
func EmbedDocuments(ctx context.Context, texts []string) ([][]float32, error) {
	db := &Store{initialized: true, httpClient: embeddingOnlyClient}
	return db.embedTexts(ctx, currentEmbeddingModel(), texts)
}

// EmbedQuery 用当前嵌入模型嵌入查询文本（query 语义）。
func EmbedQuery(ctx context.Context, text string) ([]float32, error) {
	db := &Store{initialized: true, httpClient: embeddingOnlyClient}
	return db.embedQuery(ctx, currentEmbeddingModel(), text)
}

// nowUnix 当前 Unix 秒。
func nowUnix() int64 { return time.Now().Unix() }

// newRecordID 生成记录 UUID v4。
func newRecordID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("rec-%d", time.Now().UnixNano())
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	return fmt.Sprintf("%s-%s-%s-%s-%s",
		hex.EncodeToString(buf[0:4]),
		hex.EncodeToString(buf[4:6]),
		hex.EncodeToString(buf[6:8]),
		hex.EncodeToString(buf[8:10]),
		hex.EncodeToString(buf[10:16]))
}

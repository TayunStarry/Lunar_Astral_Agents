// Package embedding 提供文本向量化（Embedding）基础设施。
// 这是纯 LLM 基础设施，不属于任何具体记忆系统，供记忆塔、备忘录等共享。
package embedding

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
)

// Provider 向量提供方接口。
type Provider interface {
	Embed(text string) ([]float32, error)
	EmbedBatch(texts []string) ([][]float32, error)
	HealthCheck(ctx context.Context) error
	Dim() int
	Name() string
}

// Config 向量嵌入器配置。
type Config struct {
	Primary ProviderConfig
}

// ProviderConfig 单个 provider 配置。
type ProviderConfig struct {
	Type    string
	BaseURL string
	Model   string
	APIKey  string
	Dim     int
	Timeout time.Duration
	// ProviderName 用于调用量统计的提供商名称（对应 LLM 配置里的 api_provider）。
	ProviderName string
	// StatsModel 用于调用量统计与价格匹配的模型别名；为空时回退 Model。
	StatsModel string
}

// Embedder 文本→向量嵌入器。
type Embedder struct {
	cfg      Config
	provider Provider
}

// NewEmbedder 创建嵌入器并健康检查。
func NewEmbedder(cfg Config) (*Embedder, error) {
	e := &Embedder{cfg: cfg}

	if cfg.Primary.BaseURL != "" && cfg.Primary.Model != "" {
		p, err := createProvider(cfg.Primary)
		if err != nil {
			return nil, fmt.Errorf("create primary embedding provider: %w", err)
		}
		e.provider = p
	}

	if e.provider == nil {
		return nil, fmt.Errorf("至少需要配置一个 embedding provider (openai)")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := e.provider.HealthCheck(ctx); err != nil {
		return nil, fmt.Errorf("embedding provider (%s) 不可用: %w", e.provider.Name(), err)
	}

	logger.Sugar.Infow("[向量嵌入] 使用 provider", "name", e.provider.Name(), "dim", e.provider.Dim())
	return e, nil
}

// Embed 单条文本向量化。
func (e *Embedder) Embed(text string) ([]float32, error) {
	if e.provider == nil {
		return nil, fmt.Errorf("无可用 embedding provider")
	}
	return e.provider.Embed(text)
}

// EmbedBatch 批量文本向量化。
func (e *Embedder) EmbedBatch(texts []string) ([][]float32, error) {
	if e.provider == nil {
		return nil, fmt.Errorf("无可用 embedding provider")
	}

	var allResults [][]float32
	batchSize := 32
	for i := 0; i < len(texts); i += batchSize {
		end := i + batchSize
		if end > len(texts) {
			end = len(texts)
		}
		batch := texts[i:end]

		results, err := e.provider.EmbedBatch(batch)
		if err != nil {
			return nil, fmt.Errorf("embed batch [%d:%d] 失败: %w", i, end, err)
		}
		allResults = append(allResults, results...)
	}
	return allResults, nil
}

// Dim 向量维度。
func (e *Embedder) Dim() int {
	if e.provider != nil {
		return e.provider.Dim()
	}
	return 0
}

func createProvider(cfg ProviderConfig) (Provider, error) {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}

	switch cfg.Type {
	case "openai":
		return newOpenAIProvider(cfg), nil
	default:
		return nil, fmt.Errorf("不支持的 embedding provider 类型: %s (支持 openai)", cfg.Type)
	}
}

type openaiProvider struct {
	cfg    ProviderConfig
	client *http.Client
	cb     *llm.CircuitBreaker // per-provider 熔断器
}

type openaiEmbedRequest struct {
	Model string `json:"model"`
	Input any    `json:"input"`
}

type openaiEmbedResponse struct {
	Data []struct {
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
	Usage *struct {
		PromptTokens int `json:"prompt_tokens"`
		TotalTokens  int `json:"total_tokens"`
	} `json:"usage"`
}

func newOpenAIProvider(cfg ProviderConfig) *openaiProvider {
	cbName := "embedding:" + cfg.Model
	cb := llm.NewNamedCircuitBreaker(cbName, llm.DefaultCircuitBreakerConfig())
	llm.RegisterCircuitBreaker(cbName, cb)
	return &openaiProvider{
		cfg:    cfg,
		client: llm.NewPooledClient(cfg.Timeout),
		cb:     cb,
	}
}

func (p *openaiProvider) Name() string { return "openai" }

func (p *openaiProvider) Dim() int { return p.cfg.Dim }

func (p *openaiProvider) HealthCheck(ctx context.Context) error {
	_, err := p.Embed("ping")
	return err
}

func (p *openaiProvider) Embed(text string) ([]float32, error) {
	results, err := p.EmbedBatch([]string{text})
	if err != nil {
		return nil, err
	}
	if len(results) == 0 {
		return nil, fmt.Errorf("openai embed 返回空结果")
	}
	return results[0], nil
}

func (p *openaiProvider) EmbedBatch(texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}

	if err := p.cb.Allow(); err != nil {
		return nil, err
	}

	results, err := p.doEmbedBatch(texts)
	if err != nil {
		p.cb.RecordFailure()
		p.recordStats(0, 0, false)
		return nil, err
	}
	p.cb.RecordSuccess()
	return results, nil
}

// recordStats 把一次向量化调用记入按模型统计，让 embedding 模型出现在仪表盘。
// 只有主进程（GlobalStats 已 Init）才写盘，避免独立命令覆盖统计文件。
func (p *openaiProvider) recordStats(promptTokens int, latency int64, success bool) {
	if !llm.GlobalStats.IsInitialized() {
		return
	}
	model := p.cfg.StatsModel
	if model == "" {
		model = p.cfg.Model
	}
	if model == "" {
		return
	}
	llm.GlobalStats.Record(model, p.cfg.ProviderName, "embedding", promptTokens, 0, latency, 0, success)
}

func (p *openaiProvider) doEmbedBatch(texts []string) ([][]float32, error) {
	var input any
	if len(texts) == 1 {
		input = texts[0]
	} else {
		input = texts
	}

	reqBody := openaiEmbedRequest{
		Model: p.cfg.Model,
		Input: input,
	}

	data, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}

	url := p.cfg.BaseURL
	if url[len(url)-1] == '/' {
		url += "embeddings"
	} else {
		url += "/embeddings"
	}

	req, err := http.NewRequest(http.MethodPost, url, bytes.NewBuffer(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if p.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.cfg.APIKey)
	}

	startTime := time.Now()
	resp, err := p.client.Do(req)
	latency := time.Since(startTime).Milliseconds()
	if err != nil {
		return nil, fmt.Errorf("openai embed request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("openai embed status %d: %s", resp.StatusCode, string(body))
	}

	var response openaiEmbedResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("openai embed parse: %w, body: %s", err, string(body))
	}

	results := make([][]float32, len(response.Data))
	for i, d := range response.Data {
		results[i] = d.Embedding
	}

	promptTokens := 0
	if response.Usage != nil {
		promptTokens = response.Usage.PromptTokens
		if promptTokens <= 0 {
			promptTokens = response.Usage.TotalTokens
		}
	}
	p.recordStats(promptTokens, latency, true)

	return results, nil
}

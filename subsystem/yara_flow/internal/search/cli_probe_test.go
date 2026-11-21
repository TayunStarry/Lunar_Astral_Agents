package websearch

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// ── 通用搜索探针 ──
// 用途：命令行直接调用本模块（多引擎召回→RRF→相关门→抓正文→总结），无需改代码。
//
// 用法（二选一）：
//
//	go test ./internal/search/ -run TestCLI -v -args -query "哥斯拉同位素"
//	$env:SEARCH_QUERY="哥斯拉同位素"; go test ./internal/search/ -run TestCLI -v
//
// 可选：注入真实 embedding（贴生产语义门）。未配置则走关键词兜底门。
//
//	$env:SEARCH_EMBED_BASEURL="https://xxx/v1/embeddings"
//	$env:SEARCH_EMBED_APIKEY="sk-xxx"
//	$env:SEARCH_EMBED_MODEL="bge-m3"        # 任一 OpenAI 兼容 embeddings 模型
//
// 可选：无 LLM 时总结会退化；若想带真实 LLM 生成有源总结，注入：
//
//	$env:SEARCH_LLM_BASEURL / SEARCH_LLM_APIKEY / SEARCH_LLM_MODEL
var (
	cliQuery   = flag.String("query", os.Getenv("SEARCH_QUERY"), "搜索词，可用 -query 或环境变量 SEARCH_QUERY")
	cliNoEmbed = flag.Bool("no-embed", false, "不注入 embedding（强制走关键词门）")
	cliBrowser = flag.Bool("browser", false, "用真实浏览器打开搜索结果页")
)

func TestCLI(t *testing.T) {
	// 手动解析 -args 之后的参数
	fs := flag.NewFlagSet("probe", flag.ContinueOnError)
	q := fs.String("query", *cliQuery, "")
	b := fs.Bool("browser", *cliBrowser, "")
	_ = fs.Parse(os.Args)
	*cliQuery = *q
	*cliBrowser = *b
	if *cliQuery == "" {
		t.Skip("需要 -query 或 SEARCH_QUERY")
	}

	q0 := *cliQuery
	debugLogFn := func(format string, args ...any) {
		fmt.Printf("[SEARCH] "+format+"\n", args...)
	}

	var llm Provider
	if llmProbe() != nil {
		llm = llmProbe()
	}
	cfg := Config{MaxResults: 10, MinScore: 0, BrowserSearch: *cliBrowser}
	s := NewWithLLM(cfg, llm, debugLogFn)
	if s == nil {
		t.Fatal("NewWithLLM 返回 nil")
	}
	defer s.Close()

	// 可选注入 embedding
	if !*cliNoEmbed && embedProbe() != nil {
		s.SetRerankProvider(embedProbe())
	}

	// 尝试浏览器渲染兜底（可选，不强求）：懒加载由模块自管理，Search 内部按需调用
	s.EnsureBrowser()

	t.Logf(">>> 开始搜索: %q", q0)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	start := time.Now()
	res, err := s.Search(ctx, q0)
	if err != nil {
		t.Fatalf("搜索出错: %v", err)
	}
	t.Logf("<<< 返回(%.1fs) %d 字节\n%s", time.Since(start).Seconds(), len(res), res)
}

// ── 轻量依赖注入（环境变量驱动，可选）──

func llmProbe() Provider {
	base := os.Getenv("SEARCH_LLM_BASEURL")
	key := os.Getenv("SEARCH_LLM_APIKEY")
	model := os.Getenv("SEARCH_LLM_MODEL")
	if base == "" || key == "" || model == "" {
		return nil
	}
	return &probeLLM{baseURL: strings.TrimRight(base, "/"), apiKey: key, model: model}
}

type probeLLM struct {
	baseURL string
	apiKey  string
	model   string
}

func (p *probeLLM) Chat(msgs []ChatMessage) (string, error) {
	var contentParts []string
	for _, m := range msgs {
		contentParts = append(contentParts, m.Role+": "+m.Content)
	}
	body, _ := json.Marshal(map[string]any{
		"model": p.model,
		"messages": []map[string]string{
			{"role": "user", "content": strings.Join(contentParts, "\n")},
		},
	})
	req, _ := http.NewRequest("POST", p.baseURL+"/chat/completions", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.apiKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var r struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return "", err
	}
	if r.Error != nil && r.Error.Message != "" {
		return "", fmt.Errorf("LLM API 错误: %s", r.Error.Message)
	}
	if len(r.Choices) > 0 {
		return r.Choices[0].Message.Content, nil
	}
	return "", fmt.Errorf("LLM 空响应")
}

func embedProbe() EmbeddingProvider {
	if os.Getenv("SEARCH_EMBED_BASEURL") == "" ||
		os.Getenv("SEARCH_EMBED_APIKEY") == "" ||
		os.Getenv("SEARCH_EMBED_MODEL") == "" {
		return nil
	}
	return &probeEmbed{
		baseURL: strings.TrimRight(os.Getenv("SEARCH_EMBED_BASEURL"), "/"),
		apiKey:  os.Getenv("SEARCH_EMBED_APIKEY"),
		model:   os.Getenv("SEARCH_EMBED_MODEL"),
	}
}

type probeEmbed struct {
	baseURL string
	apiKey  string
	model   string
}

func (p *probeEmbed) GetEmbedding(text string) ([]float64, error) {
	body, _ := json.Marshal(map[string]any{
		"model": p.model,
		"input": text,
	})
	req, _ := http.NewRequest("POST", p.baseURL, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.apiKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("embedding HTTP %d: %s", resp.StatusCode, string(b))
	}
	var r struct {
		Data []struct {
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	if r.Error != nil && r.Error.Message != "" {
		return nil, fmt.Errorf("embedding 错误: %s", r.Error.Message)
	}
	if len(r.Data) == 0 {
		return nil, fmt.Errorf("embedding 空数据")
	}
	return r.Data[0].Embedding, nil
}

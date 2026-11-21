package websearch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// 各平台的搜索引擎 API 基址；具体路径由各适配器追加。
const (
	defaultDeepSeekAPIBase = "https://api.deepseek.com/v1/tools"
	defaultKimiAPIBase     = "https://api.moonshot.cn/v1/tools"
	defaultZhipuAPIBase    = "https://open.bigmodel.cn/api/paas/v4"
)

// apiSource 各平台搜索结果归一化后的单条记录。
type apiSource struct {
	URL     string
	Title   string
	Snippet string
	Summary string
	Date    string
}

// apiBaseFor 返回平台的默认 API 基址。
func apiBaseFor(provider string) string {
	switch provider {
	case "deepseek":
		return defaultDeepSeekAPIBase
	case "kimi":
		return defaultKimiAPIBase
	case "zhipu":
		return defaultZhipuAPIBase
	default:
		return ""
	}
}

// DefaultAPIBase 返回平台的默认 API 基址，供配置层解析使用。
func DefaultAPIBase(provider string) string { return apiBaseFor(provider) }

// useAPI 判断这次检索是否走平台 API；失败后冷却期内直接抓取。
func (s *System) useAPI() bool {
	switch s.cfg.Provider {
	case "deepseek", "kimi", "zhipu":
	default:
		return false
	}
	if s.cfg.APIKey == "" || s.cfg.APIBase == "" {
		return false
	}
	return time.Now().Unix() >= s.apiFailUntil.Load()
}

// markAPIFailure 记录 API 失败并进入冷却，避免每次都先失败一遍。
func (s *System) markAPIFailure() {
	s.apiFailUntil.Store(time.Now().Add(10 * time.Minute).Unix())
}

// searchViaAPI 按平台分发搜索请求。
func (s *System) searchViaAPI(ctx context.Context, query string) (string, error) {
	var (
		sources []apiSource
		err     error
	)
	switch s.cfg.Provider {
	case "deepseek":
		sources, err = s.searchDeepSeek(ctx, query)
	case "kimi":
		sources, err = s.searchKimi(ctx, query)
	case "zhipu":
		sources, err = s.searchZhipu(ctx, query)
	default:
		return "", fmt.Errorf("未知搜索后端 %s", s.cfg.Provider)
	}
	if err != nil {
		return "", err
	}
	s.apiFailUntil.Store(0)
	if len(sources) == 0 {
		return "未找到相关信息。", nil
	}
	return formatAPISources(sources), nil
}

// searchDeepSeek 调 DeepSeek Search API。
func (s *System) searchDeepSeek(ctx context.Context, query string) ([]apiSource, error) {
	raw, err := s.postJSON(ctx, strings.TrimRight(s.cfg.APIBase, "/")+"/search", map[string]any{
		"query":        query,
		"count":        s.cfg.MaxResults,
		"need_content": false,
	})
	if err != nil {
		return nil, err
	}
	var out struct {
		Results []struct {
			URL     string  `json:"url"`
			Title   string  `json:"title"`
			Snippet string  `json:"snippet"`
			Summary string  `json:"summary"`
			Date    *string `json:"date"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("DeepSeek 搜索响应解析失败: %w", err)
	}
	list := make([]apiSource, 0, len(out.Results))
	for _, r := range out.Results {
		src := apiSource{URL: r.URL, Title: r.Title, Snippet: r.Snippet, Summary: r.Summary}
		if r.Date != nil {
			src.Date = *r.Date
		}
		list = append(list, src)
	}
	return list, nil
}

// searchKimi 调 Kimi（Moonshot）Search API。
func (s *System) searchKimi(ctx context.Context, query string) ([]apiSource, error) {
	raw, err := s.postJSON(ctx, strings.TrimRight(s.cfg.APIBase, "/")+"/search", map[string]any{
		"text_query":      query,
		"limit":           clampInt(s.cfg.MaxResults, 1, 20),
		"include_content": false,
	})
	if err != nil {
		return nil, err
	}
	var out struct {
		Results []struct {
			URL      string `json:"url"`
			Title    string `json:"title"`
			Snippet  string `json:"snippet"`
			Text     string `json:"text"`
			Date     string `json:"date"`
			SiteName string `json:"site_name"`
		} `json:"search_results"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("Kimi 搜索响应解析失败: %w", err)
	}
	list := make([]apiSource, 0, len(out.Results))
	for _, r := range out.Results {
		text := r.Text
		if text == "" {
			text = r.Snippet
		}
		list = append(list, apiSource{URL: r.URL, Title: r.Title, Snippet: r.Snippet, Summary: text, Date: r.Date})
	}
	return list, nil
}

// searchZhipu 调智谱 Web Search API。
func (s *System) searchZhipu(ctx context.Context, query string) ([]apiSource, error) {
	raw, err := s.postJSON(ctx, strings.TrimRight(s.cfg.APIBase, "/")+"/web_search", map[string]any{
		"search_engine": "search_std",
		"search_query":  query,
		"count":         clampInt(s.cfg.MaxResults, 1, 50),
		"content_size":  "medium",
	})
	if err != nil {
		return nil, err
	}
	var out struct {
		Results []struct {
			Title       string `json:"title"`
			Content     string `json:"content"`
			Link        string `json:"link"`
			PublishDate string `json:"publish_date"`
			Media       string `json:"media"`
		} `json:"search_result"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("智谱搜索响应解析失败: %w", err)
	}
	list := make([]apiSource, 0, len(out.Results))
	for _, r := range out.Results {
		list = append(list, apiSource{URL: r.Link, Title: r.Title, Summary: r.Content, Date: r.PublishDate})
	}
	return list, nil
}

// postJSON 发送 JSON 请求并返回响应体。
func (s *System) postJSON(ctx context.Context, endpoint string, payload any) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.cfg.APIKey)

	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("搜索 API 返回 %d: %s", resp.StatusCode, truncateText(string(raw), 300))
	}
	return raw, nil
}

// formatAPISources 把 API 结果排成给模型看的文本，按 URL 去重。
func formatAPISources(sources []apiSource) string {
	unique := map[string]bool{}
	for _, src := range sources {
		if src.URL != "" {
			unique[src.URL] = true
		}
	}
	var b strings.Builder
	b.WriteString(ExternalWebNotice + "\n\n")
	seen := map[string]bool{}
	shown := 0
	for _, src := range sources {
		if src.URL == "" || seen[src.URL] {
			continue
		}
		seen[src.URL] = true
		shown++
		label := src.Title
		if label == "" {
			label = src.URL
		}
		b.WriteString(fmt.Sprintf("%d. %s\n   %s", shown, label, src.URL))
		if src.Date != "" {
			b.WriteString(" (" + src.Date + ")")
		}
		text := src.Summary
		if text == "" {
			text = src.Snippet
		}
		if text != "" {
			b.WriteString("\n   " + snippetWithEllipsis(text, resultSnippetChars))
		}
		b.WriteString("\n\n")
		if shown >= 10 {
			break
		}
	}
	if shown == 0 {
		return "未找到相关信息。"
	}
	if len(unique) > shown {
		b.WriteString(fmt.Sprintf("（只显示前 %d 条，共 %d 条；换个更具体的词再搜）\n", shown, len(unique)))
	}
	return strings.TrimSpace(b.String())
}

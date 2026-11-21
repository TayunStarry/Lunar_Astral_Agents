package ltp9

// ==== OpenAI 兼容 LLM 客户端（模型池 provider 用） ====
// 泛化现 engineLLMChat 的 HTTP 逻辑；一次调用返回含用量/耗时的结构化响应。
// 熔断与重试编排在 model_pool.go，本文件只做单次请求。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"YaraFlow/internal/llm"
)

// ltmpProviderChat 以指定 provider 配置发起一次 chat/completions。
// opts：temperature(可选)、max_tokens(可选，会原样写进请求体，是真实生效的输出上限)、
// system(可选，前置为 system 消息)、tools(可选)。
func ltmpProviderChat(pc ltmpProviderConfig, messages []any, opts map[string]any) (*ltmpChatResponse, error) {
	payload := map[string]any{"model": pc.Model, "messages": messages, "stream": false}
	if t, ok := opts["temperature"].(float64); ok {
		payload["temperature"] = t
	} else if pc.Temperature != 0 {
		payload["temperature"] = pc.Temperature
	}
	if mt, ok := opts["max_tokens"].(int64); ok {
		payload["max_tokens"] = mt
	}
	if v, ok := opts["max_tokens"].(float64); ok {
		payload["max_tokens"] = int64(v)
	}
	if v, ok := opts["max_tokens"].(int); ok {
		payload["max_tokens"] = v
	}
	if sys, ok := opts["system"].(string); ok && sys != "" {
		prepended := make([]any, 0, len(messages)+1)
		prepended = append(prepended, map[string]any{"role": "system", "content": sys})
		prepended = append(prepended, messages...)
		payload["messages"] = prepended
	}
	if tools, ok := opts["tools"].([]any); ok && len(tools) > 0 {
		payload["tools"] = tools
	}
	body, _ := json.Marshal(payload)

	base := strings.TrimRight(pc.BaseURL, "/")
	if !strings.HasSuffix(base, "/v1") {
		base += "/v1"
	}

	timeout := 60 * time.Second
	if pc.Timeout > 0 {
		timeout = time.Duration(pc.Timeout) * time.Second
	}
	start := time.Now()
	req, rerr := http.NewRequest("POST", base+"/chat/completions", bytes.NewReader(body))
	if rerr != nil {
		return nil, rerr
	}
	req.Header.Set("Content-Type", "application/json")
	if pc.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+pc.APIKey)
	}
	client := &http.Client{Timeout: timeout}
	resp, derr := client.Do(req)
	if derr != nil {
		return nil, derr
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("LLM 状态 %d: %s", resp.StatusCode, previewStr(rb, 300))
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content   string `json:"content"`
				ToolCalls []any  `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(rb, &out) != nil {
		return nil, fmt.Errorf("LLM 响应解析失败")
	}
	if len(out.Choices) == 0 {
		return nil, fmt.Errorf("LLM 无输出")
	}
	latency := time.Since(start).Milliseconds()
	res := &ltmpChatResponse{
		Content:          llm.StripThinking(out.Choices[0].Message.Content),
		ToolCalls:        out.Choices[0].Message.ToolCalls,
		PromptTokens:     out.Usage.PromptTokens,
		CompletionTokens: out.Usage.CompletionTokens,
		LatencyMs:        latency,
	}
	if res.PromptTokens+res.CompletionTokens > 0 && latency > 0 {
		res.TokensPerSecond = float64(res.PromptTokens+res.CompletionTokens) / (float64(latency) / 1000.0)
	}
	return res, nil
}

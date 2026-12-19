package agentbase

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// priorTextResponse 先验路由工具文本类任务的响应。
type priorTextResponse struct {
	Result struct {
		Text string `json:"text"`
	} `json:"result"`
}

// PriorText 以显式 JSON 参数调用先验路由工具模型，返回生成文本。
// task 取工具模型能力名，例如 engram_chat / watch_impression / watch_select / watch_keywords。
func PriorText(ctx context.Context, task, system, user string, maxTokens int, temperature *float64) (string, error) {
	if !NativePriorInvokeEnabled() {
		return "", fmt.Errorf("进程内先验路由工具未启用")
	}
	params := map[string]any{"system": system}
	if maxTokens > 0 {
		params["max_tokens"] = maxTokens
	}
	if temperature != nil {
		params["temperature"] = *temperature
	}
	body, err := json.Marshal(map[string]any{
		"task":   task,
		"input":  map[string]any{"text": user},
		"params": params,
	})
	if err != nil {
		return "", fmt.Errorf("组装先验路由请求失败: %w", err)
	}
	raw, err := PriorInvoke(ctx, string(body))
	if err != nil {
		return "", err
	}
	var resp priorTextResponse
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		return "", fmt.Errorf("解析先验路由响应失败: %w", err)
	}
	text := strings.TrimSpace(resp.Result.Text)
	if text == "" {
		return "", fmt.Errorf("先验路由任务 %s 返回空文本", task)
	}
	return text, nil
}
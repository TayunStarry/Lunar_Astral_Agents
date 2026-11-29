package httpapi

// api.go 月枢统一推理引擎的 /agent 非流式 HTTP 面。
//
// 对外契约（与 OpenAI v1 近似，但有两条硬约束）：
//   - 只提供非流式输出；
//   - 不接受调用方指定模型名（对话固定主推理模型，嵌入固定 text_embedding）。
//
// HTTP 实现随引擎一起放在 selenode 内：装配层只负责把消息信封预处理钩子接上，
// server 只注册路由，不再持有推理端点的业务实现。

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/selenode/runtime"
	"LunarSubsystem/LunarHarness/engine/selenode/transport"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

const (
	module = "SelenodeAPI"
	// 单次外部推理的最长等待
	waitTimeout = 10 * time.Minute
	// 请求体上限
	maxBodyBytes = 32 << 20
)

// PrepareMessagesFunc 入站消息信封预处理（装配层注入 chain/thinking）。
// 含多模态内容时把 messages 走一遍「声明校验 → 落盘 → 清洗」，
// 避免 /agent 成为绕过信封协议的后门。未注入时按原样透传。
var PrepareMessagesFunc func(messages json.RawMessage) (json.RawMessage, error)

// ChatHandler 外部多模态推理：直驱引擎 → 非流式返回。
func ChatHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	payload, err := readPayload(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	messages, ok := payload["messages"]
	if !ok || len(messages) == 0 {
		writeError(w, http.StatusBadRequest, "messages 不能为空")
		return
	}
	if PrepareMessagesFunc != nil {
		prepared, prepareErr := PrepareMessagesFunc(messages)
		if prepareErr != nil {
			writeError(w, http.StatusBadRequest, prepareErr.Error())
			return
		}
		messages = prepared
	}
	params := payload
	delete(params, "messages")

	ctx, cancel := context.WithTimeout(r.Context(), waitTimeout)
	defer cancel()
	logger.Info(module, "外部推理直驱开始")
	result, err := transport.DirectChat(ctx, transport.DirectRequest{
		Messages: messages,
		Params:   params,
	}, "")
	if err != nil {
		logger.Warn(module, "外部推理直驱失败: %v", err)
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeChat(w, result)
}

// EmbeddingHandler 外部文本嵌入：统一推理引擎进程内计算。
func EmbeddingHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	payload, err := readPayload(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, ok := payload["input"]; !ok {
		writeError(w, http.StatusBadRequest, "input 不能为空")
		return
	}
	embedding(w, r, payload)
}

// embedding 在统一推理引擎内完成嵌入并写出响应。
func embedding(w http.ResponseWriter, r *http.Request, payload map[string]json.RawMessage) {
	if !agentbase.NativeEmbedEnabled() {
		writeError(w, http.StatusServiceUnavailable, "统一推理引擎未启用嵌入")
		return
	}
	text, ok := firstEmbeddingInput(payload["input"])
	if !ok {
		writeError(w, http.StatusBadRequest, "input 必须是非空字符串")
		return
	}
	vec, err := agentbase.Embed(r.Context(), text)
	if err != nil {
		logger.Warn(module, "原生嵌入失败: %v", err)
		writeError(w, http.StatusBadGateway, "嵌入推理失败: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"object": "list",
		"model":  runtime.DefaultEmbedModel,
		"data": []map[string]any{{
			"object":    "embedding",
			"index":     0,
			"embedding": vec,
		}},
	})
}

func firstEmbeddingInput(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		single = strings.TrimSpace(single)
		return single, single != ""
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err == nil && len(many) > 0 {
		s := strings.TrimSpace(many[0])
		return s, s != ""
	}
	return "", false
}

// readPayload 读取并解析 JSON 对象请求体（字段值原样保留）。
func readPayload(r *http.Request) (map[string]json.RawMessage, error) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
	if err != nil {
		return nil, err
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	if payload == nil {
		payload = map[string]json.RawMessage{}
	}
	return payload, nil
}

// chatMessage /agent 非流式补全的消息体
//
// 不含思考字段：思考只在引擎内部与 TUI 实况中存在，任何 HTTP 客户端都拿不到。
type chatMessage struct {
	Role      string          `json:"role"`
	Content   string          `json:"content"`
	ToolCalls json.RawMessage `json:"tool_calls,omitempty"`
}

// chatChoice /agent 非流式补全的单条选项
type chatChoice struct {
	Index        int         `json:"index"`
	Message      chatMessage `json:"message"`
	FinishReason string      `json:"finish_reason"`
}

// chatResponse /agent 端点响应（非流式补全或错误）
type chatResponse struct {
	Object  string       `json:"object"`
	Model   string       `json:"model,omitempty"`
	Choices []chatChoice `json:"choices,omitempty"`
	Error   *chatError   `json:"error,omitempty"`
}

// chatError /agent 端点错误主体
type chatError struct {
	Message string `json:"message"`
}

// writeChat 输出与 OpenAI v1 兼容的非流式响应。
// tool_calls 与 finish_reason 必须原样带出：外部智能体靠它判断是否继续工具循环。
func writeChat(w http.ResponseWriter, result transport.DirectResult) {
	finishReason := strings.TrimSpace(result.FinishReason)
	if finishReason == "" {
		finishReason = "stop"
	}
	if len(result.ToolCalls) > 0 && finishReason == "stop" {
		finishReason = "tool_calls"
	}
	message := chatMessage{
		Role:    "assistant",
		Content: result.Content,
	}
	if len(result.ToolCalls) > 0 {
		message.ToolCalls = result.ToolCalls
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(chatResponse{
		Object: "chat.completion",
		Model:  config.AgentMultimodalModel,
		Choices: []chatChoice{{
			Index:        0,
			Message:      message,
			FinishReason: finishReason,
		}},
	})
}

// writeError 输出错误响应。
func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(chatResponse{
		Object: "error",
		Error:  &chatError{Message: message},
	})
}

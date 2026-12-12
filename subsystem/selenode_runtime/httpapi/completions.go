package httpapi

// completions.go OpenAI completions 的文本补全兼容层（POST /agent/completions）。
//
// 本引擎只有对话补全，没有「原始文本续写」通道：prompt 会作为一条 user 消息走聊天
// 模板，返回正文即 choices[0].text。这不是假装——模板执行结果就是模型真正看到的
// 东西，只是没有独立的 completion 模型（llama.cpp / vLLM 对聊天模型也这么做）。
//
// 不该假装的部分明确拒绝，不静默降级：
//   - prompt 数组（一次多条）与 token 数组（需要反分词）→ 400；
//   - echo（回显 prompt，token 计量会失真）、suffix（插入式补全）、best_of>1 → 400；
//   - thinking 缺省关闭（文本补全没有思考通道），显式 true → 400。
//
// 流式帧与对话补全共用 sseSink 与 classifyStreamEnd：保活、断连静默、空闲按 length
// 收尾、失败写 error 帧，四条终止语义与 /agent/chat/completions 完全一致。

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"LunarSubsystem/SelenodeRuntime/host"
)

// completionChoice 文本补全的单条候选（logprobs 恒为 null）。
type completionChoice struct {
	Text         string  `json:"text"`
	Index        int     `json:"index"`
	Logprobs     any     `json:"logprobs"`
	FinishReason *string `json:"finish_reason"`
}

// completionChunk 文本补全的流式帧。
type completionChunk struct {
	ID      string             `json:"id"`
	Object  string             `json:"object"`
	Created int64              `json:"created"`
	Model   string             `json:"model"`
	Choices []completionChoice `json:"choices"`
	Usage   *chatUsage         `json:"usage,omitempty"`
}

// completionResponse 文本补全的非流式响应。
type completionResponse struct {
	ID      string             `json:"id"`
	Object  string             `json:"object"`
	Created int64              `json:"created"`
	Model   string             `json:"model"`
	Choices []completionChoice `json:"choices"`
	Usage   *chatUsage         `json:"usage,omitempty"`
}

// CompletionsHandler POST /agent/completions：文本补全兼容入口。
func CompletionsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	payload, err := readPayload(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "请求体不是合法 JSON: "+err.Error())
		return
	}
	if failure := validateCompletionRequest(payload); failure != nil {
		writeAPIError(w, failure)
		return
	}
	prompt, promptErr := completionPrompt(payload["prompt"])
	if promptErr != nil {
		writeAPIError(w, promptErr)
		return
	}
	if _, exists := payload["max_tokens"]; !exists {
		if raw, ok := payload["max_completion_tokens"]; ok {
			payload["max_tokens"] = raw
		}
	}
	model, modelErr := resolveChatModel(payload["model"])
	if modelErr != nil {
		writeErrorFull(w, http.StatusNotFound, "model_not_found", "model", modelErr.Error())
		return
	}

	params := make(map[string]json.RawMessage, len(payload))
	for key, value := range payload {
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "model", "prompt", "stream", "stream_options", "suffix", "echo", "best_of",
			"n", "logprobs", "response_format":
			// 协议字段由本层消费（或已在上面的校验里拒绝），不下发引擎
			continue
		case "cache_key", "cache_priority":
			// 网络请求不参与跨调用 KV 快照
			continue
		}
		params[key] = value
	}
	// 文本补全没有思考通道：缺省关闭，显式 true 已在校验里拒掉。
	if _, exists := params["thinking"]; !exists {
		params["thinking"] = json.RawMessage("false")
	}

	messages, marshalErr := json.Marshal([]map[string]string{{"role": "user", "content": prompt}})
	if marshalErr != nil {
		writeError(w, http.StatusInternalServerError, "messages 序列化失败")
		return
	}
	req := host.DirectRequest{Model: model.ID, Messages: messages, Params: params}

	role := host.RoleNetwork
	host.LiveBegin(role)
	defer host.LiveEnd(role)
	host.LiveModel(role, model.ID)

	if parseBool(payload["stream"]) {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		streamCompletion(ctx, cancel, w, req, model.ID, parseIncludeUsage(payload["stream_options"]))
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), waitTimeout)
	defer cancel()
	result, directErr := directChat(ctx, req)
	if directErr != nil {
		host.Warn(module, "文本补全直驱失败: %v", directErr)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			writeErrorFull(w, http.StatusGatewayTimeout, "timeout", "",
				"推理超过 "+waitTimeout.String()+" 未完成，请改用 stream=true")
			return
		}
		if failure := classifyEngineFailure(directErr, "prompt"); failure != nil {
			writeAPIError(w, failure)
			return
		}
		writeError(w, http.StatusBadGateway, directErr.Error())
		return
	}
	host.LiveDelta(role, "content", result.Content)
	finish := finishReasonOf(result)
	writeJSON(w, http.StatusOK, completionResponse{
		ID:      "cmpl-" + newID(),
		Object:  "text_completion",
		Created: time.Now().Unix(),
		Model:   model.ID,
		Choices: []completionChoice{{
			Text:         result.Content,
			Index:        0,
			FinishReason: &finish,
		}},
		Usage: usageOf(result),
	})
}

// streamCompletion 文本补全的 SSE 写出（帧形态与 chat 不同，终止语义共用）。
func streamCompletion(ctx context.Context, cancel context.CancelFunc, w http.ResponseWriter,
	req host.DirectRequest, model string, includeUsage bool) {
	sink := newSSESink(w)

	id := "cmpl-" + newID()
	created := time.Now().Unix()
	emit := func(chunk completionChunk) error {
		chunk.ID, chunk.Object, chunk.Created, chunk.Model = id, "text_completion", created, model
		encoded, err := json.Marshal(chunk)
		if err != nil {
			return err
		}
		return sink.writeData(string(encoded))
	}

	// 首帧空正文：OpenAI 的文本补全流也以一条空 text 帧开头。
	if err := emit(completionChunk{Choices: []completionChoice{{Text: "", Index: 0}}}); err != nil {
		return
	}

	var idleFired atomic.Bool
	idle := time.AfterFunc(streamIdleTimeout, func() {
		idleFired.Store(true)
		if cancel != nil {
			cancel()
		}
	})
	defer idle.Stop()

	stopHeartbeat := sink.keepAlive(streamHeartbeatInterval)
	defer stopHeartbeat()

	result, err := directStream(ctx, req, func(kind, text string) bool {
		idle.Reset(streamIdleTimeout)
		// 文本补全只有一个通道：思考增量不下发（thinking 已缺省关闭）。
		if kind != "content" || text == "" {
			return !sink.failed.Load()
		}
		host.LiveDelta(host.RoleNetwork, "content", text)
		if writeErr := emit(completionChunk{Choices: []completionChoice{{Text: text, Index: 0}}}); writeErr != nil {
			sink.failed.Store(true)
			return false
		}
		return true
	})
	stopHeartbeat()
	idle.Stop()

	if sink.failed.Load() {
		return
	}
	switch classifyStreamEnd(err, ctx, idleFired.Load()) {
	case sseSilent:
		return
	case sseIdle:
		finish := "length"
		if emitErr := emit(completionChunk{Choices: []completionChoice{{Index: 0, FinishReason: &finish}}}); emitErr != nil {
			return
		}
		if includeUsage {
			if usage := usageOf(result); usage != nil {
				if emitErr := emit(completionChunk{Choices: []completionChoice{}, Usage: usage}); emitErr != nil {
					return
				}
			}
		}
		_ = sink.writeData("[DONE]")
		return
	case sseError:
		writeStreamError(sink, err)
		return
	}

	finish := finishReasonOf(result)
	if err := emit(completionChunk{Choices: []completionChoice{{Index: 0, FinishReason: &finish}}}); err != nil {
		return
	}
	if includeUsage {
		if usage := usageOf(result); usage != nil {
			if err := emit(completionChunk{Choices: []completionChoice{}, Usage: usage}); err != nil {
				return
			}
		}
	}
	_ = sink.writeData("[DONE]")
}

// completionPrompt 读 prompt：只接受单条字符串（数组与 token 数组需要额外通道）。
func completionPrompt(raw json.RawMessage) (string, *apiError) {
	if len(raw) == 0 {
		return "", paramsFail("missing_required_parameter", "prompt", "prompt 不能为空")
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return "", paramsFail("unsupported_parameter", "prompt",
			"本引擎只接受单条字符串 prompt（prompt 数组与 token 数组不支持）")
	}
	return text, nil
}

// validateCompletionRequest 文本补全的入参校验（标准字段 + 本引擎的取舍）。
func validateCompletionRequest(payload map[string]json.RawMessage) *apiError {
	if failure := validateOpenAIRequest(payload); failure != nil {
		return failure
	}
	if raw, ok := payload["echo"]; ok && parseBool(raw) {
		return paramsFail("unsupported_parameter", "echo", "本引擎不回显 prompt（echo）")
	}
	if raw, ok := payload["suffix"]; ok && strings.TrimSpace(jsonString(raw)) != "" {
		return paramsFail("unsupported_parameter", "suffix", "本引擎不支持插入式补全（suffix）")
	}
	if raw, ok := payload["best_of"]; ok {
		var bestOf int
		if err := json.Unmarshal(raw, &bestOf); err == nil && bestOf > 1 {
			return paramsFail("unsupported_parameter", "best_of", "本引擎一次请求只生成一条候选（best_of>1 不支持）")
		}
	}
	if raw, ok := payload["thinking"]; ok && parseBool(raw) {
		return paramsFail("unsupported_parameter", "thinking",
			"文本补全没有思考通道，需要思考请用 /agent/chat/completions")
	}
	return nil
}

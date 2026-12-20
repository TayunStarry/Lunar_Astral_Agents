package httpapi

// api.go 月枢统一推理引擎的 HTTP 面（入口只有 /agent/*，协议形态按 OpenAI v1 的形状给）。
//
// 对外契约（OpenAI v1 对齐 + 三条扩展）：
//   - 与 OpenAI v1 一致：帧形态、finish_reason 值域（stop/length/tool_calls/
//     content_filter/function_call）、tool_calls 增量、错误体 {error:{message,type,
//     param,code}}、[DONE] 终止符、断连即停生成；做不到的标准字段（n>1 / logprobs /
//     response_format 非 text）明确 400，不静默降级；
//   - 扩展一：默认输出 DeepSeek 风格的思考（reasoning_content / delta.reasoning_content），
//     可用 "thinking": false 关掉；
//   - 扩展二：kv_cache 缓存凭据（请求携带 / 响应返回），网络请求的 cache_priority 恒为 0；
//   - 扩展三：控制面端点（models/load|unload、status、kv/caches）只在 /agent 下提供。
//
// 多模态占位由宿主注入的 PrepareMessagesFunc 处理：标准 OpenAI image_url 在入口
// 折算成 image_static / image_animated 信封，其余旧信封形态直接判无效并回 400。
//
// HTTP 实现随引擎一起放在本模块内：装配层只负责把消息信封预处理钩子接上，
// server 只注册路由，不再持有推理端点的业务实现。

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"LunarSubsystem/SelenodeRuntime/chat"
	hconfig "LunarSubsystem/SelenodeRuntime/config"
	"LunarSubsystem/SelenodeRuntime/host"
	"LunarSubsystem/SelenodeRuntime/runtime"
)

const (
	module = "SelenodeAPI"
	// 单次外部推理的最长等待
	waitTimeout = 10 * time.Minute
	// 请求体上限
	maxBodyBytes = 32 << 20
)

// PrepareMessagesFunc 入站消息信封预处理（装配层注入 chain/persona）。
// 含多模态内容时把 messages 走一遍「声明校验 → 落盘 → 清洗」，
// 避免 /agent 成为绕过信封协议的后门。未注入时按原样透传。
var PrepareMessagesFunc func(messages json.RawMessage) (json.RawMessage, error)

// ChatHandler 外部多模态推理：直驱引擎，按 stream 决定 SSE 或一次性返回。
//
// 协议形态按 OpenAI v1 的 chat.completion 给（帧、finish_reason 值域、tool_calls
// 增量、错误体全对齐），入口只有 /agent/chat/completions，额外接受 kv_cache /
// thinking 等扩展字段。
func ChatHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	payload, err := readPayload(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "请求体不是合法 JSON: "+err.Error())
		return
	}
	if failure := validateOpenAIRequest(payload); failure != nil {
		writeAPIError(w, failure)
		return
	}
	messages, ok := payload["messages"]
	if !ok || len(messages) == 0 {
		writeErrorParam(w, http.StatusBadRequest, "messages", "messages 不能为空")
		return
	}
	if failure := validateMessageRoles(messages); failure != nil {
		writeAPIError(w, failure)
		return
	}
	// max_completion_tokens 是新版 OpenAI 的字段名，语义与 max_tokens 相同：
	// 只给了新名字时补一份旧名字给引擎，两个都给时以 max_tokens 为准。
	if _, exists := payload["max_tokens"]; !exists {
		if raw, ok := payload["max_completion_tokens"]; ok {
			payload["max_tokens"] = raw
		}
	}
	// model 是 OpenAI 的标准字段：不填走配置里的主推理模型，填了就按名字切到对应模型
	// （用途名或备用模型 id 都认，切换与装载按槽位规则由调度器完成）。
	model, modelErr := resolveChatModel(payload["model"])
	if modelErr != nil {
		writeErrorFull(w, http.StatusNotFound, "model_not_found", "model", modelErr.Error())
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

	// 缓存凭据必须在信封预处理之后解析：追加的是客户端带上来的原始消息。
	kvSpec, err := parseKVCacheSpec(payload["kv_cache"])
	if err != nil {
		writeErrorCode(w, http.StatusBadRequest, "kv_cache_invalid", err.Error())
		return
	}
	resolution, err := kvCaches.Resolve(kvSpec, messages)
	if err != nil {
		status := http.StatusBadGateway
		code := "kv_cache_unavailable"
		if errorsIsKV(err) {
			status, code = http.StatusConflict, "kv_cache_mismatch"
		}
		writeErrorCode(w, status, code, err.Error())
		return
	}
	includeKV := parseBool(payload["include_kv_cache"]) || resolution.Enabled()
	// 客户端只要「输出缓存凭据」时也得有一条凭据：按对话根分配一个稳定的句柄，
	// 后续请求就能用它做增量追加。
	if includeKV && !resolution.Enabled() {
		key := conversationKey(resolution.Messages)
		resolution = kvResolution{Messages: resolution.Messages, CacheKey: key, Mode: "full", ID: key}
	}
	stream := parseBool(payload["stream"])

	params := make(map[string]json.RawMessage, len(payload))
	for key, value := range payload {
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "messages", "stream", "stream_options", "kv_cache", "include_kv_cache", "model":
			// 协议字段由本层消费，不下发引擎
			continue
		case "cache_key", "cache_priority":
			// 网络请求不参与跨调用 KV 快照：上下文键只来自缓存凭据
			continue
		}
		params[key] = value
	}
	// DeepSeek 风格思考默认开启：调用方显式传 false 才关。
	if _, exists := params["thinking"]; !exists {
		params["thinking"] = json.RawMessage("true")
	}
	// tool_choice:"none" 表示这次禁止调用工具：模板没有这个开关，直接摘掉声明，
	// 否则模型仍会按 tools 声明发起工具调用（客户端会把它当成越权行为）。
	if strings.EqualFold(strings.TrimSpace(jsonString(payload["tool_choice"])), "none") {
		delete(params, "tools")
	}
	if resolution.CacheKey != "" {
		params["cache_key"] = mustJSON(resolution.CacheKey)
		// 0：只在同一标识的连续调用之间复用现场上下文，不写进程级快照表。
		params["cache_priority"] = json.RawMessage("0")
	}

	req := host.DirectRequest{Model: model.ID, Messages: resolution.Messages, Params: params}

	// 实况：HTTP 请求没有智能体 ID，统一登记为「网络请求」条目。
	role := host.RoleNetwork
	host.LiveBegin(role)
	defer host.LiveEnd(role)
	host.LiveModel(role, model.ID)

	if stream {
		// 流式路径不设总时长上限：只由「连续无输出」的空闲看门狗截断，
		// 否则长输出会在固定时刻被掐断（OpenAI 的流也没有总时长上限）。
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		streamChat(ctx, cancel, w, req, resolution, includeKV, model.ID,
			parseIncludeUsage(payload["stream_options"]))
		return
	}

	// 非流式是一次性拿到全文，无法用增量判活，只能保留总时长上限。
	ctx, cancel := context.WithTimeout(r.Context(), waitTimeout)
	defer cancel()
	host.Info(module, "外部推理直驱开始")
	result, err := directChat(ctx, req)
	if err != nil {
		host.Warn(module, "外部推理直驱失败: %v", err)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			writeErrorFull(w, http.StatusGatewayTimeout, "timeout", "",
				"推理超过 "+waitTimeout.String()+" 未完成，请改用 stream=true")
			return
		}
		// 请求本身写错了（上下文超限、模型不支持该模态）必须是 4xx：
		// 回 5xx 会让 SDK 按「服务端故障」反复重试同一个必然失败的请求。
		if failure := classifyEngineFailure(err, "messages"); failure != nil {
			writeAPIError(w, failure)
			return
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	host.LiveDelta(role, "think", result.Reasoning)
	host.LiveDelta(role, "content", result.Content)
	var kvOut *kvCacheOutput
	if includeKV {
		kvOut = kvCaches.Promote(resolution, resolution.Messages, result)
	}
	writeChat(w, model.ID, result, kvOut)
}

// resolveChatModel 把请求里的 model 解析成运行期可装载的模型。
//
// 空 → 配置里的主推理模型；否则按用途名 / 备用模型 id 解析。解析到的模型必须是对话类
// （llm / vlm），嵌入、语音等槽位的模型名在这里就被拒掉，不让请求走到引擎再失败。
// modelKeyFn 把模型名解析成运行期可装载的模型（测试替换为固定表）。
var modelKeyFn = runtime.ModelKey

func resolveChatModel(raw json.RawMessage) (hconfig.Model, error) {
	name := strings.TrimSpace(jsonString(raw))
	if name == "" {
		// 不填 model：用配置里的主推理模型；引擎还没装载配置时把空名交给引擎自己的默认值。
		if m, ok := modelKeyFn(""); ok {
			return m, nil
		}
		return hconfig.Model{ID: runtime.DefaultChatModel}, nil
	}
	m, ok := modelKeyFn(name)
	if !ok {
		return hconfig.Model{}, fmt.Errorf("模型不存在: %s", name)
	}
	if m.Kind != "" && m.Kind != "llm" && m.Kind != "vlm" {
		return hconfig.Model{}, fmt.Errorf("模型 %s 的类型是 %s，不提供对话补全", m.ID, m.Kind)
	}
	return m, nil
}

// parseIncludeUsage 读 stream_options.include_usage（OpenAI 标准字段）。
func parseIncludeUsage(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var opts struct {
		IncludeUsage bool `json:"include_usage"`
	}
	if err := json.Unmarshal(raw, &opts); err != nil {
		return false
	}
	return opts.IncludeUsage
}

// directChat 非流式直驱：宿主注入的实现优先，否则用运行时自带的实现。
func directChat(ctx context.Context, req host.DirectRequest) (host.DirectResult, error) {
	if fn, ok := host.DirectChatFunc(); ok {
		return fn(ctx, req)
	}
	return chat.Direct(ctx, req)
}

// directStream 流式直驱：宿主注入的实现优先，否则用运行时自带的实现。
func directStream(ctx context.Context, req host.DirectRequest, onDelta host.DirectDeltaFunc) (host.DirectResult, error) {
	if fn, ok := host.DirectStreamFunc(); ok {
		return fn(ctx, req, onDelta)
	}
	return chat.Stream(ctx, req, onDelta)
}

// EmbeddingHandler 外部文本嵌入：统一推理引擎进程内计算。
//
// 请求体与 OpenAI v1 一致：input 可以是字符串，也可以是字符串数组（或 token 数组，
// 这里按 OpenAI 的语义只支持文本形态）；model 不填走配置里的嵌入用途模型。
func EmbeddingHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	payload, err := readPayload(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, ok := payload["input"]; !ok {
		writeErrorParam(w, http.StatusBadRequest, "input", "input 不能为空")
		return
	}
	embedding(w, payload)
}

// embedding 在统一推理引擎内完成嵌入并写出响应。
//
// 对齐 OpenAI v1 的 embeddings 机制：input 文本/文本数组、model、encoding_format
// （float / base64）、dimensions（校验与模型实际维度一致）、usage（prompt_tokens /
// total_tokens，按模型分词器实测；分词不可用时退回字符数估计并仍在 usage 中给出）。
func embedding(w http.ResponseWriter, payload map[string]json.RawMessage) {
	if !runtime.Enabled() {
		writeError(w, http.StatusServiceUnavailable, "统一推理引擎未启用嵌入")
		return
	}
	inputs, ok := embeddingInputs(payload["input"])
	if !ok {
		writeErrorParam(w, http.StatusBadRequest, "input", "input 必须是非空字符串或非空字符串数组")
		return
	}
	encodingFormat := "float"
	if raw, exists := payload["encoding_format"]; exists && strings.TrimSpace(string(raw)) != "" && strings.TrimSpace(string(raw)) != "null" {
		value := strings.ToLower(strings.TrimSpace(jsonString(raw)))
		switch value {
		case "float", "base64":
			encodingFormat = value
		default:
			writeAPIError(w, paramsFail("invalid_value", "encoding_format",
				"encoding_format 只支持 float 或 base64"))
			return
		}
	}
	var dimensions *int
	if raw, exists := payload["dimensions"]; exists && strings.TrimSpace(string(raw)) != "" && strings.TrimSpace(string(raw)) != "null" {
		var dim int
		if err := json.Unmarshal(raw, &dim); err != nil || dim <= 0 {
			writeAPIError(w, paramsFail("invalid_value", "dimensions", "dimensions 必须是正整数"))
			return
		}
		dimensions = &dim
	}
	modelID := runtime.DefaultEmbedModel
	if name := strings.TrimSpace(jsonString(payload["model"])); name != "" {
		m, found := modelKeyFn(name)
		if !found {
			writeErrorParam(w, http.StatusNotFound, "model", "模型不存在: "+name)
			return
		}
		if m.Kind != "" && m.Kind != "embedding" && m.Kind != "tool" {
			writeErrorParam(w, http.StatusNotFound, "model",
				"模型 "+m.ID+" 的类型是 "+m.Kind+"，不提供文本嵌入")
			return
		}
		modelID = m.ID
	}
	data := make([]map[string]any, 0, len(inputs))
	promptTokens := 0
	for index, text := range inputs {
		vec, err := runtime.Embedding(modelID, text)
		if err != nil {
			host.Warn(module, "原生嵌入失败: %v", err)
			if failure := classifyEngineFailure(err, "input"); failure != nil {
				writeAPIError(w, failure)
				return
			}
			writeError(w, http.StatusBadGateway, "嵌入推理失败: "+err.Error())
			return
		}
		if dimensions != nil && *dimensions != len(vec) {
			writeAPIError(w, paramsFail("unsupported_parameter", "dimensions",
				fmt.Sprintf("该嵌入模型固定输出 %d 维，dimensions=%d 无法裁剪", len(vec), *dimensions)))
			return
		}
		var encoded any
		if encodingFormat == "base64" {
			encoded = encodeEmbeddingBase64(vec)
		} else {
			encoded = vec
		}
		data = append(data, map[string]any{
			"object":    "embedding",
			"index":     index,
			"embedding": encoded,
		})
		if count, countErr := runtime.TokenCount(modelID, text); countErr == nil {
			promptTokens += count
		} else {
			promptTokens += utf8.RuneCountInString(text)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"object": "list",
		"model":  modelID,
		"data":   data,
		"usage": map[string]any{
			"prompt_tokens": promptTokens,
			"total_tokens":  promptTokens,
		},
	})
}

// encodeEmbeddingBase64 把 float64 向量编码成 OpenAI 的 base64 形态（小端 float32）。
func encodeEmbeddingBase64(vec []float64) string {
	raw := make([]byte, len(vec)*4)
	for i, value := range vec {
		binary.LittleEndian.PutUint32(raw[i*4:], math.Float32bits(float32(value)))
	}
	return base64.StdEncoding.EncodeToString(raw)
}

// embeddingInputs 展开 OpenAI 的 input：字符串 → 单条；字符串数组 → 多条（保序）。
func embeddingInputs(raw json.RawMessage) ([]string, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		single = strings.TrimSpace(single)
		if single == "" {
			return nil, false
		}
		return []string{single}, true
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err == nil && len(many) > 0 {
		out := make([]string, 0, len(many))
		for _, item := range many {
			item = strings.TrimSpace(item)
			if item == "" {
				return nil, false
			}
			out = append(out, item)
		}
		return out, true
	}
	return nil, false
}

// jsonString 读 JSON 字符串标量（非字符串或缺失时为空）。
func jsonString(raw json.RawMessage) string {
	var value string
	if len(raw) == 0 || json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return value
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

// parseKVCacheSpec 解析 kv_cache 字段；缺省或 null 表示客户端没有携带缓存。
func parseKVCacheSpec(raw json.RawMessage) (*kvCacheRequest, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed == "false" {
		return nil, nil
	}
	if trimmed == "true" {
		return &kvCacheRequest{Mode: "full"}, nil
	}
	var spec kvCacheRequest
	if err := json.Unmarshal(raw, &spec); err != nil {
		return nil, fmt.Errorf("kv_cache 必须是对象或布尔值: %w", err)
	}
	return &spec, nil
}

// parseBool 读取布尔字段（缺省为 false，非布尔值按 false 处理）。
func parseBool(raw json.RawMessage) bool {
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return false
	}
	return value
}

// mustJSON 把字符串编码成 JSON 标量。
func mustJSON(v any) json.RawMessage {
	encoded, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`""`)
	}
	return encoded
}

// chatMessage /agent 补全的消息体。
//
// 思考随消息返回（DeepSeek 风格 reasoning_content）：HTTP 调用方按字段名读取，
// 不认识的客户端会忽略它，因此对既有调用方向后兼容。
type chatMessage struct {
	Role      string          `json:"role"`
	Content   string          `json:"content"`
	Reasoning string          `json:"reasoning_content,omitempty"`
	ToolCalls json.RawMessage `json:"tool_calls,omitempty"`
}

// chatChoice /agent 补全的单条选项；logprobs 恒为 null（OpenAI 的固定形状）。
type chatChoice struct {
	Index        int         `json:"index"`
	Message      chatMessage `json:"message"`
	Logprobs     any         `json:"logprobs"`
	FinishReason string      `json:"finish_reason"`
}

// usageDetail 输入 token 的细分（命中缓存的输入量）
type usageDetail struct {
	CachedTokens int `json:"cached_tokens"`
}

// chatUsage token 计量（引擎实测口径）
type chatUsage struct {
	PromptTokens        int         `json:"prompt_tokens"`
	CompletionTokens    int         `json:"completion_tokens"`
	TotalTokens         int         `json:"total_tokens"`
	PromptTokensDetails usageDetail `json:"prompt_tokens_details"`
}

// chatResponse /agent 端点响应（非流式补全或错误）
type chatResponse struct {
	ID      string         `json:"id,omitempty"`
	Object  string         `json:"object,omitempty"`
	Created int64          `json:"created,omitempty"`
	Model   string         `json:"model,omitempty"`
	Choices []chatChoice   `json:"choices,omitempty"`
	Usage   *chatUsage     `json:"usage,omitempty"`
	KVCache *kvCacheOutput `json:"kv_cache,omitempty"`
	Error   *chatError     `json:"error,omitempty"`
}

// chatError OpenAI v1 的错误主体：type / param 是标准字段，code 是错误码。
type chatError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Param   string `json:"param,omitempty"`
	Code    string `json:"code,omitempty"`
}

// errorTypeOf 按 HTTP 状态映射 OpenAI 的错误类型。
func errorTypeOf(status int) string {
	switch {
	case status == http.StatusTooManyRequests:
		return "rate_limit_error"
	case status >= 400 && status < 500:
		return "invalid_request_error"
	default:
		return "server_error"
	}
}

// writeChat 输出与 OpenAI v1 兼容的非流式响应。
// tool_calls 与 finish_reason 必须原样带出：外部智能体靠它判断是否继续工具循环。
func writeChat(w http.ResponseWriter, model string, result host.DirectResult, kvOut *kvCacheOutput) {
	finishReason := finishReasonOf(result)
	message := chatMessage{
		Role:      "assistant",
		Content:   result.Content,
		Reasoning: result.Reasoning,
	}
	if len(result.ToolCalls) > 0 {
		message.ToolCalls = result.ToolCalls
	}
	writeJSON(w, http.StatusOK, chatResponse{
		ID:      "chatcmpl-" + newID(),
		Object:  "chat.completion",
		Created: time.Now().Unix(),
		Model:   model,
		Choices: []chatChoice{{
			Index:        0,
			Message:      message,
			FinishReason: finishReason,
		}},
		Usage:   usageOf(result),
		KVCache: kvOut,
	})
}

// finishReasonOf 归一化结束原因。
//
// 原生层的 stop 是引擎词表（length / eos / stop / cancel），OpenAI 的值域只有
// stop | length | tool_calls | content_filter | function_call。eos 与 cancel 都是
// 「模型正常收尾」，必须映射成 stop；空值也按 stop 处理（否则客户端会拿到空串）。
func finishReasonOf(result host.DirectResult) string {
	reason := strings.ToLower(strings.TrimSpace(result.FinishReason))
	switch reason {
	case "length", "content_filter", "function_call":
	default:
		reason = "stop"
	}
	// 有工具调用时按 OpenAI 语义报 tool_calls；被 length 截断的半截调用不算。
	if len(result.ToolCalls) > 0 && reason != "length" {
		reason = "tool_calls"
	}
	return reason
}

// usageOf 组装 token 计量（没有实测用量时返回 nil，不编造数字）。
func usageOf(result host.DirectResult) *chatUsage {
	if result.PromptTokens <= 0 && result.CompletionTokens <= 0 {
		return nil
	}
	return &chatUsage{
		PromptTokens:        result.PromptTokens,
		CompletionTokens:    result.CompletionTokens,
		TotalTokens:         result.PromptTokens + result.CompletionTokens,
		PromptTokensDetails: usageDetail{CachedTokens: result.CachedTokens},
	}
}

// writeError 输出错误响应。
func writeError(w http.ResponseWriter, status int, message string) {
	writeErrorCode(w, status, "", message)
}

// writeErrorParam 输出带参数名的错误响应（模型名、messages 这类字段错误）。
func writeErrorParam(w http.ResponseWriter, status int, param, message string) {
	writeErrorFull(w, status, "", param, message)
}

// writeErrorCode 输出带错误码的错误响应。
func writeErrorCode(w http.ResponseWriter, status int, code, message string) {
	writeErrorFull(w, status, code, "", message)
}

// writeJSON 输出 JSON 响应。
//
// 不转义 HTML 字符：错误信息里的 > < & 保持原样，客户端解析结果完全一致，
// 但人读日志与报错信息不用再看 \u003e 这种转义。
func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(payload)
}

// writeErrorFull 输出 OpenAI v1 形状的错误体：{"error":{message,type,param,code}}。
func writeErrorFull(w http.ResponseWriter, status int, code, param, message string) {
	writeJSON(w, status, chatResponse{
		Error: &chatError{Message: message, Type: errorTypeOf(status), Param: param, Code: code},
	})
}

// errorsIsKV 判断错误是否属于缓存凭据类（客户端可纠正），而不是推理失败。
func errorsIsKV(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, errKVUnknown.Error()) || strings.Contains(msg, errKVMismatch.Error())
}

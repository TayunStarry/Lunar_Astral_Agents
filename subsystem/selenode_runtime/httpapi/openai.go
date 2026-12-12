package httpapi

// openai.go OpenAI v1 协议的入参校验、错误形态与模型检索端点。
//
// 这里集中处理「标准里存在、但本引擎确实做不到」的字段：一律回 400 并指明 param，
// 不静默降级——客户端以为拿到了 logprobs / 结构化输出而实际没有，比直接报错更糟。
// 标准里存在且能透传的字段（temperature / top_p / stop / tools / tool_choice /
// seed / user / parallel_tool_calls ...）不动，原样交给引擎。

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"LunarSubsystem/SelenodeRuntime/native"
	"LunarSubsystem/SelenodeRuntime/runtime"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
)

// apiError 一次可纠正的请求错误（status / code / param 三者共同告诉客户端怎么改）。
type apiError struct {
	Status  int
	Code    string
	Param   string
	Message string
}

// Error 实现 error 接口。
func (e *apiError) Error() string { return e.Message }

// paramsFail 构造参数类错误（HTTP 400 + invalid_request_error）。
func paramsFail(code, param, message string) *apiError {
	return &apiError{Status: http.StatusBadRequest, Code: code, Param: param, Message: message}
}

// validateOpenAIRequest 校验本引擎无法兑现的标准字段。
//
// 返回 nil 表示请求可以继续；否则按 OpenAI 的错误体回 400，并带上具体 param。
func validateOpenAIRequest(payload map[string]json.RawMessage) *apiError {
	// n：一次请求只生成一条候选。n>1 需要引擎侧并行采样，做不到就明确拒绝，
	// 不能悄悄只返回一条（客户端会按 n 条去索引 choices）。
	if raw, ok := payload["n"]; ok {
		var n int
		if err := json.Unmarshal(raw, &n); err != nil {
			return paramsFail("invalid_value", "n", "n 必须是整数")
		}
		if n < 1 {
			return paramsFail("invalid_value", "n", "n 必须大于 0")
		}
		if n > 1 {
			return paramsFail("unsupported_parameter", "n", "本引擎一次请求只生成一条候选（n>1 不支持）")
		}
	}
	// logprobs / top_logprobs：引擎不返回对数概率，字段给 null 会是谎报。
	// 对话补全里是布尔，文本补全里是整数（要几条候选的概率），两种形态都拒。
	if raw, ok := payload["logprobs"]; ok {
		var enabled bool
		var count int
		if (json.Unmarshal(raw, &enabled) == nil && enabled) ||
			(json.Unmarshal(raw, &count) == nil && count > 0) {
			return paramsFail("unsupported_parameter", "logprobs", "本引擎不返回 token 对数概率（logprobs）")
		}
	}
	if raw, ok := payload["top_logprobs"]; ok {
		var k int
		if err := json.Unmarshal(raw, &k); err == nil && k > 0 {
			return paramsFail("unsupported_parameter", "top_logprobs",
				"本引擎不返回 token 对数概率（top_logprobs）")
		}
	}
	// response_format：只接受 text。json_object / json_schema 需要约束解码，
	// 本引擎没有语法约束，硬收下等于承诺一个保证不了的输出形态。
	if raw, ok := payload["response_format"]; ok {
		var format struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(raw, &format); err == nil {
			switch strings.ToLower(strings.TrimSpace(format.Type)) {
			case "", "text":
			default:
				return paramsFail("unsupported_parameter", "response_format",
					"本引擎不强制结构化输出（response_format.type="+format.Type+"），请用提示词约束输出格式")
			}
		}
	}
	return nil
}

// writeAPIError 按 apiError 写出 OpenAI 形状的错误响应。
func writeAPIError(w http.ResponseWriter, failure *apiError) {
	writeErrorFull(w, failure.Status, failure.Code, failure.Param, failure.Message)
}

// classifyEngineFailure 把原生失败翻译成「客户端能自己纠正」的 400。
//
// 关键判据是返回码，不是文案：只有 HT_ERR_ARG（请求本身写错了，如上下文超限）与
// HT_ERR_UNSUPPORTED（模型不具备该能力，如没装载 mmproj 却传了图片）属于 4xx。
// 其余（后端、显存、内部错误）保持 502——客户端把 5xx 当「服务端坏了」会重试，
// 把请求错误也回成 5xx 就会变成无休止的重试（SDK 的重试策略只看状态码）。
//
// 返回 nil 表示「不是客户端的错」，调用方按服务端故障处理。
func classifyEngineFailure(err error, field string) *apiError {
	var nativeErr *native.NativeError
	if !errors.As(err, &nativeErr) {
		return nil
	}
	switch nativeErr.Code {
	case native.ErrArg:
		code := "invalid_value"
		// 上下文相关的参数错误统一归到 OpenAI 的 context_length_exceeded：
		// 原生有「prompt 超过上下文长度」与「上下文已满，没有生成余量」两种说法，
		// 客户端只认这个 code，靠某一句文案匹配会漏掉另一半。
		if strings.Contains(nativeErr.Message, "上下文") {
			code = "context_length_exceeded"
		}
		return paramsFail(code, field, nativeErr.Message)
	case native.ErrUnsupported:
		return paramsFail("unsupported_input", field, nativeErr.Message)
	}
	return nil
}

// validMessageRole OpenAI 承认的消息角色。
//
// 这里必须严格：未知角色的消息会被聊天模板整条丢掉（模型看不到那句话，提示词
// 计数也不会包含它），静默丢内容比报错难查得多。
var validMessageRole = map[string]bool{
	"system":    true,
	"developer": true,
	"user":      true,
	"assistant": true,
	"tool":      true,
	"function":  true,
}

// validateMessageRoles 校验 messages 的形态与角色名。
func validateMessageRoles(raw json.RawMessage) *apiError {
	var messages []struct {
		Role string `json:"role"`
	}
	if err := json.Unmarshal(raw, &messages); err != nil {
		return paramsFail("invalid_value", "messages", "messages 必须是消息数组")
	}
	for i, message := range messages {
		role := strings.ToLower(strings.TrimSpace(message.Role))
		if role == "" {
			return paramsFail("invalid_value", "messages["+strconv.Itoa(i)+"].role", "第 "+strconv.Itoa(i)+" 条消息缺少 role")
		}
		if !validMessageRole[role] {
			return paramsFail("invalid_value", "messages["+strconv.Itoa(i)+"].role",
				"不支持的消息角色: "+message.Role)
		}
	}
	return nil
}

// methodNotAllowed 统一的 405（OpenAI 的客户端也会解析错误体，不回纯文本）。
func methodNotAllowed(w http.ResponseWriter) {
	w.Header().Set("Allow", "POST, GET, OPTIONS")
	writeErrorFull(w, http.StatusMethodNotAllowed, "", "", "方法不允许")
}

// modelItem 模型清单单条（OpenAI 的 model 对象 + 引擎扩展字段）。
func modelItem(id string, m hconfig.Model) map[string]any {
	return map[string]any{
		"id":       id,
		"object":   "model",
		"created":  modelsCreated,
		"owned_by": "selenode",
		"kind":     m.Kind,
		"slot":     m.Slot,
		"backend":  hconfig.BackendForSlot(m.Slot),
		"model":    m.Model,
	}
}

// ModelRetrieveHandler GET /agent/models/{id}（OpenAI 的模型检索）。
// 路径为空时退化成清单，避免 /agent/models/ 这种带尾斜杠的写法变成 404。
func ModelRetrieveHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		methodNotAllowed(w)
		return
	}
	name := strings.Trim(strings.TrimPrefix(r.URL.Path, "/agent/models/"), "/")
	if name == "" {
		ModelsHandler(w, r)
		return
	}
	models := runtime.Models()
	if m, ok := models[name]; ok {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(modelItem(name, m))
		return
	}
	writeErrorFull(w, http.StatusNotFound, "model_not_found", "model", "模型不存在: "+name)
}

// APINotFoundHandler /agent/* 的兜底：未知路径也回 JSON 形状的 404。
//
// 宿主把 "/" 挂给了前端静态资源，不显式兜住 /agent/ 的话，客户端打错路径会拿到
// 一页 HTML——解析失败的错误比 404 本身更难查。
func APINotFoundHandler(w http.ResponseWriter, r *http.Request) {
	writeErrorFull(w, http.StatusNotFound, "unknown_url", "",
		"未知的接口路径: "+r.Method+" "+r.URL.Path)
}

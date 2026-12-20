package httpapi

// prior.go 先验路由工具的唯一 HTTP 入口。
//
// 所有能力（asr / embed / abstract / spleeter / auto）统一 POST 同一端点，只通过
// JSON 请求体的 type 字段显式指定；返回统一 JSON 信封（ok/type/route/result/error），
// 错误也使用同一信封与标准错误码，禁止按能力拆分独立接口。

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"LunarSubsystem/SelenodeRuntime/host"
	"LunarSubsystem/SelenodeRuntime/priorirouting"
	"LunarSubsystem/SelenodeRuntime/runtime"
)

// priorInvokeFn 供单测替换 runtime.PriorInvoke。
var priorInvokeFn = runtime.PriorInvoke

func priorStatusForErrorCode(code string) int {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case priorirouting.ErrorCodeInvalidJSON,
		priorirouting.ErrorCodeInvalidRequest,
		priorirouting.ErrorCodeUnsupportedType,
		priorirouting.ErrorCodeCPUOnly,
		priorirouting.ErrorCodeLoRANotAvailable,
		priorirouting.ErrorCodeNgramNotApplicable,
		priorirouting.ErrorCodeAutoSignalMissing,
		priorirouting.ErrorCodeRouteUnrecognized,
		priorirouting.ErrorCodeRouteLowConfidence,
		priorirouting.ErrorCodeRouteOutputInvalid,
		priorirouting.ErrorCodeModalityAmbiguous:
		return http.StatusBadRequest
	case priorirouting.ErrorCodeImagePreprocess:
		return http.StatusUnprocessableEntity
	default:
		return http.StatusBadGateway
	}
}

func parsePriorRequestType(raw []byte) priorirouting.RequestType {
	var probe struct {
		Type priorirouting.RequestType `json:"type"`
	}
	_ = json.Unmarshal(raw, &probe)
	return probe.Type
}

func writePriorEnvelope(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func writePriorFallbackError(w http.ResponseWriter, status int, requested priorirouting.RequestType, code string, err error) {
	perr := priorirouting.NewProtocolError(code, "http", nil, err, nil, "%v", err)
	resp := priorirouting.ErrorResponse(requested, "", perr)
	if body, mErr := json.Marshal(resp); mErr == nil {
		writePriorEnvelope(w, status, string(body))
		return
	}
	writeEnvelopeFallback(w, status, code, err.Error())
}

func writeEnvelopeFallback(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":   false,
		"type": "",
		"route": map[string]any{
			"backend": "cpu",
		},
		"error": map[string]any{
			"code":    code,
			"message": message,
			"stage":   "http",
		},
		"elapsed_ms": 0,
	})
}

// PriorHandler 先验路由工具唯一统一入口（POST JSON，type 字段指定能力或 auto）。
func PriorHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writePriorFallbackError(w, http.StatusMethodNotAllowed, "", priorirouting.ErrorCodeInvalidRequest,
			errors.New("先验路由入口只接受 POST"))
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
	if err != nil {
		writePriorFallbackError(w, http.StatusBadRequest, "", priorirouting.ErrorCodeInvalidRequest,
			errors.New("读取请求体失败: "+err.Error()))
		return
	}
	out, callErr := priorInvokeFn(r.Context(), string(raw))
	if strings.TrimSpace(out) == "" {
		if callErr != nil {
			host.Warn(module, "先验路由调用失败: %v", callErr)
			writePriorFallbackError(w, http.StatusBadGateway, parsePriorRequestType(raw),
				priorirouting.ErrorCodeBackendUnavailable, callErr)
			return
		}
		writePriorFallbackError(w, http.StatusInternalServerError, parsePriorRequestType(raw),
			priorirouting.ErrorCodeInternal, errors.New("先验路由返回空响应"))
		return
	}
	// 统一信封：状态码按标准错误码映射，响应体始终是完整 JSON 信封。
	status := http.StatusOK
	var probe struct {
		OK    bool                     `json:"ok"`
		Error *priorirouting.ErrorInfo `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &probe); err != nil {
		host.Warn(module, "先验路由返回非 JSON 信封: %v", err)
		writePriorFallbackError(w, http.StatusBadGateway, parsePriorRequestType(raw),
			priorirouting.ErrorCodeInternal, errors.New("先验路由返回非 JSON 信封"))
		return
	}
	if !probe.OK {
		code := priorirouting.ErrorCodeInternal
		if probe.Error != nil && probe.Error.Code != "" {
			code = probe.Error.Code
		}
		status = priorStatusForErrorCode(code)
		if callErr != nil {
			host.Warn(module, "先验路由失败 [%s]: %v", code, callErr)
		}
	}
	writePriorEnvelope(w, status, out)
}

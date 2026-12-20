package priorirouting

import (
	"errors"
	"fmt"
	"strings"
)

// 统一 JSON 错误码：所有能力共用同一套标准错误结构。
const (
	ErrorCodeInvalidJSON        = "ERR_INVALID_JSON"
	ErrorCodeInvalidRequest     = "ERR_INVALID_REQUEST"
	ErrorCodeUnsupportedType    = "ERR_UNSUPPORTED_TYPE"
	ErrorCodeCPUOnly            = "ERR_CPU_ONLY"
	ErrorCodeLoRANotAvailable   = "ERR_LORA_NOT_AVAILABLE"
	ErrorCodeNgramNotApplicable = "ERR_NGRAM_NOT_APPLICABLE"
	ErrorCodeAutoSignalMissing  = "ERR_AUTO_SIGNAL_MISSING"
	ErrorCodeRouteUnrecognized  = "ERR_ROUTE_UNRECOGNIZED"
	ErrorCodeRouteLowConfidence = "ERR_ROUTE_LOW_CONFIDENCE"
	ErrorCodeRouteOutputInvalid = "ERR_ROUTE_OUTPUT_INVALID"
	ErrorCodeRouteBackend       = "ERR_ROUTE_BACKEND"
	ErrorCodeModalityAmbiguous  = "ERR_MODALITY_AMBIGUOUS"
	ErrorCodeImagePreprocess    = "ERR_IMAGE_PREPROCESS"
	ErrorCodeEmbedFailed        = "ERR_EMBED_FAILED"
	ErrorCodeASRFailed          = "ERR_ASR_FAILED"
	ErrorCodeAbstractFailed     = "ERR_ABSTRACT_FAILED"
	ErrorCodeSpleeterFailed     = "ERR_SPLEETER_FAILED"
	ErrorCodeReverseFailed      = "ERR_REVERSE_FAILED"
	ErrorCodeBackendUnavailable = "ERR_BACKEND_UNAVAILABLE"
	ErrorCodeInternal           = "ERR_INTERNAL"
)

// 哨兵错误：调用方可用 errors.Is 做协议级判断。
var (
	ErrInvalidJSON        = errors.New("请求不是合法 JSON")
	ErrInvalidRequest     = errors.New("先验路由请求无效")
	ErrUnsupportedType    = errors.New("先验路由不支持该 type")
	ErrCPUOnly            = errors.New("先验路由工具只允许 CPU 推理")
	ErrLoRANotAvailable   = errors.New("先验路由专项 LoRA 不可用")
	ErrNgramNotApplicable = errors.New("n-gram 先验机制不适用于该能力")
	ErrAutoSignalMissing  = errors.New("auto 路由缺少可判定的路由文本")
	ErrRouteUnrecognized  = errors.New("route 模块无法识别目标能力")
	ErrRouteLowConfidence = errors.New("route 模块置信度低于阈值")
	ErrRouteOutputInvalid = errors.New("route 模块输出不合法")
	ErrRouteBackend       = errors.New("route 模块推理失败")
	ErrModalityAmbiguous  = errors.New("embed 输入模态不明确")
	ErrImagePreprocess    = errors.New("图片预处理失败")
	ErrEmbedFailed        = errors.New("嵌入失败")
	ErrASRFailed          = errors.New("语音转写失败")
	ErrAbstractFailed     = errors.New("长文摘要失败")
	ErrSpleeterFailed     = errors.New("人声提取失败")
	ErrReverseFailed      = errors.New("嵌入向量反向理解失败")
	ErrBackendUnavailable = errors.New("先验路由工具未配置或引擎不可用")
)

// ErrorInfo 统一 JSON 响应中的标准错误对象。
type ErrorInfo struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Stage   string         `json:"stage,omitempty"`
	Details map[string]any `json:"details,omitempty"`
}

// ProtocolError 携带标准错误码、阶段与上下文的协议错误。
// Is 同时匹配 Sentinel 与 Cause 链，便于调用方做 errors.Is 判断。
type ProtocolError struct {
	Code     string
	Stage    string
	Message  string
	Details  map[string]any
	Sentinel error
	Cause    error
}

func (e *ProtocolError) Error() string {
	if e == nil {
		return ""
	}
	if e.Stage != "" {
		return fmt.Sprintf("[%s:%s] %s", e.Code, e.Stage, e.Message)
	}
	return fmt.Sprintf("[%s] %s", e.Code, e.Message)
}

func (e *ProtocolError) Unwrap() error { return e.Cause }

func (e *ProtocolError) Is(target error) bool {
	if e == nil {
		return false
	}
	if target == e.Sentinel && target != nil {
		return true
	}
	return errors.Is(e.Cause, target)
}

// NewProtocolError 构造一个标准协议错误。
func NewProtocolError(code, stage string, sentinel error, cause error, details map[string]any, format string, args ...any) *ProtocolError {
	return &ProtocolError{
		Code:     code,
		Stage:    stage,
		Message:  fmt.Sprintf(format, args...),
		Details:  details,
		Sentinel: sentinel,
		Cause:    cause,
	}
}

var sentinelErrorCodes = []struct {
	sentinel error
	code     string
}{
	{ErrInvalidJSON, ErrorCodeInvalidJSON},
	{ErrInvalidRequest, ErrorCodeInvalidRequest},
	{ErrUnsupportedType, ErrorCodeUnsupportedType},
	{ErrCPUOnly, ErrorCodeCPUOnly},
	{ErrLoRANotAvailable, ErrorCodeLoRANotAvailable},
	{ErrNgramNotApplicable, ErrorCodeNgramNotApplicable},
	{ErrAutoSignalMissing, ErrorCodeAutoSignalMissing},
	{ErrRouteUnrecognized, ErrorCodeRouteUnrecognized},
	{ErrRouteLowConfidence, ErrorCodeRouteLowConfidence},
	{ErrRouteOutputInvalid, ErrorCodeRouteOutputInvalid},
	{ErrRouteBackend, ErrorCodeRouteBackend},
	{ErrModalityAmbiguous, ErrorCodeModalityAmbiguous},
	{ErrImagePreprocess, ErrorCodeImagePreprocess},
	{ErrEmbedFailed, ErrorCodeEmbedFailed},
	{ErrASRFailed, ErrorCodeASRFailed},
	{ErrAbstractFailed, ErrorCodeAbstractFailed},
	{ErrSpleeterFailed, ErrorCodeSpleeterFailed},
	{ErrReverseFailed, ErrorCodeReverseFailed},
	{ErrBackendUnavailable, ErrorCodeBackendUnavailable},
}

// ErrorInfoOf 把任意 error 归一化为标准错误信息；未知错误统一归为 ERR_INTERNAL。
func ErrorInfoOf(err error) *ErrorInfo {
	if err == nil {
		return nil
	}
	var pe *ProtocolError
	if errors.As(err, &pe) && pe != nil {
		details := make(map[string]any, len(pe.Details))
		for k, v := range pe.Details {
			details[k] = v
		}
		if len(details) == 0 {
			details = nil
		}
		return &ErrorInfo{Code: pe.Code, Message: pe.Message, Stage: pe.Stage, Details: details}
	}
	for _, item := range sentinelErrorCodes {
		if errors.Is(err, item.sentinel) {
			return &ErrorInfo{Code: item.code, Message: err.Error()}
		}
	}
	return &ErrorInfo{Code: ErrorCodeInternal, Message: err.Error()}
}

// InvalidRequest 构造 ERR_INVALID_REQUEST 协议错误。
func InvalidRequest(stage, format string, args ...any) *ProtocolError {
	return NewProtocolError(ErrorCodeInvalidRequest, stage, ErrInvalidRequest, nil, nil, format, args...)
}

// ErrorResponse 构造服务入口之外的统一错误 JSON 信封（例如工具模型未配置）。
func ErrorResponse(requestedType RequestType, model string, err error) Response {
	info := ErrorInfoOf(err)
	if info == nil {
		info = &ErrorInfo{Code: ErrorCodeInternal, Message: "unknown error"}
	}
	t := strings.TrimSpace(string(requestedType))
	return Response{
		OK:            false,
		Type:          t,
		RequestedType: requestedType,
		Route:         RoutePlan{Model: model, Backend: "cpu"},
		Error:         info,
	}
}

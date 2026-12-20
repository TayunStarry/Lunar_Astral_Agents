package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
	"LunarSubsystem/SelenodeRuntime/priorirouting"
)

func stubPriorInvoke(t *testing.T, fn func(context.Context, string) (string, error)) {
	t.Helper()
	previous := priorInvokeFn
	t.Cleanup(func() { priorInvokeFn = previous })
	priorInvokeFn = fn
}

func TestPriorHandlerUnifiedEnvelopePassthrough(t *testing.T) {
	var got string
	stubPriorInvoke(t, func(_ context.Context, raw string) (string, error) {
		got = raw
		return `{"ok":true,"type":"abstract","requested_type":"abstract","route":{"modules":["core","adapter.abstract","tool.ngram"],"lora":"pr08v2-abstract-r16","ngram":true,"backend":"cpu"},"result":{"strategy":"lossy_window_topk","text":"摘要"}}`, nil
	})
	body := `{"type":"abstract","input":{"texts":["南京今天多云转晴。适合户外散步。"]},"params":{"query":"南京天气"}}`
	req := httptest.NewRequest(http.MethodPost, "/agent/tools/prior-routing", strings.NewReader(body))
	rec := httptest.NewRecorder()
	PriorHandler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got != body {
		t.Fatalf("handler 应原样传递统一 JSON，实际 %q", got)
	}
	if !strings.Contains(rec.Body.String(), `"type":"abstract"`) || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("响应未透传统一信封: %s", rec.Body.String())
	}
}

func TestPriorHandlerErrorEnvelopeAndStatusMapping(t *testing.T) {
	cases := []struct {
		name       string
		envelope   string
		callErr    error
		wantStatus int
		wantCode   string
	}{
		{
			name:       "旧 task 字段协议错误",
			envelope:   `{"ok":false,"type":"","requested_type":"","route":{"backend":"cpu"},"error":{"code":"ERR_INVALID_REQUEST","message":"unknown field task"}}`,
			wantStatus: http.StatusBadRequest,
			wantCode:   priorirouting.ErrorCodeInvalidRequest,
		},
		{
			name:       "auto 无法识别",
			envelope:   `{"ok":false,"type":"auto","requested_type":"auto","route":{"backend":"cpu"},"error":{"code":"ERR_ROUTE_UNRECOGNIZED","message":"无法识别"}}`,
			wantStatus: http.StatusBadRequest,
			wantCode:   priorirouting.ErrorCodeRouteUnrecognized,
		},
		{
			name:       "图片预处理失败",
			envelope:   `{"ok":false,"type":"embed","requested_type":"embed","route":{"backend":"cpu"},"error":{"code":"ERR_IMAGE_PREPROCESS","message":"ffmpeg failed"}}`,
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   priorirouting.ErrorCodeImagePreprocess,
		},
		{
			name:       "后端不可用",
			envelope:   `{"ok":false,"type":"asr","requested_type":"asr","route":{"backend":"cpu"},"error":{"code":"ERR_ASR_FAILED","message":"engine down"}}`,
			wantStatus: http.StatusBadGateway,
			wantCode:   priorirouting.ErrorCodeASRFailed,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubPriorInvoke(t, func(context.Context, string) (string, error) {
				return tc.envelope, nil
			})
			req := httptest.NewRequest(http.MethodPost, "/agent/tools/prior-routing", strings.NewReader(`{}`))
			rec := httptest.NewRecorder()
			PriorHandler(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status=%d want %d body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), `"ok":false`) || !strings.Contains(rec.Body.String(), tc.wantCode) {
				t.Fatalf("错误信封异常: %s", rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
				t.Fatalf("Content-Type=%q", ct)
			}
		})
	}
}

func TestPriorHandlerFallbackEnvelope(t *testing.T) {
	// 工具模型未配置 / 调用失败且无响应体：返回 502 + 统一错误信封，保留 requested_type。
	stubPriorInvoke(t, func(context.Context, string) (string, error) {
		return "", errors.New("tool model unavailable")
	})
	req := httptest.NewRequest(http.MethodPost, "/agent/tools/prior-routing", strings.NewReader(`{"type":"auto","input":{"text":"x"}}`))
	rec := httptest.NewRecorder()
	PriorHandler(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"ok":false`) || !strings.Contains(body, priorirouting.ErrorCodeBackendUnavailable) || !strings.Contains(body, `"requested_type":"auto"`) {
		t.Fatalf("fallback 信封异常: %s", body)
	}

	// 非 JSON 响应体同样收敛到标准错误信封。
	stubPriorInvoke(t, func(context.Context, string) (string, error) {
		return "<html>bad gateway</html>", nil
	})
	req = httptest.NewRequest(http.MethodPost, "/agent/tools/prior-routing", strings.NewReader(`{"type":"embed","input":{"text":"x"}}`))
	rec = httptest.NewRecorder()
	PriorHandler(rec, req)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), priorirouting.ErrorCodeInternal) {
		t.Fatalf("非 JSON 响应兜底异常: %d %s", rec.Code, rec.Body.String())
	}

	// 只接受 POST。
	req = httptest.NewRequest(http.MethodGet, "/agent/tools/prior-routing", nil)
	rec = httptest.NewRecorder()
	PriorHandler(rec, req)
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("GET 应 405 + Allow: %d %q", rec.Code, rec.Header().Get("Allow"))
	}
	if !strings.Contains(rec.Body.String(), `"ok":false`) {
		t.Fatalf("405 也应返回统一信封: %s", rec.Body.String())
	}
}

func TestToolKindAllowedByEmbeddingAndTranscriptionValidation(t *testing.T) {
	stubModels(t, map[string]hconfig.Model{
		"priori_routing": {ID: "priori_routing", Kind: "tool"},
	})
	// 嵌入：通过 kind 校验后因单测未初始化引擎而返回 503，而不是 404 类型拒绝。
	req := httptest.NewRequest(http.MethodPost, "/agent/embeddings", strings.NewReader(`{"model":"priori_routing","input":"hi"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	EmbeddingHandler(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("tool 嵌入应通过类型校验并进入引擎调用，实际 %d: %s", rec.Code, rec.Body.String())
	}
	// 转写：通过 kind 校验后因未初始化返回 502，同样不是 404。
	req = httptest.NewRequest(http.MethodPost, "/agent/audio/transcriptions", strings.NewReader(`{"model":"priori_routing","audio_b64":"AA==","format":"wav"}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	TranscriptionsHandler(rec, req)
	if rec.Code == http.StatusNotFound {
		t.Fatalf("tool 转写不应被类型校验拒绝: %s", rec.Body.String())
	}
}
package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
)

func TestPriorHandlerParametricInvoke(t *testing.T) {
	previous := priorInvokeFn
	t.Cleanup(func() { priorInvokeFn = previous })
	var got string
	priorInvokeFn = func(_ context.Context, raw string) (string, error) {
		got = raw
		return `{"ok":true,"task":"search_route","result":{"pipeline":"weather"}}`, nil
	}
	body := `{"task":"search_route","input":{"query":"南京今天天气"},"params":{"use_model":false}}`
	req := httptest.NewRequest(http.MethodPost, "/agent/tools/prior-routing", strings.NewReader(body))
	rec := httptest.NewRecorder()
	PriorHandler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got != body {
		t.Fatalf("handler 应原样传递参数化 JSON，实际 %q", got)
	}
	if !strings.Contains(rec.Body.String(), `"search_route"`) {
		t.Fatalf("响应未透传: %s", rec.Body.String())
	}
}

func TestPriorHandlerRejectsMissingTask(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/agent/tools/prior-routing", strings.NewReader(`{"input":{}}`))
	rec := httptest.NewRecorder()
	PriorHandler(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("缺 task 应 400，实际 %d: %s", rec.Code, rec.Body.String())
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
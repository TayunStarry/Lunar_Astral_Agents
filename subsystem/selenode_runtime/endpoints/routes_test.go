package endpoints

// routes_test.go 对外面只有 /agent/*：OpenAI 的协议形态由这些路径承载，
// 不再另开 /v1 前缀。
//
// 第三方把 base_url 设成 http://host:port/agent 就能直接接入（SDK 会自己拼
// /chat/completions）。缺端点或误留 /v1 前缀，客户端只会看到一个 404/HTML，
// 很难排查，所以这里把两条都钉住。

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"LunarSubsystem/SelenodeRuntime/httpapi"
)

// funcPointer 取处理器的代码地址，用于判断两条路径是否挂在同一个函数上。
func funcPointer(handler http.HandlerFunc) uintptr {
	return reflect.ValueOf(handler).Pointer()
}

// TestAgentEndpoints OpenAI 协议面的全部能力都挂在 /agent/* 下，且处理器非空。
func TestAgentEndpoints(t *testing.T) {
	want := []string{
		"/agent/chat/completions",
		"/agent/completions",
		"/agent/embeddings",
		"/agent/models",
		"/agent/models/",
		"/agent/audio/transcriptions",
		"/agent/images/generations",
		"/agent/videos/generations",
	}
	registered := make(map[string]Route, len(Routes))
	for _, route := range Routes {
		registered[route.Path] = route
	}
	for _, path := range want {
		route, ok := registered[path]
		if !ok {
			t.Fatalf("缺少端点: %s", path)
		}
		if route.Handler == nil {
			t.Fatalf("%s 没有处理器", path)
		}
	}
}

// TestNoV1Prefix 不再提供 /v1 前缀：同一条能力有第二份地址就会有两套行为要维护。
func TestNoV1Prefix(t *testing.T) {
	for _, route := range Routes {
		if route.Path == "/v1" || strings.HasPrefix(route.Path, "/v1/") {
			t.Fatalf("/v1 前缀应已移除，仍有: %s", route.Path)
		}
	}
}

// TestAgentFallbackIsJSON404 未知 /agent/* 走 JSON 404，不能落到静态前端。
func TestAgentFallbackIsJSON404(t *testing.T) {
	var fallback http.HandlerFunc
	for _, route := range Routes {
		if route.Path == "/agent/" {
			fallback = route.Handler
		}
	}
	if fallback == nil {
		t.Fatal("缺少 /agent/ 兜底处理器")
	}
	if funcPointer(fallback) != funcPointer(httpapi.APINotFoundHandler) {
		t.Fatal("/agent/ 应挂 httpapi.APINotFoundHandler")
	}
}

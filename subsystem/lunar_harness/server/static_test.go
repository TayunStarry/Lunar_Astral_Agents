package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestDesktopEntryRouting 校验桌面 / 移动入口判定：
// 仅本机 WebView 携带进程令牌的 http 请求可进入桌面端，其余一律跳转移动端。
func TestDesktopEntryRouting(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	handler := desktopEntryOnly(next)

	cases := []struct {
		name       string
		path       string
		https      bool
		wantStatus int
	}{
		{"无令牌入口跳转移动端", "/", false, http.StatusFound},
		{"带令牌入口进入桌面端", DesktopEntryPath(), false, http.StatusNoContent},
		{"HTTPS 桥接即使带令牌也跳转移动端", DesktopEntryPath(), true, http.StatusFound},
		{"index.html 无令牌跳转移动端", "/index.html", false, http.StatusFound},
		{"静态资源不受入口判定影响", "/js/app.js", false, http.StatusNoContent},
		{"错误令牌跳转移动端", "/?ui=desktop&token=wrong", false, http.StatusFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			if tc.https {
				req.Header.Set("X-Forwarded-Proto", "https")
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("状态码 = %d，期望 %d", rec.Code, tc.wantStatus)
			}
			if tc.wantStatus == http.StatusFound && rec.Header().Get("Location") != MobilePrefix {
				t.Fatalf("跳转目标 = %q，期望 %q", rec.Header().Get("Location"), MobilePrefix)
			}
		})
	}
}

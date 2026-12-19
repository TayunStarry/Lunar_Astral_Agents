package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testApp(t *testing.T) *App {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "Lunar_Harness.exe"), []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "local_data", "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "local_data", "config", "secret.yaml"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := ensureManagerConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	app, err := newApp(root, cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	app.port = 1
	return app
}

func TestTreeRootAndTraversal(t *testing.T) {
	app := testApp(t)
	for _, tc := range []struct {
		path string
		code int
	}{
		{".", http.StatusOK},
		{"local_data", http.StatusOK},
		{"../", http.StatusBadRequest},
		{"/etc", http.StatusBadRequest},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/tree?path="+tc.path, nil)
		app.handleTree(rec, req)
		if rec.Code != tc.code {
			t.Fatalf("path=%q 状态码=%d，期望 %d（%s）", tc.path, rec.Code, tc.code, rec.Body.String())
		}
	}
	rec := httptest.NewRecorder()
	app.handleTree(rec, httptest.NewRequest(http.MethodGet, "/api/tree?path=.", nil))
	var body struct {
		Entries []treeEntryDTO `json:"entries"`
		Parent  string         `json:"parent"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range body.Entries {
		if e.Path == "Lunar_Harness.exe" && e.Kind == "file" {
			found = true
		}
		if e.Path == "local_data/config" {
			t.Fatal("配置目录不应出现在打包选择器中")
		}
	}
	if !found {
		t.Fatalf("根目录缺少主程序: %+v", body.Entries)
	}
	if body.Parent != "" {
		t.Fatalf("根目录的 parent 应为空，实际 %q", body.Parent)
	}
}

func TestBuildMetaUsesEmptyArrays(t *testing.T) {
	app := testApp(t)
	rec := httptest.NewRecorder()
	app.handleBuildMeta(rec, httptest.NewRequest(http.MethodGet, "/api/build/meta", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 %d: %s", rec.Code, rec.Body.String())
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"bases", "history", "groups", "presets"} {
		if string(raw[key]) == "null" {
			t.Fatalf("%s 不能是 null，前端会按数组读取", key)
		}
	}
	var presets []presetDTO
	if err := json.Unmarshal(raw["presets"], &presets); err != nil {
		t.Fatal(err)
	}
	for _, p := range presets {
		if p.Items == nil {
			t.Fatalf("预设 %s 的 items 不能是 null", p.ID)
		}
	}
}

func TestAppearanceRoundTrip(t *testing.T) {
	root := t.TempDir()
	want := Appearance{Theme: "dark", Background: "preset:ink", OnboardingDone: true}
	if err := saveAppearance(root, want); err != nil {
		t.Fatal(err)
	}
	got := loadAppearance(root)
	if got.Theme != "dark" || got.Background != "preset:ink" || !got.OnboardingDone {
		t.Fatalf("外观未正确读回: %+v", got)
	}
	if err := saveAppearance(root, Appearance{Theme: "bogus", Background: "custom:../x.png"}); err != nil {
		t.Fatal(err)
	}
	got = loadAppearance(root)
	if got.Theme != "system" || got.Background != "none" {
		t.Fatalf("非法外观未被纠正: %+v", got)
	}
}

func TestQuitDefaultsToNoRelaunch(t *testing.T) {
	app := testApp(t)
	if app.relaunchRequested() {
		t.Fatal("应用初始化后不应默认请求启动主程序")
	}
	rec := httptest.NewRecorder()
	app.handleQuit(rec, httptest.NewRequest(http.MethodPost, "/api/app/quit", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 %d: %s", rec.Code, rec.Body.String())
	}
	select {
	case <-app.quitCh:
	default:
		t.Fatal("退出请求应关闭 quitCh")
	}
	if app.relaunchRequested() {
		t.Fatal("默认退出（包括关闭窗口）不应启动主程序")
	}

	app2 := testApp(t)
	rec = httptest.NewRecorder()
	app2.handleQuit(rec, httptest.NewRequest(http.MethodPost, "/api/app/quit", strings.NewReader(`{"relaunch":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 %d: %s", rec.Code, rec.Body.String())
	}
	if !app2.relaunchRequested() {
		t.Fatal("用户显式勾选退出后启动主程序时应记录请求")
	}
}

func TestEmbeddedLicenseRoute(t *testing.T) {
	app := testApp(t)
	mux := http.NewServeMux()
	app.routes(mux)
	handler := app.security(mux)
	for _, name := range []string{"LICENSE", "PROVENANCE.md", "libwebp.LICENSE.txt"} {
		req := httptest.NewRequest(http.MethodGet, "/licenses/"+name, nil)
		req.Host = "127.0.0.1:1"
		req.AddCookie(&http.Cookie{Name: "lunar_lvm", Value: app.sessionToken()})
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Fatalf("内嵌许可证 %s 未随版本管理器提供: code=%d len=%d", name, rec.Code, rec.Body.Len())
		}
	}
}

func TestSecurityMiddleware(t *testing.T) {
	app := testApp(t)
	app.port = 12345
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	handler := app.security(next)

	cases := []struct {
		name   string
		host   string
		origin string
		token  string
		want   int
	}{
		{"缺令牌", "127.0.0.1:12345", "", "", http.StatusUnauthorized},
		{"错误令牌", "127.0.0.1:12345", "", "bad", http.StatusUnauthorized},
		{"正确令牌", "127.0.0.1:12345", "", app.sessionToken(), http.StatusOK},
		{"跨站来源", "127.0.0.1:12345", "https://evil.example", app.sessionToken(), http.StatusForbidden},
		{"错误主机", "evil.example", "", app.sessionToken(), http.StatusForbidden},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/api/bootstrap", nil)
		req.Host = tc.host
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		if tc.token != "" {
			req.Header.Set("X-Lunar-Token", tc.token)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s: 状态码 %d，期望 %d", tc.name, rec.Code, tc.want)
		}
	}
}

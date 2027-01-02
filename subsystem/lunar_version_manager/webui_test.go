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
	if err := os.WriteFile(filepath.Join(root, "Lunar_ArtStudio.exe"), []byte("stub"), 0o644); err != nil {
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
	app, err := newApp(root, cfg)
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
	artFound := false
	for _, e := range body.Entries {
		if e.Path == "Lunar_Harness.exe" && e.Kind == "file" {
			found = true
		}
		if e.Path == "Lunar_ArtStudio.exe" && e.Kind == "file" && e.Group == "art_studio" {
			artFound = true
		}
		if e.Path == "local_data/config" {
			t.Fatal("配置目录不应出现在打包选择器中")
		}
	}
	if !found {
		t.Fatalf("根目录缺少主程序: %+v", body.Entries)
	}
	if !artFound {
		t.Fatalf("根目录缺少艺术工坊或分组错误: %+v", body.Entries)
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

func TestQuitClosesChannel(t *testing.T) {
	app := testApp(t)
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

func TestEmbeddedLicensesAPI(t *testing.T) {
	app := testApp(t)
	mux := http.NewServeMux()
	app.routes(mux)
	handler := app.security(mux)
	do := func(target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Host = "127.0.0.1:1"
		req.Header.Set("X-Lunar-Token", app.sessionToken())
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	listRec := do("/api/licenses")
	if listRec.Code != http.StatusOK {
		t.Fatalf("许可证清单接口状态码 %d: %s", listRec.Code, listRec.Body.String())
	}
	var list struct {
		Files []licenseItemDTO `json:"files"`
		Count int              `json:"count"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &list); err != nil {
		t.Fatalf("解析许可证清单失败: %v", err)
	}
	if list.Count < 24 || len(list.Files) != list.Count {
		t.Fatalf("许可证清单数量不符: count=%d len=%d", list.Count, len(list.Files))
	}
	if len(list.Files) < 3 || list.Files[0].Name != "LICENSE" || list.Files[0].Group != "project" || !list.Files[0].Markdown {
		t.Fatalf("许可证清单排序/元数据不符: %+v", list.Files[:min(3, len(list.Files))])
	}
	if list.Files[1].Name != "PROVENANCE.md" || list.Files[1].Group != "provenance" {
		t.Fatalf("PROVENANCE.md 应紧随 LICENSE: %+v", list.Files[1])
	}
	seen := map[string]bool{}
	for _, item := range list.Files {
		seen[item.Name] = true
		if item.Title == "" && item.Group != "third_party" {
			t.Fatalf("项目许可证缺少展示标题: %+v", item)
		}
	}
	for _, name := range []string{"LICENSE", "PROVENANCE.md", "libwebp.LICENSE.txt"} {
		if !seen[name] {
			t.Fatalf("许可证清单缺少 %s", name)
		}
	}

	licenseRec := do("/api/licenses/LICENSE")
	if licenseRec.Code != http.StatusOK {
		t.Fatalf("LICENSE 内容接口状态码 %d: %s", licenseRec.Code, licenseRec.Body.String())
	}
	var content licenseContentDTO
	if err := json.Unmarshal(licenseRec.Body.Bytes(), &content); err != nil {
		t.Fatalf("解析 LICENSE 内容失败: %v", err)
	}
	if !content.Markdown || !strings.Contains(content.Content, "Lunar Astral Agents Non-Commercial License") {
		t.Fatalf("LICENSE 内容/格式不符: markdown=%v len=%d", content.Markdown, len(content.Content))
	}

	provenanceRec := do("/api/licenses/PROVENANCE.md")
	if provenanceRec.Code != http.StatusOK || !strings.Contains(provenanceRec.Body.String(), "第三方代码与许可证归属") {
		t.Fatalf("PROVENANCE.md 内容接口未返回正文: code=%d", provenanceRec.Code)
	}
	plainRec := do("/api/licenses/libwebp.LICENSE.txt")
	var plain licenseContentDTO
	if plainRec.Code != http.StatusOK || json.Unmarshal(plainRec.Body.Bytes(), &plain) != nil {
		t.Fatalf("第三方许可证内容接口失败: code=%d", plainRec.Code)
	}
	if plain.Markdown || len(plain.Content) == 0 {
		t.Fatalf("第三方 txt 许可证应为纯文本: markdown=%v len=%d", plain.Markdown, len(plain.Content))
	}

	if rec := do("/api/licenses/not-exist.txt"); rec.Code != http.StatusNotFound {
		t.Fatalf("不存在的许可证应返回 404，实际 %d", rec.Code)
	}
	if rec := do("/licenses/not-exist.txt"); rec.Code != http.StatusNotFound && rec.Code != http.StatusForbidden {
		t.Fatalf("静态许可证路由对不存在文件的状态码异常: %d", rec.Code)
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

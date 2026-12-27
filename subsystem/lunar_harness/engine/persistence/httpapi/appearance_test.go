package httpapi

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	assets "LunarSubsystem/AssetsEmbed"
	"LunarSubsystem/LunarHarness/engine/config"
)

func withTempConfigDir(t *testing.T) {
	t.Helper()
	old := config.LocalDir
	config.LocalDir = t.TempDir()
	t.Cleanup(func() { config.LocalDir = old })
}

// TestPresetBackgroundHandlerServesEmbeddedPreset 守住前缀子树路由下的取名校验与内嵌字节输出。
func TestPresetBackgroundHandlerServesEmbeddedPreset(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc(presetBackgroundPrefix, PresetBackgroundHandler)

	want, err := assets.ReadBackgroundPreset("tree-water.webp")
	if err != nil {
		t.Fatalf("读取内嵌预设失败: %v", err)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/backgrounds/preset/tree-water.webp", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "image/webp" {
		t.Fatalf("Content-Type = %q，期望 image/webp", got)
	}
	if !bytes.Equal(rec.Body.Bytes(), want) {
		t.Fatal("返回字节与内嵌预设不一致")
	}

	for _, path := range []string{
		"/backgrounds/preset/",
		"/backgrounds/preset/not-exist.webp",
		"/backgrounds/preset/tree-water.webp/extra",
		"/backgrounds/preset/../tree-water.webp",
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMovedPermanently && rec.Code != http.StatusTemporaryRedirect {
			t.Fatalf("非法路径 %q 状态码 = %d，期望 404 或路径规整重定向", path, rec.Code)
		}
	}
}

func TestBackgroundRequestName(t *testing.T) {
	cases := []struct {
		path string
		want string
	}{
		{"/backgrounds/preset/tree-water.webp", "tree-water.webp"},
		{"/backgrounds/preset/", ""},
		{"/backgrounds/preset/a/b.png", ""},
		{"/backgrounds/preset/a\\b.png", ""},
		{"/other/tree-water.webp", ""},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		if got := backgroundRequestName(req, presetBackgroundPrefix); got != tc.want {
			t.Fatalf("backgroundRequestName(%q) = %q，期望 %q", tc.path, got, tc.want)
		}
	}
}

// TestBackgroundUploadPreservesBytes 守住上传流回退：落盘字节必须与上传字节完全一致，
// 并能通过前缀路由原样取回。
func TestBackgroundUploadPreservesBytes(t *testing.T) {
	withTempConfigDir(t)

	// 构造带 PNG 魔数且超过 512 字节的样本，覆盖“先预读 512 字节再拷贝”路径。
	payload := make([]byte, 1024)
	copy(payload, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	for i := 8; i < len(payload); i++ {
		payload[i] = byte(i)
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "background.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/appearance", AppearanceHandler)
	mux.HandleFunc("/appearance/background/upload", BackgroundUploadHandler)
	mux.HandleFunc(customBackgroundPrefix, CustomBackgroundHandler)

	req := httptest.NewRequest(http.MethodPost, "/appearance/background/upload", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("上传状态码 = %d，body=%s", rec.Code, rec.Body.String())
	}
	var dto Appearance
	if err := json.Unmarshal(rec.Body.Bytes(), &dto); err != nil {
		t.Fatalf("解析外观响应失败: %v", err)
	}
	if dto.Custom == nil || dto.Custom.Name == "" {
		t.Fatalf("上传响应缺少 custom: %s", rec.Body.String())
	}
	if dto.Background != "custom:"+dto.Custom.Name {
		t.Fatalf("background = %q，期望 custom:%s", dto.Background, dto.Custom.Name)
	}
	disk, err := os.ReadFile(filepath.Join(backgroundsDir(), dto.Custom.Name))
	if err != nil {
		t.Fatalf("读取导入文件失败: %v", err)
	}
	if !bytes.Equal(disk, payload) {
		t.Fatalf("落盘字节长度 = %d（原 %d），内容不一致（疑似缺失预读的文件头）", len(disk), len(payload))
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, customBackgroundPrefix+dto.Custom.Name, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("自定义背景 GET 状态码 = %d", rec.Code)
	}
	if !bytes.Equal(rec.Body.Bytes(), payload) {
		t.Fatal("自定义背景 GET 字节与上传不一致")
	}
	if got := rec.Header().Get("Content-Type"); got != "image/png" {
		t.Fatalf("自定义背景 Content-Type = %q，期望 image/png", got)
	}

	// 越界名不得读到目录外文件
	for _, path := range []string{
		customBackgroundPrefix + "a/b.png",
		customBackgroundPrefix + "..%2Fappearance.json",
		customBackgroundPrefix,
	} {
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code == http.StatusOK {
			t.Fatalf("非法自定义背景路径 %q 不应返回 200", path)
		}
	}
}

func TestAppearanceSelectPresetAndResolveURL(t *testing.T) {
	withTempConfigDir(t)

	req := httptest.NewRequest(http.MethodPost, "/appearance", bytes.NewBufferString(`{"background":"preset:moonsea"}`))
	rec := httptest.NewRecorder()
	AppearanceHandler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("选择预设状态码 = %d, body=%s", rec.Code, rec.Body.String())
	}
	var dto Appearance
	if err := json.Unmarshal(rec.Body.Bytes(), &dto); err != nil {
		t.Fatal(err)
	}
	if dto.Background != "preset:moonsea" || dto.URL != "/backgrounds/preset/moonsea.webp" {
		t.Fatalf("外观回执异常: %+v", dto)
	}
	if len(dto.Presets) == 0 {
		t.Fatal("预设清单为空")
	}
}
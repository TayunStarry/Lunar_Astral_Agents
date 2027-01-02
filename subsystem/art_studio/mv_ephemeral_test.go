package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func personaFixtureProfile(id, name, fullName, source, summary, appearance, outfit, outfitChibi string) map[string]any {
	preset := source != "custom"
	look := strings.TrimSpace(appearance) + "。" + strings.TrimSpace(outfit)
	lookChibi := strings.TrimSpace(appearance) + "。" + strings.TrimSpace(outfitChibi)
	group := name + "，" + look
	groupChibi := name + "，" + lookChibi
	return map[string]any{
		"id": id, "name": name, "fullName": fullName, "aliases": []string{name, strings.TrimSuffix(fullName, "）")},
		"summary": summary, "appearance": appearance, "outfit": outfit, "outfitChibi": outfitChibi,
		"gender": "女", "source": source, "preset": preset,
		"look": look, "lookChibi": lookChibi, "group": group, "groupChibi": groupChibi,
		"formats": map[string]any{"look": look, "chibi": lookChibi, "group": group, "group-chibi": groupChibi},
	}
}

func personasHostResponse(custom ...map[string]any) map[string]any {
	presets := []map[string]any{
		personaFixtureProfile("lunar", "月华", "月华", "builtin", "黑长直 · 深红瞳 · 黑色哥特", "黑色超长直发，深红色眼睛", "黑色哥特萝莉风长裙", "纯黑色洛丽塔连衣裙"),
		personaFixtureProfile("crystal", "琉璃", "琉璃", "builtin", "银白卷发 · 蓝紫瞳 · 星空白裙", "银白色长卷发，蓝紫色眼睛", "象牙白吊带长裙", "象牙白吊带连衣裙"),
		personaFixtureProfile("yutong", "语瞳", "语瞳（瞳瞳）", "builtin", "粉卷发 · 蓝紫瞳 · 樱花洛丽塔", "淡粉色长卷发，蓝紫色眼睛", "樱花粉与冰蓝渐变的洛丽塔蓬蓬裙", "樱花粉与冰蓝渐变的连衣裙"),
		personaFixtureProfile("generic-female", "通用-女", "通用-女", "generic", "通用基础 · 少女底板", "苗条匀称的少女体型", "穿着简洁得体的日常服装", "穿着与全尺寸风格一致的简洁日常服装"),
		personaFixtureProfile("generic-male", "通用-男", "通用-男", "generic", "通用基础 · 少年底板", "清瘦匀称的少年体型", "穿着简洁得体的日常服装", "穿着与全尺寸风格一致的简洁日常服装"),
	}
	personas := append([]map[string]any{}, presets...)
	personas = append(personas, custom...)
	return map[string]any{
		"ok":           true,
		"source":       "assets_embed:prompts/personas.md",
		"customSource": "local_data/database/db/character.db#painter_characters",
		"personas":     personas,
		"presetCount":  5,
		"builtinCount": 3,
		"genericCount": 2,
		"customCount":  len(custom),
	}
}

func TestLoadPersonasFromHostLibrary(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		writeJSON(w, http.StatusOK, personasHostResponse())
	}))
	defer srv.Close()
	app := &App{Root: t.TempDir(), HarnessURL: srv.URL}
	app.Upstream = NewUpstream(app)
	resp, err := app.loadPersonas(context.Background())
	if err != nil {
		t.Fatalf("读取宿主统一人设库失败：%v", err)
	}
	if gotPath != "/personas" {
		t.Fatalf("应代理宿主 GET /personas，实际 %q", gotPath)
	}
	if !resp.OK || resp.Source != "assets_embed:prompts/personas.md" {
		t.Fatalf("人设库响应元信息异常：%+v", resp)
	}
	if len(resp.Personas) != 5 || resp.PresetCount != 5 || resp.BuiltinCount != 3 || resp.GenericCount != 2 || resp.CustomCount != 0 {
		t.Fatalf("默认应包含 3 内置 + 2 通用基础，实际：%+v", resp)
	}
	want := []struct{ id, name, source string }{
		{"lunar", "月华", "builtin"},
		{"crystal", "琉璃", "builtin"},
		{"yutong", "语瞳", "builtin"},
		{"generic-female", "通用-女", "generic"},
		{"generic-male", "通用-男", "generic"},
	}
	for i, w := range want {
		p := resp.Personas[i]
		if p.ID != w.id || p.Name != w.name || p.Source != w.source {
			t.Fatalf("第 %d 个人设应为 %s/%s/%s，实际 %+v", i, w.id, w.name, w.source, p)
		}
		if strings.TrimSpace(p.Look) == "" || strings.TrimSpace(p.LookChibi) == "" || strings.TrimSpace(p.Group) == "" {
			t.Fatalf("人设 %s 缺少按格式渲染的外观：%+v", w.name, p)
		}
		if len(p.Formats) == 0 || p.Formats["look"] == "" || p.Formats["group-chibi"] == "" {
			t.Fatalf("人设 %s 缺少 formats 全量格式：%+v", w.name, p)
		}
	}
	if resp.Personas[2].FullName != "语瞳（瞳瞳）" {
		t.Fatalf("语瞳应保留全名与别名：%+v", resp.Personas[2])
	}
}

func TestPersonasHTTP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, personasHostResponse())
	}))
	defer srv.Close()
	app := &App{Root: t.TempDir(), HarnessURL: srv.URL}
	app.Upstream = NewUpstream(app)
	req := httptest.NewRequest(http.MethodGet, "/api/personas", nil)
	rec := httptest.NewRecorder()
	app.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/personas 状态码=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload PersonaListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.OK || len(payload.Personas) != 5 || payload.Personas[2].Name != "语瞳" {
		t.Fatalf("人设库响应异常：%+v", payload)
	}
}

func TestPersonasProxyHostCustomCharacters(t *testing.T) {
	var gotMethod, gotPath string
	custom := personaFixtureProfile("custom:星野", "星野", "星野", "custom", "自定义角色 · 女", "银灰短发，琥珀色眼瞳。", "深蓝星图斗篷。", "Q版短斗篷。")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		if r.URL.Path != "/personas" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, personasHostResponse(custom))
	}))
	defer srv.Close()
	app := &App{Root: t.TempDir(), HarnessURL: srv.URL}
	app.Upstream = NewUpstream(app)
	req := httptest.NewRequest(http.MethodGet, "/api/personas", nil)
	rec := httptest.NewRecorder()
	app.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/personas 状态码=%d body=%s", rec.Code, rec.Body.String())
	}
	if gotMethod != http.MethodGet || gotPath != "/personas" {
		t.Fatalf("应代理宿主 GET /personas，实际 %s %s", gotMethod, gotPath)
	}
	var payload PersonaListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.OK || payload.PresetCount != 5 || payload.CustomCount != 1 || len(payload.Personas) != 6 {
		t.Fatalf("应返回 5 位预设（内置+通用基础）+ 1 位自定义，实际：%+v", payload)
	}
	got := payload.Personas[5]
	if got.ID != "custom:星野" || got.Name != "星野" || got.Source != "custom" || got.Preset {
		t.Fatalf("自定义角色元数据错误：%+v", got)
	}
	if got.Appearance != "银灰短发，琥珀色眼瞳。" || got.Outfit != "深蓝星图斗篷。" || got.OutfitChibi != "Q版短斗篷。" || got.Gender != "女" {
		t.Fatalf("自定义角色外观/服装未正确映射：%+v", got)
	}
	if got.Look != "银灰短发，琥珀色眼瞳。。深蓝星图斗篷。" || got.Formats["group-chibi"] == "" {
		t.Fatalf("自定义角色格式渲染结果缺失：%+v", got)
	}
	if payload.CustomSource != "local_data/database/db/character.db#painter_characters" || payload.CustomError != "" {
		t.Fatalf("自定义角色来源或错误字段异常：%+v", payload)
	}
}

func TestPersonasHostUnavailableReturnsBadGateway(t *testing.T) {
	app := &App{Root: t.TempDir(), HarnessURL: "http://127.0.0.1:1"}
	app.Upstream = NewUpstream(app)
	req := httptest.NewRequest(http.MethodGet, "/api/personas", nil)
	rec := httptest.NewRecorder()
	app.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("宿主不可用时返回 502，实际状态码=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "统一人设库") {
		t.Fatalf("应返回明确错误提示：%s", rec.Body.String())
	}
}

func tinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 5, 3))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type mockImageUpstream struct {
	mu       sync.Mutex
	requests []map[string]any
}

func (m *mockImageUpstream) handler(t *testing.T, dataRoot string, pngBytes []byte) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/agent/models":
			writeJSON(w, http.StatusOK, map[string]any{"data": []any{}})
			return
		case "/art/api/tasks":
			writeJSON(w, http.StatusOK, map[string]any{"tasks": []any{}})
			return
		case "/agent/images/generations":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				writeJSONError(w, http.StatusBadRequest, err.Error())
				return
			}
			m.mu.Lock()
			m.requests = append(m.requests, body)
			m.mu.Unlock()
			if body["response_format"] == "b64_json" {
				writeJSON(w, http.StatusOK, map[string]any{
					"data": []any{map[string]any{"b64_json": base64.StdEncoding.EncodeToString(pngBytes)}},
				})
				return
			}
			// 非临时图像走宿主真实落盘路径：模拟文件已写入 generated/images。
			rel := "multimedia/generated/images/mock-normal.png"
			abs := filepath.Join(dataRoot, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
				t.Error(err)
			}
			if err := os.WriteFile(abs, pngBytes, 0o644); err != nil {
				t.Error(err)
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"data": []any{map[string]any{"url": "/file/read/" + rel}},
			})
			return
		default:
			http.NotFound(w, r)
		}
	})
}

func newArtStudioRunTestApp(t *testing.T, mock *mockImageUpstream, pngBytes []byte) *App {
	t.Helper()
	root := t.TempDir()
	dataRoot := filepath.Join(root, "local_data")
	if err := os.MkdirAll(dataRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	modelsPath := filepath.Join(root, "models.yaml")
	modelsYAML := "models:\n- id: test-image\n  kind: image\n  model: ./fake.gguf\n  steps: 4\n"
	if err := os.WriteFile(modelsPath, []byte(modelsYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(mock.handler(t, dataRoot, pngBytes))
	t.Cleanup(srv.Close)
	return &App{
		Root:     root,
		DataRoot: dataRoot,
		Models:   NewModelManager(modelsPath),
		Upstream: &Upstream{baseURL: srv.URL, client: srv.Client()},
		Jobs:     NewJobs(),
		Library:  NewLibrary(dataRoot),
	}
}

func TestRunImageEphemeralDoesNotWriteLibraryImage(t *testing.T) {
	pngBytes := tinyPNG(t)
	mock := &mockImageUpstream{}
	app := newArtStudioRunTestApp(t, mock, pngBytes)

	body := map[string]any{
		"taskId":    "shot-test-1",
		"modelId":   "test-image",
		"prompt":    "月夜星港的分镜画面",
		"width":     1280,
		"height":    720,
		"ephemeral": true,
	}
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/api/run/image", bytes.NewReader(raw))
	rec := httptest.NewRecorder()
	app.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("临时图像生成失败 status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK    bool `json:"ok"`
		Image struct {
			URL    string `json:"url"`
			Path   string `json:"path"`
			Name   string `json:"name"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
		} `json:"image"`
		Meta map[string]any `json:"meta"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || !strings.HasPrefix(resp.Image.URL, "data:image/png;base64,") {
		t.Fatalf("临时分镜应返回 PNG data URL：%+v", resp)
	}
	if resp.Image.Path != "" {
		t.Fatalf("临时分镜不应返回资源库路径：%q", resp.Image.Path)
	}
	if resp.Image.Width != 5 || resp.Image.Height != 3 {
		t.Fatalf("应从图像文件头解析真实尺寸 5×3，实际 %d×%d", resp.Image.Width, resp.Image.Height)
	}
	if resp.Meta["ephemeral"] != true {
		t.Fatalf("响应 meta 应标记 ephemeral：%+v", resp.Meta)
	}
	mock.mu.Lock()
	if len(mock.requests) != 1 || mock.requests[0]["response_format"] != "b64_json" {
		t.Fatalf("临时分镜上游必须请求 b64_json：%+v", mock.requests)
	}
	mock.mu.Unlock()
	if _, err := os.Stat(filepath.Join(app.DataRoot, "multimedia", "generated", "images")); !os.IsNotExist(err) {
		t.Fatalf("临时分镜不应在 generated/images 落盘，stat err=%v", err)
	}
}

func TestRunImageNormalStillPersistsLibraryImage(t *testing.T) {
	pngBytes := tinyPNG(t)
	mock := &mockImageUpstream{}
	app := newArtStudioRunTestApp(t, mock, pngBytes)
	body := map[string]any{"taskId": "normal-image-1", "modelId": "test-image", "prompt": "正常图像节点"}
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/api/run/image", bytes.NewReader(raw))
	rec := httptest.NewRecorder()
	app.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("普通图像生成失败 status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Image struct {
			Path string `json:"path"`
			URL  string `json:"url"`
		} `json:"image"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Image.Path != "multimedia/generated/images/mock-normal.png" {
		t.Fatalf("普通图像节点应保留资源库落盘路径，实际 %+v", resp.Image)
	}
	mock.mu.Lock()
	if len(mock.requests) != 1 || mock.requests[0]["response_format"] != "url" {
		t.Fatalf("普通图像节点应保持 url 模式：%+v", mock.requests)
	}
	mock.mu.Unlock()
}

func TestMVBuildFromEphemeralShotsHasSingleShotSet(t *testing.T) {
	pngBytes := tinyPNG(t)
	mock := &mockImageUpstream{}
	app := newArtStudioRunTestApp(t, mock, pngBytes)
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
	audioBytes := []byte("RIFF\x24\x00\x00\x00WAVEfmt ")
	audioDataURL := "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(audioBytes)

	// 连续构建两次 MV：每次都只应在各自作品目录出现一套 shot，不得生成 generated/images 副本。
	for round := 0; round < 2; round++ {
		reqBody := map[string]any{
			"title":    "去重测试",
			"duration": 5,
			"audio":    map[string]any{"dataUrl": audioDataURL, "name": "测试.wav"},
			"lyrics":   "[verse]\n月光落进海里",
			"timeline": map[string]any{"duration": 5, "lines": []map[string]any{{"start": 0, "end": 5, "text": "月光落进海里"}}},
			"scenes": []map[string]any{{
				"index": 0, "tag": "verse", "tagLabel": "主歌", "text": "月光落进海里",
				"lines": []string{"月光落进海里"}, "start": 0, "end": 5, "prompt": "月夜星港",
			}},
			"images": []map[string]any{{"index": 0, "dataUrl": dataURL, "name": "分镜-1"}},
		}
		raw, _ := json.Marshal(reqBody)
		req := httptest.NewRequest(http.MethodPost, "/api/mv/build", bytes.NewReader(raw))
		rec := httptest.NewRecorder()
		app.routes().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("第 %d 次 MV 构建失败 status=%d body=%s", round+1, rec.Code, rec.Body.String())
		}
		var resp struct {
			OK bool          `json:"ok"`
			MV mvBuildResult `json:"mv"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if !resp.OK || len(resp.MV.Images) != 1 {
			t.Fatalf("MV 应包含 1 张分镜图：%+v", resp.MV)
		}
		if resp.MV.Images[0].Name != "shot-01.png" {
			t.Fatalf("分镜图应统一命名为 shot-01.png，实际 %q", resp.MV.Images[0].Name)
		}
	}

	genRoot := filepath.Join(app.DataRoot, "multimedia", "generated", "mv")
	entries, err := os.ReadDir(genRoot)
	if err != nil {
		t.Fatal(err)
	}
	mvDirs := 0
	shotCount := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		mvDirs++
		shots, err := filepath.Glob(filepath.Join(genRoot, e.Name(), "shot-*"))
		if err != nil {
			t.Fatal(err)
		}
		shotCount += len(shots)
		if len(shots) != 1 {
			t.Fatalf("每个 MV 作品目录应仅有 1 张分镜图，目录 %s 实际 %v", e.Name(), shots)
		}
	}
	if mvDirs != 2 || shotCount != 2 {
		t.Fatalf("应生成 2 个 MV 作品目录且各 1 张分镜，实际 dirs=%d shots=%d", mvDirs, shotCount)
	}
	// 资源库扫描结果：只有作品目录中的 shot 图，没有 generated/images 的哈希重复图。
	libEntries, counts, _ := app.Library.scan()
	if counts.ImagesTotal != 2 {
		t.Fatalf("资源库生成图片数应为 2（两个 MV 各一套），实际 %d", counts.ImagesTotal)
	}
	for _, e := range libEntries {
		if strings.Contains(e.Path, "generated/images/") {
			t.Fatalf("资源库不应出现 generated/images 副本：%+v", e)
		}
	}
}

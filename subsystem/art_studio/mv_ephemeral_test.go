package main

import (
	"bytes"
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

func TestLoadPersonasFromUnifiedPromptLibrary(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	app := &App{Root: root}
	personas, source, err := app.loadPresetPersonas()
	if err != nil {
		t.Fatalf("加载预设人设库失败：%v", err)
	}
	if source != "subsystem/assets_embed/assets/prompts/painterCharacters.md" {
		t.Fatalf("人设库来源应为统一角色外观提示词库，实际 %q", source)
	}
	if len(personas) != 3 {
		t.Fatalf("默认应包含 3 个预设人设，实际 %d：%+v", len(personas), personas)
	}
	want := []struct{ id, name string }{
		{"yuehua", "月华"},
		{"liuli", "琉璃"},
		{"tongtong", "瞳瞳"},
	}
	for i, w := range want {
		if personas[i].ID != w.id || personas[i].Name != w.name {
			t.Fatalf("第 %d 个人设应为 %s/%s，实际 %+v", i, w.id, w.name, personas[i])
		}
		if personas[i].Source != "preset" || !personas[i].Preset {
			t.Fatalf("预设人设 %s 应标记 source=preset/preset=true：%+v", w.name, personas[i])
		}
		if strings.TrimSpace(personas[i].Appearance) == "" || strings.TrimSpace(personas[i].Outfit) == "" {
			t.Fatalf("人设 %s 缺少基础外观或默认服装：%+v", w.name, personas[i])
		}
	}
	if strings.TrimSpace(personas[2].FullName) == "" {
		t.Fatalf("瞳瞳应保留统一数据源里的正式名语瞳：%+v", personas[2])
	}
}

func TestPersonasHTTP(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	app := &App{Root: root}
	req := httptest.NewRequest(http.MethodGet, "/api/personas", nil)
	rec := httptest.NewRecorder()
	app.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/personas 状态码=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		OK       bool             `json:"ok"`
		Source   string           `json:"source"`
		Personas []PersonaProfile `json:"personas"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.OK || len(payload.Personas) != 3 || payload.Personas[2].Name != "瞳瞳" {
		t.Fatalf("人设库响应异常：%+v", payload)
	}
}

func TestPersonasMergeHarnessCustomCharacters(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	var gotMethod, gotPath, gotDB, gotSQL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		var body struct {
			SQL string `json:"sql"`
			DB  string `json:"db"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotDB, gotSQL = body.DB, body.SQL
		writeJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"results": []any{map[string]any{
				"success": true,
				"rows": []any{
					map[string]any{"key": "星野", "value": `{"name":"星野","gender":"女","appearance":"银灰短发，琥珀色眼瞳。","outfitFull":"深蓝星图斗篷。","outfitChibi":"Q版短斗篷。"}`},
					map[string]any{"key": "坏数据", "value": `{not-json`},
					map[string]any{"key": "空外观", "value": `{"name":"空外观","appearance":""}`},
				},
			}},
		})
	}))
	defer srv.Close()

	app := &App{Root: root, HarnessURL: srv.URL}
	app.Upstream = NewUpstream(app)
	req := httptest.NewRequest(http.MethodGet, "/api/personas", nil)
	rec := httptest.NewRecorder()
	app.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/personas 状态码=%d body=%s", rec.Code, rec.Body.String())
	}
	if gotMethod != http.MethodPost || gotPath != "/knowledge/" || gotDB != "character" || !strings.Contains(gotSQL, "painter_characters") {
		t.Fatalf("应通过宿主 /knowledge/ 原生 SQL 读取 character.db 的 painter_characters 表，实际 %s %s db=%s sql=%s", gotMethod, gotPath, gotDB, gotSQL)
	}
	var payload struct {
		OK           bool             `json:"ok"`
		Source       string           `json:"source"`
		Personas     []PersonaProfile `json:"personas"`
		PresetCount  int              `json:"presetCount"`
		CustomCount  int              `json:"customCount"`
		CustomSource string           `json:"customSource"`
		CustomError  string           `json:"customError"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.OK || payload.PresetCount != 3 || payload.CustomCount != 1 || len(payload.Personas) != 4 {
		t.Fatalf("应合并 3 个预设 + 1 个有效自定义角色，实际：%+v", payload)
	}
	custom := payload.Personas[3]
	if custom.ID != "custom:星野" || custom.Name != "星野" || custom.Source != "custom" || custom.Preset {
		t.Fatalf("自定义角色元数据错误：%+v", custom)
	}
	if custom.Appearance != "银灰短发，琥珀色眼瞳。" || custom.Outfit != "深蓝星图斗篷。" || custom.OutfitChibi != "Q版短斗篷。" || custom.Gender != "女" {
		t.Fatalf("自定义角色外观/服装未正确映射：%+v", custom)
	}
	if payload.CustomSource != "local_data/database/character.db#painter_characters" || payload.CustomError != "" {
		t.Fatalf("自定义角色来源或错误字段异常：%+v", payload)
	}
}

func TestPersonasCustomReadFailureKeepsPresets(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	app := &App{Root: root, HarnessURL: "http://127.0.0.1:1"}
	app.Upstream = NewUpstream(app)
	req := httptest.NewRequest(http.MethodGet, "/api/personas", nil)
	rec := httptest.NewRecorder()
	app.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("宿主不可用时仍应返回预设人设，状态码=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		OK          bool             `json:"ok"`
		Personas    []PersonaProfile `json:"personas"`
		CustomCount int              `json:"customCount"`
		CustomError string           `json:"customError"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.OK || len(payload.Personas) != 3 || payload.CustomCount != 0 || strings.TrimSpace(payload.CustomError) == "" {
		t.Fatalf("宿主不可用时预设人设应保留且带 customError：%+v", payload)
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

	genRoot := filepath.Join(app.DataRoot, "multimedia", "generated")
	entries, err := os.ReadDir(genRoot)
	if err != nil {
		t.Fatal(err)
	}
	mvDirs := 0
	shotCount := 0
	for _, e := range entries {
		if e.Name() == "images" {
			t.Fatalf("不应在 generated/images 生成 MV 分镜副本")
		}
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

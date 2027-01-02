package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testSilentWAVDataURL(seconds float64) string {
	const sampleRate = 8000
	n := int(float64(sampleRate) * seconds)
	dataLen := n * 2
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+dataLen))
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(dataLen))
	buf.Write(make([]byte, dataLen))
	return "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

// 合法的 1x1 PNG，用作前端画布封面的最小替身。
func testCoverPNGDataURL(t *testing.T) string {
	t.Helper()
	// 标准 1x1 透明 PNG
	raw, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")
	if err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)
}

// 所有演出静态资源必须随二进制发布：App.Root/DataRoot 指向空临时目录时目录接口与资源接口仍应完整可用。
func TestPerformanceCatalogAndAssetsFromEmbeddedResources(t *testing.T) {
	root := t.TempDir()
	app := &App{Root: root, DataRoot: filepath.Join(root, "local_data")}
	app.Models = NewModelManager(filepath.Join(root, "local_data", "config", "models.yaml"))
	app.Upstream = NewUpstream(app)
	app.Library = NewLibrary(app.DataRoot)
	handler := app.routes()

	req := httptest.NewRequest(http.MethodGet, "/api/performance/catalog", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("catalog 状态码=%d body=%s", rec.Code, rec.Body.String())
	}
	var cat struct {
		OK                bool                            `json:"ok"`
		Source            string                          `json:"source"`
		Hosts             []perfHostCatalog               `json:"hosts"`
		BGM               []perfBGMItem                   `json:"bgmPresets"`
		Backgrounds       []perfBackgroundItem            `json:"backgrounds"`
		BackgroundLayouts map[string]perfBackgroundLayout `json:"backgroundLayouts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cat); err != nil {
		t.Fatal(err)
	}
	if !cat.OK || !strings.HasPrefix(cat.Source, "assets_embed:performance") {
		t.Fatalf("catalog source 异常：%+v", cat)
	}
	if len(cat.Hosts) != 3 || len(cat.BGM) != 13 || len(cat.Backgrounds) != 18 || len(cat.BackgroundLayouts) != 6 {
		t.Fatalf("内嵌资源目录数量异常：hosts=%d bgm=%d backgrounds=%d layouts=%d", len(cat.Hosts), len(cat.BGM), len(cat.Backgrounds), len(cat.BackgroundLayouts))
	}
	for _, h := range cat.Hosts {
		if !h.VoiceReady {
			t.Fatalf("主持人 %s 的参考音色未就绪", h.ID)
		}
	}
	layout := cat.BackgroundLayouts["explainer_studio"]
	if len(layout.Positions.Trio) != 3 || len(layout.Positions.Multi) != 5 || layout.Stage.W <= 0 {
		t.Fatalf("背景站位布局缺失：%+v", layout)
	}
	if len(layout.OverlayZones) < 2 || len(layout.ProtectedZones) < 1 {
		t.Fatalf("背景布局应携带叠加区与保留区：%+v", layout)
	}
	if layout.VisualZone == nil || layout.VisualZoneKind != "display_screen" || layout.VisualZone.W <= 0 || layout.VisualZone.H <= 0 {
		t.Fatalf("大屏讲解场景应提供资源图片落位框：%+v", layout.VisualZone)
	}
	// 讲解配图需足够大并向右延展至画面右侧，主持图层位于其上方避免遮挡主持人。
	if z := layout.VisualZone; z.W < 0.38 || z.X+z.W < 0.95 {
		t.Fatalf("讲解配图落位框偏小或未向右延展：%+v", z)
	}
	if room := cat.BackgroundLayouts["roundtable_room"]; room.VisualZone == nil || room.VisualZoneKind != "whiteboard" {
		t.Fatalf("圆桌场景应提供白板资源落位框：%+v", room.VisualZone)
	} else if len(room.ProtectedZones) != 2 {
		t.Fatalf("圆桌场景 protected_zones 单值/多值解析异常：%+v", room.ProtectedZones)
	}
	if lounge := cat.BackgroundLayouts["interview_lounge"]; lounge.VisualZone == nil || lounge.VisualZoneKind != "info_wall" || len(lounge.OverlayZones) != 3 {
		t.Fatalf("访谈场景应提供信息卡留白落位框：%+v", lounge)
	}
	if starlit := cat.BackgroundLayouts["starlit_observatory"]; starlit.VisualZone != nil || len(starlit.ProtectedZones) != 1 || len(starlit.OverlayZones) != 2 {
		t.Fatalf("星空观测台不应虚构资源落位框：zone=%+v protected=%d overlay=%d", starlit.VisualZone, len(starlit.ProtectedZones), len(starlit.OverlayZones))
	}
	for _, b := range cat.Backgrounds {
		if b.URL == "" || b.Source == "" {
			t.Fatalf("背景条目缺少地址或来源：%+v", b)
		}
	}
	for _, b := range cat.BGM {
		if !strings.HasSuffix(b.URL, ".ogg") || strings.ContainsAny(b.Name, `/\`) {
			t.Fatalf("BGM 曲库条目异常：%+v", b)
		}
	}
	if !strings.Contains(strings.Join(func() []string {
		out := make([]string, 0, len(cat.BGM))
		for _, b := range cat.BGM {
			out = append(out, b.Title)
		}
		return out
	}(), ","), "彼岸之梦") {
		t.Fatalf("BGM 曲库未保留可读标题：%+v", cat.BGM)
	}

	cases := []struct {
		path string
		ct   string
		min  int
	}{
		{"/api/performance/voice/yutong", "audio/wav", 1000},
		{"/api/performance/asset/yuehua/c13_heart.webp", "image/webp", 1024},
		{"/api/performance/asset/liuli/c13_heart.webp", "image/webp", 1024},
		{"/api/performance/asset/yutong/c13_heart.webp", "image/webp", 1024},
		{"/api/performance/bgm/arcana-dream.ogg", "audio/ogg", 1024},
		{"/api/performance/background/explainer_studio/clean", "image/webp", 1024},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodGet, c.path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.Len() < c.min {
			t.Fatalf("GET %s 状态码=%d len=%d", c.path, rec.Code, rec.Body.Len())
		}
		if c.ct != "" && !strings.HasPrefix(rec.Header().Get("Content-Type"), c.ct) {
			t.Fatalf("GET %s Content-Type=%q 期望 %s", c.path, rec.Header().Get("Content-Type"), c.ct)
		}
	}
	// 旧 PNG 路径已不再输出动作帧。
	req = httptest.NewRequest(http.MethodGet, "/api/performance/asset/yuehua/c13_heart.png", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("旧 PNG 动作帧路径应返回 404，实际 %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/personas", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "Lunar_Harness") {
		t.Fatalf("宿主不可用时 /api/personas 应明确报错：status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestPerformanceBuildUsesEmbeddedAPIReferencesAndCover(t *testing.T) {
	root := t.TempDir()
	app := &App{Root: root, DataRoot: filepath.Join(root, "local_data")}
	req := performanceBuildRequest{
		Title:        "内嵌资源构建测试",
		CoverDataURL: testCoverPNGDataURL(t),
		Script: performanceScriptDoc{
			Title:  "内嵌资源构建测试",
			Cast:   []string{"yuehua", "liuli", "yutong"},
			Scenes: []performanceScene{{ID: "s1", Title: "星夜科普", Purpose: "天文观测", BackgroundPrompt: "星夜观测书房", BGMMood: "静谧"}},
		},
		Voice: performanceVoiceInput{Lines: []performanceVoiceLine{
			{Speaker: "yuehua", Text: "第一句台词。", Action: "c01_speak_open", SceneID: "s1", Audio: perfMediaInput{DataURL: testSilentWAVDataURL(1.0)}},
			{Speaker: "liuli", Text: "第二句台词。", Action: "c01_speak_open", SceneID: "s1", Audio: perfMediaInput{DataURL: testSilentWAVDataURL(1.0)}},
		}},
		BGM: performanceBGMInput{Source: "preset", PresetID: "res:arcana-dream.ogg", Volume: 0.24, Loop: true},
	}
	res, err := app.buildPerformanceWorkspace(req)
	if err != nil {
		t.Fatalf("构建演出作品失败：%v", err)
	}
	dir := filepath.Join(app.DataRoot, filepath.FromSlash(res.Dir))
	showRaw, err := os.ReadFile(filepath.Join(dir, "show.json"))
	if err != nil {
		t.Fatal(err)
	}
	var show performanceShow
	if err := json.Unmarshal(showRaw, &show); err != nil {
		t.Fatal(err)
	}
	if len(show.Scenes) != 1 {
		t.Fatalf("场景数量异常：%d", len(show.Scenes))
	}
	sc := show.Scenes[0]
	if sc.SceneType != "starlit_observatory" || sc.Style != "starry" {
		t.Fatalf("场景应自动匹配星月观测书房/星月幻想，实际 %s/%s", sc.SceneType, sc.Style)
	}
	if sc.Background != "/api/performance/background/starlit_observatory/starry" || sc.BackgroundSource != "embedded" || sc.Layout == nil || len(sc.Layout.Positions.Trio) != 3 {
		t.Fatalf("场景应通过 API 引用内嵌背景并携带 16:9 三人站位布局：%+v", sc)
	}
	if _, err := os.Stat(filepath.Join(dir, "assets", "backgrounds")); !os.IsNotExist(err) {
		t.Fatalf("内嵌背景不应复制到作品夹 assets/backgrounds")
	}
	for _, h := range show.Cast {
		for action, u := range h.Frames {
			want := "/api/performance/asset/" + h.ID + "/" + action + ".webp"
			if u != want {
				t.Fatalf("主持动作帧应走 HTTP API：%s=%q 期望 %q", h.ID, u, want)
			}
		}
		if _, ok := h.Frames["c13_heart"]; !ok {
			t.Fatalf("主持 %s 缺少片尾比心动作帧地址", h.ID)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "assets", "hosts")); !os.IsNotExist(err) {
		t.Fatalf("内嵌动作帧不应复制到作品夹 assets/hosts")
	}
	if show.BGM == nil || show.BGM.Audio != "/api/performance/bgm/arcana-dream.ogg" {
		t.Fatalf("内嵌 BGM 应直接引用 HTTP API：%+v", show.BGM)
	}
	if _, err := os.Stat(filepath.Join(dir, "audio", "bgm.ogg")); !os.IsNotExist(err) {
		t.Fatalf("内嵌曲库 BGM 不应复制到作品夹 audio/bgm.ogg")
	}
	if res.Cover.URL == "" || res.Cover.Name != "cover.png" || res.Poster != res.Cover.URL {
		t.Fatalf("独立封面未正确返回：cover=%+v poster=%q", res.Cover, res.Poster)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "cover.png")); err != nil || len(data) < 32 {
		t.Fatalf("作品夹缺少独立封面 cover.png：err=%v", err)
	}
	// 作品夹内只应保留本地产出：HTML/JSON/封面/逐句语音；不得再出现内嵌资源副本目录。
	if entries, err := os.ReadDir(filepath.Join(dir, "assets")); err == nil && len(entries) > 0 {
		t.Fatalf("没有生成配图/转场/自定义背景时不应创建 assets 目录内容：%v", entries)
	}

	htmlBytes, err := os.ReadFile(filepath.Join(dir, "performance.html"))
	if err != nil {
		t.Fatal(err)
	}
	html := string(htmlBytes)
	for _, want := range []string{
		"/api/performance/background/starlit_observatory/starry",
		"/api/performance/asset/yuehua/c13_heart.webp",
		"/api/performance/bgm/arcana-dream.ogg",
		"typing::after",
		"typedText",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("生成 HTML 缺少 %q", want)
		}
	}
	for _, bad := range []string{
		"environment/resource", "subsystem/", "assets/art_studio/performance",
		"transition-kicker", "TRANSITION · 转场", "speaker-role", "dialog-role",
		"./assets/hosts", "./assets/backgrounds/bg-01",
	} {
		if strings.Contains(html, bad) {
			t.Fatalf("生成 HTML 不应包含 %q", bad)
		}
	}
}

// 未携带前端画布封面时后端仍必须产出独立封面文件（按主题生成物/内嵌背景兜底）。
func TestPerformanceBuildCoverFallback(t *testing.T) {
	root := t.TempDir()
	app := &App{Root: root, DataRoot: filepath.Join(root, "local_data")}
	req := performanceBuildRequest{
		Title: "封面兜底测试",
		Script: performanceScriptDoc{
			Title:  "封面兜底测试",
			Cast:   []string{"yutong"},
			Scenes: []performanceScene{{ID: "s1", Title: "星夜", Purpose: "天文", BackgroundPrompt: "星夜观测书房"}},
		},
		Voice: performanceVoiceInput{Lines: []performanceVoiceLine{
			{Speaker: "yutong", Text: "只有一句台词。", Action: "c01_speak_open", SceneID: "s1", Audio: perfMediaInput{DataURL: testSilentWAVDataURL(1.0)}},
		}},
		BGM: performanceBGMInput{Source: "none"},
	}
	res, err := app.buildPerformanceWorkspace(req)
	if err != nil {
		t.Fatalf("构建演出作品失败：%v", err)
	}
	dir := filepath.Join(app.DataRoot, filepath.FromSlash(res.Dir))
	if res.Cover.URL == "" || res.Cover.Name == "" {
		t.Fatalf("兜底封面信息缺失：%+v", res.Cover)
	}
	if data, err := os.ReadFile(filepath.Join(dir, res.Cover.Name)); err != nil || len(data) < 1024 {
		t.Fatalf("兜底封面文件缺失：%v", err)
	}
	if res.Poster != res.Cover.URL {
		t.Fatalf("poster 应指向独立封面：poster=%q cover=%q", res.Poster, res.Cover.URL)
	}
}

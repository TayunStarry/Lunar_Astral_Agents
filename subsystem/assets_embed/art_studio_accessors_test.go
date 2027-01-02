package assets_embed

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"strings"
	"testing"
)

func isWebP(raw []byte) bool {
	return len(raw) >= 12 && bytes.Equal(raw[0:4], []byte("RIFF")) && bytes.Equal(raw[8:12], []byte("WEBP"))
}

func TestArtStudioWebAssets(t *testing.T) {
	sub := ArtStudioWebFS()
	for _, name := range []string{
		"index.html",
		"styles.css",
		"performance_player.html",
		"icon.ico",
		"icon.png",
		"js/main.js",
		"js/graph.js",
		"js/node-defs.js",
		"js/performance.js",
		"js/templates.js",
	} {
		info, err := fs.Stat(sub, name)
		if err != nil || info.IsDir() || info.Size() == 0 {
			t.Fatalf("艺术工坊前端资源 %s 不可用: %v", name, err)
		}
	}
	player, err := ReadArtStudioPerformancePlayerHTML()
	if err != nil || !strings.Contains(player, "__PERFORMANCE_SHOW_JSON__") {
		t.Fatalf("艺术工坊演出播放器模板不可用（长度 %d）: %v", len(player), err)
	}
	// 资源本体必须收纳在 clients/art_studio 下，可由 clients 域统一访问。
	if info, err := fs.Stat(ClientsFS(), "art_studio/index.html"); err != nil || info.IsDir() || info.Size() == 0 {
		t.Fatalf("clients/art_studio/index.html 未收纳到 clients 域: %v", err)
	}
	if info, err := fs.Stat(ClientFS(ClientArtStudio), "js/main.js"); err != nil || info.IsDir() || info.Size() == 0 {
		t.Fatalf("ClientFS(art_studio) 无法读取 js/main.js: %v", err)
	}
}

func TestArtStudioPerformanceAssets(t *testing.T) {
	hostManifest, err := ReadArtStudioHostManifest()
	if err != nil {
		t.Fatalf("读取主持团清单失败: %v", err)
	}
	var hosts struct {
		Spec struct {
			FrameFormat string            `json:"frame_format"`
			FrameDirs   map[string]string `json:"frame_dirs"`
		} `json:"spec"`
		Hosts   map[string]json.RawMessage `json:"hosts"`
		Actions []json.RawMessage          `json:"actions"`
	}
	if err := json.Unmarshal(hostManifest, &hosts); err != nil {
		t.Fatalf("解析主持团清单失败: %v", err)
	}
	if len(hosts.Hosts) != 3 || len(hosts.Actions) != 24 {
		t.Fatalf("主持团清单不符合预期: hosts=%d actions=%d", len(hosts.Hosts), len(hosts.Actions))
	}
	if !strings.Contains(strings.ToLower(hosts.Spec.FrameFormat), "webp") {
		t.Fatalf("主持团清单帧格式元数据应为 WebP: %q", hosts.Spec.FrameFormat)
	}
	expectedDirs := map[string]string{"yuehua": "lunar-frames", "liuli": "crystal-frames", "yutong": "yutong-frames"}
	for host, dir := range expectedDirs {
		if hosts.Spec.FrameDirs[host] != dir {
			t.Fatalf("主持人 %s 的 frame_dirs=%q 期望 %q", host, hosts.Spec.FrameDirs[host], dir)
		}
		entries, err := fs.ReadDir(ArtStudioPerformanceHostsFS(), dir)
		if err != nil || len(entries) != 24 {
			t.Fatalf("主持人 %s 动作帧不完整: dir=%s count=%d err=%v", host, dir, len(entries), err)
		}
		for _, en := range entries {
			if strings.ToLower(pathExt(en.Name())) != ".webp" {
				t.Fatalf("主持人 %s 动作帧不是 WebP: %s", host, en.Name())
			}
		}
	}
	if raw, err := ReadArtStudioHostFrame("yutong", "c13_heart"); err != nil || !isWebP(raw) || len(raw) < 1024 {
		t.Fatalf("读取语瞳动作帧失败: len=%d webp=%v err=%v", len(raw), isWebP(raw), err)
	}
	if _, err := ReadArtStudioHostFrame("yuehua", "not-exist"); err == nil {
		t.Fatalf("不存在的动作帧应返回错误")
	}

	bgManifest, err := ReadArtStudioBackgroundManifest()
	if err != nil {
		t.Fatalf("读取背景清单失败: %v", err)
	}
	var bgDoc struct {
		Assets struct {
			Pattern string `json:"pattern"`
		} `json:"assets"`
		Scenes []json.RawMessage                                `json:"scenes"`
		Styles []json.RawMessage                                `json:"styles"`
		Layout map[string]map[string]map[string]json.RawMessage `json:"layout"`
	}
	if err := json.Unmarshal(bgManifest, &bgDoc); err != nil {
		t.Fatalf("解析背景清单失败: %v", err)
	}
	if !strings.HasSuffix(bgDoc.Assets.Pattern, ".webp") {
		t.Fatalf("背景清单 assets.pattern 应指向 .webp: %q", bgDoc.Assets.Pattern)
	}
	if len(bgDoc.Scenes) != 6 || len(bgDoc.Styles) != 3 {
		t.Fatalf("背景清单场景/风格数量不符: scenes=%d styles=%d", len(bgDoc.Scenes), len(bgDoc.Styles))
	}
	for scene, ratios := range bgDoc.Layout {
		if _, ok := ratios["16x9"]; !ok {
			t.Fatalf("背景布局缺少 16x9: %s", scene)
		}
	}
	bgFiles, err := fs.ReadDir(ArtStudioPerformanceBackgroundsFS(), "16x9")
	if err != nil || len(bgFiles) != 18 {
		t.Fatalf("16:9 内嵌背景数量不符: count=%d err=%v", len(bgFiles), err)
	}
	bg, err := ReadArtStudioBackground("explainer_studio", "clean")
	if err != nil || !isWebP(bg) {
		t.Fatalf("读取内嵌演出背景失败: len=%d webp=%v err=%v", len(bg), isWebP(bg), err)
	}

	entries, err := fs.ReadDir(ArtStudioPerformanceMusicFS(), ".")
	music := make([]fs.DirEntry, 0, len(entries))
	for _, en := range entries {
		if !en.IsDir() && en.Name() != "manifest.json" {
			music = append(music, en)
		}
	}
	if err != nil || len(music) != 13 {
		t.Fatalf("内嵌 BGM 曲库数量不符: count=%d err=%v", len(music), err)
	}
	manifestRaw, err := ReadArtStudioMusicManifest()
	if err != nil || len(manifestRaw) == 0 {
		t.Fatalf("读取 BGM 曲库清单失败: %v", err)
	}
	var musicManifest struct {
		Items []struct {
			File  string `json:"file"`
			Title string `json:"title"`
		} `json:"items"`
	}
	if err := json.Unmarshal(manifestRaw, &musicManifest); err != nil {
		t.Fatalf("解析 BGM 曲库清单失败: %v", err)
	}
	if len(musicManifest.Items) != 13 {
		t.Fatalf("BGM 清单条目数=%d 期望 13", len(musicManifest.Items))
	}
	actual := map[string]bool{}
	for _, en := range music {
		actual[en.Name()] = true
		if !strings.HasSuffix(en.Name(), ".ogg") || strings.ContainsAny(en.Name(), " \t") {
			t.Fatalf("BGM 文件名应为无空格 ASCII .ogg: %q", en.Name())
		}
		for _, r := range en.Name() {
			if r > 127 {
				t.Fatalf("BGM 文件名不应包含非 ASCII 字符: %q", en.Name())
			}
		}
	}
	for _, item := range musicManifest.Items {
		if item.File == "" || item.Title == "" {
			t.Fatalf("BGM 清单条目缺少 file/title: %+v", item)
		}
		if !actual[item.File] {
			t.Fatalf("BGM 清单引用了不存在的文件: %s", item.File)
		}
	}
	if _, err := ReadArtStudioMusic("prompt-tone.mp3"); err == nil {
		t.Fatalf("BGM 读取不应接受非曲库文件")
	}
	if raw, err := ReadArtStudioMusic("arcana-dream.ogg"); err != nil || len(raw) == 0 {
		t.Fatalf("读取内嵌 BGM 失败: %v", err)
	}

	if raw, err := ReadVoice(VoiceYutongTemplate); err != nil || len(raw) < 1024 {
		t.Fatalf("语瞳参考音色缺失: len=%d err=%v", len(raw), err)
	}
}

func pathExt(name string) string {
	for i := len(name) - 1; i >= 0; i-- {
		if name[i] == '.' {
			return name[i:]
		}
	}
	return ""
}

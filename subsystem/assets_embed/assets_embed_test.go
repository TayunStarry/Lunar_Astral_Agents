package assets_embed

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDomainsPresent 校验每个登记的资源域都存在且非空。
//
// 这是"资源搬家后忘了同步嵌入指令"的唯一拦截点：域缺失时其它子系统只会在
// 运行期 404 或 panic，而这里在 go test 阶段就会失败。
func TestDomainsPresent(t *testing.T) {
	domains := []string{
		DomainFrontend, DomainDesktoppet, DomainClients, DomainIcons, DomainVoice,
		DomainPrompts, DomainLtpx, DomainConfig, DomainPerformance,
	}
	for _, domain := range domains {
		sub, err := Sub(domain)
		if err != nil {
			t.Fatalf("资源域 %s 不可用: %v", domain, err)
		}
		count := 0
		err = fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if !d.IsDir() {
				count++
			}
			return nil
		})
		if err != nil {
			t.Fatalf("遍历资源域 %s 失败: %v", domain, err)
		}
		if count == 0 {
			t.Fatalf("资源域 %s 为空", domain)
		}
		t.Logf("%s: %d 个文件", domain, count)
	}
}

// TestClientsPresent 全部前端站点必须各自可挂载，已移除的旧前端不得再暴露。
func TestClientsPresent(t *testing.T) {
	for _, name := range []string{ClientCrystal, ClientHost, ClientGuest, ClientMemory, ClientDatabase, ClientVersionManager, ClientArtStudio} {
		sub := ClientFS(name)
		entries, err := fs.ReadDir(sub, ".")
		if err != nil {
			t.Fatalf("站点 %s 读取失败: %v", name, err)
		}
		if len(entries) == 0 {
			t.Fatalf("站点 %s 为空", name)
		}
	}
	// clients/library 与 clients/art 已由独立应用 Lunar_ArtStudio 替代，不得继续内嵌。
	for _, name := range []string{"library", "art"} {
		if _, err := fs.Stat(ClientsFS(), name); err == nil {
			t.Fatalf("已移除的旧前端 clients/%s 仍留在资源树中", name)
		}
	}
}

// TestFrontendEntries 前端公共资源的关键入口必须存在（缺一个就是白屏）。
func TestFrontendEntries(t *testing.T) {
	cases := []string{
		"desktop.js",
		"core/avatar.js",
		"styles/tokens.css",
		"background",
		"action_matcher.js",
		"echarts.min.js",
		"marked.min.js",
		"mermaid.min.js",
		"ws_bridge.js",
		"fontAwesome/css/all.min.css",
		"highlight/highlight.min.js",
		"katex/katex.min.js",
		"multimedia_preview/viewer.html",
		"music_player/music_player.js",
		"tool_viewer/index.html",
		"live2d_viewer/index.html",
	}
	for _, name := range cases {
		info, err := fs.Stat(FrontendFS(), name)
		if err != nil {
			t.Fatalf("前端资源 %s 不存在: %v", name, err)
		}
		if info.IsDir() {
			continue
		}
		if info.Size() == 0 {
			t.Fatalf("前端资源 %s 内容为空", name)
		}
	}

	// 废弃前端模块与旧路径不得继续暴露在前端资源树中。
	for _, name := range []string{
		"lunar.atlas_engine",
		"lunar.desktoppet",
		"lunar.gif_engine",
		"lunar.live2d_engine",
		"lunar.rendering_engine",
	} {
		if _, err := fs.Stat(FrontendFS(), name); err == nil {
			t.Fatalf("废弃前端模块 %s 仍留在前端资源树中", name)
		}
	}
	// 桌宠资源迁移到独立域后必须完整可用，Win 原生与安卓悬浮窗都从这里取图。
	for _, name := range []string{
		"manifest.json",
		"atlas/idle_S.webp",
		"atlas/dozing.webp",
		"atlas/keycap_wide.webp",
		"atlas/keycap_narrow.webp",
		"items/cake.webp",
		"keymap.json",
	} {
		info, err := fs.Stat(DesktoppetFS(), name)
		if err != nil || info.IsDir() || info.Size() == 0 {
			t.Fatalf("桌宠资源 %s 不可用: %v", name, err)
		}
	}
	if _, err := fs.Stat(DesktoppetFS(), "keycap"); err == nil {
		t.Fatal("桌宠资源中不应保留已移除的 keycap/ 子目录")
	}

	// 图标与音频不属于前端静态资源树：它们各自独立成域，不能被 /assets/ 端点暴露。
	for _, name := range []string{"icons/icon.ico", "voice/crystal-template.wav"} {
		if _, err := fs.Stat(FrontendFS(), name); err == nil {
			t.Fatalf("%s 不应暴露在前端静态资源树中", name)
		}
	}
}

// TestBinaryAccessors 图标、音频、文档、脚本、配置的读取接口都要能给出非空内容。
func TestBinaryAccessors(t *testing.T) {
	for _, name := range []string{IconDefault, IconCrystal} {
		data, err := ReadIcon(name)
		if err != nil || len(data) == 0 {
			t.Fatalf("ReadIcon(%s) 失败: %v", name, err)
		}
	}
	for _, name := range []string{VoiceFailure, VoiceNotify, VoiceCrystalTemplate, VoiceLunarTemplate} {
		data, err := ReadVoice(name)
		if err != nil || len(data) == 0 {
			t.Fatalf("ReadVoice(%s) 失败: %v", name, err)
		}
	}
	if docs := EndpointDocs(); len(docs) == 0 || docs[0] != '{' {
		t.Fatalf("端点文档不是 JSON（长度 %d）", len(docs))
	}
	if yaml, err := ConfigTemplate("models"); err != nil || !strings.Contains(string(yaml), "models:") {
		t.Fatalf("默认模型配置缺少 models 段（长度 %d）: %v", len(yaml), err)
	}
	for _, name := range []string{"mini_ltp_agent.js", "agents/mini_ltp_agent.js"} {
		data, err := ReadScript(name)
		if err != nil || len(data) == 0 {
			t.Fatalf("ReadScript(%s) 失败: %v", name, err)
		}
	}
	if data, err := ReadPrompt("lunarRole.md"); err != nil || len(data) == 0 {
		t.Fatalf("ReadPrompt(lunarRole.md) 失败: %v", err)
	}
	if data, err := ReadPrompt("prompts/lunarRole.md"); err != nil || len(data) == 0 {
		t.Fatalf("ReadPrompt 带 prompts/ 前缀失败: %v", err)
	}
}

// TestAllDomainsFS 跨域视图必须能列出全部资源域并读取域内文件。
func TestAllDomainsFS(t *testing.T) {
	entries, err := fs.ReadDir(FS(), ".")
	if err != nil {
		t.Fatalf("读取资源域根目录失败: %v", err)
	}
	seen := map[string]bool{}
	for _, e := range entries {
		seen[e.Name()] = true
	}
	for _, d := range allDomainOrder {
		if !seen[d] {
			t.Fatalf("FS() 缺少资源域 %s", d)
		}
	}
	// version_manager 已收纳到 clients/ 与 config/；server / licenses 已退出通用资源域，
	// art_studio 域更名为 performance（艺术工坊界面收纳在 clients/art_studio）。
	for _, name := range []string{"version_manager", "server", "licenses", "art_studio"} {
		if seen[name] {
			t.Fatalf("%s 不应继续作为独立资源域暴露", name)
		}
	}
	if data, err := fs.ReadFile(FS(), "config/version_manager/catalog/models.yaml"); err != nil || len(data) == 0 {
		t.Fatalf("FS() 读取 config/version_manager/catalog/models.yaml 失败: %v", err)
	}
	if data, err := fs.ReadFile(FS(), "clients/version_manager/index.html"); err != nil || len(data) == 0 {
		t.Fatalf("FS() 读取 clients/version_manager/index.html 失败: %v", err)
	}
	if data, err := fs.ReadFile(FS(), "clients/art_studio/index.html"); err != nil || len(data) == 0 {
		t.Fatalf("FS() 读取 clients/art_studio/index.html 失败: %v", err)
	}
	if data, err := fs.ReadFile(FS(), "performance/hosts/manifest.json"); err != nil || len(data) == 0 {
		t.Fatalf("FS() 读取 performance/hosts/manifest.json 失败: %v", err)
	}
}

// TestLicensesEmbedded 项目许可证与第三方许可证全文必须内嵌（仅版本管理器引用），并与仓库根 LICENSE 一致。
func TestLicensesEmbedded(t *testing.T) {
	names := []string{
		"LICENSE", "PROVENANCE.md",
		"cpp-httplib.LICENSE.txt", "darts-clone.LICENSE.txt",
		"ffmpeg.LICENSE.txt", "ffmpeg.LGPLv3.txt", "gpt-sovits-cpp.LICENSE.txt",
		"libwebp.LICENSE.txt", "llama.cpp.LICENSE.txt", "minimaxmusic.cpp.LICENSE.txt",
		"miniz.LICENSE.txt", "nlohmann-json.LICENSE.txt", "omnivoice.cpp.LICENSE.txt",
		"oniguruma.LICENSE.txt", "qwen3-asr.cpp.LICENSE.txt", "qwen3-tts.cpp.LICENSE.txt",
		"stable-diffusion.cpp.LICENSE.txt", "stb.LICENSE.txt", "strata.LICENSE.txt",
		"utf8proc.LICENSE.txt", "yyjson.LICENSE.txt", "zip.LICENSE.txt", "zlib.LICENSE.txt",
		"7zip.LICENSE.txt",
	}
	for _, name := range names {
		data, err := ReadLicense(name)
		if err != nil || len(data) == 0 {
			t.Fatalf("内嵌许可证 %s 不可用: %v", name, err)
		}
	}
	if _, err := ReadLicense("../LICENSE"); err == nil {
		t.Fatal("ReadLicense 接受了越界路径")
	}
	root, err := os.ReadFile(filepath.Join("..", "..", "LICENSE"))
	if err != nil {
		t.Fatalf("读取仓库根 LICENSE 失败: %v", err)
	}
	embedded, err := ReadLicense("LICENSE")
	if err != nil {
		t.Fatalf("读取内嵌 LICENSE 失败: %v", err)
	}
	if !bytes.Equal(root, embedded) {
		t.Fatal("内嵌 LICENSE 与仓库根 LICENSE 不一致，请同步 assets/licenses/LICENSE")
	}
}

// TestVersionManagerAssets 版本管理器界面、模型链接表与背景图都必须来自统一资源域。
func TestVersionManagerAssets(t *testing.T) {
	sub := VersionManagerWebFS()
	for _, name := range []string{
		"index.html",
		"assets/app.js",
		"assets/app.css",
		"assets/vendor/tokens.css",
		"assets/vendor/qqnt.css",
	} {
		info, err := fs.Stat(sub, name)
		if err != nil || info.IsDir() || info.Size() == 0 {
			t.Fatalf("版本管理器资源 %s 不可用: %v", name, err)
		}
	}
	catalog, err := VersionManagerCatalog()
	if err != nil || !strings.Contains(string(catalog), "embeddinggemma-2") {
		t.Fatalf("版本管理器模型链接表不可用（长度 %d）: %v", len(catalog), err)
	}
	// 资源本体必须分别收纳在 clients/ 与 config/ 域下，并由独立子资源嵌入变量提供。
	if info, err := fs.Stat(ClientsFS(), "version_manager/index.html"); err != nil || info.IsDir() || info.Size() == 0 {
		t.Fatalf("clients/version_manager/index.html 未收纳到 clients 域: %v", err)
	}
	if info, err := fs.Stat(ConfigFS(), "version_manager/catalog/models.yaml"); err != nil || info.IsDir() || info.Size() == 0 {
		t.Fatalf("config/version_manager/catalog/models.yaml 未收纳到 config 域: %v", err)
	}
	for _, name := range []string{"tree-water.webp", "tree-fire.webp", "mist.webp", "moonsea.webp", "starfield.webp", "ink.webp"} {
		data, err := VersionManagerBackground(name)
		if err != nil || len(data) == 0 {
			t.Fatalf("版本管理器背景 %s 不可用: %v", name, err)
		}
	}
	if _, err := VersionManagerBackground("../web/index.html"); err == nil {
		t.Fatal("VersionManagerBackground 接受了越界路径")
	}
}

// TestRejectsEscapingPaths 资源入口不能被当作任意文件读取口。
func TestRejectsEscapingPaths(t *testing.T) {
	if _, err := ReadFile(DomainIcons, "../config/models.yaml"); err == nil {
		t.Fatal("ReadFile 接受了越界路径")
	}
	if _, err := ReadIcon("../icons/icon.ico"); err == nil {
		t.Fatal("ReadIcon 接受了带目录的名字")
	}
	if _, err := ReadVoice("voice/lunar-template.wav"); err == nil {
		t.Fatal("ReadVoice 接受了带目录的名字")
	}
	if _, err := Sub("../assets"); err == nil {
		t.Fatal("Sub 接受了越界域名")
	}
}

// TestNoStrayEmbed 守住"全项目只有 assets_embed 能声明 go:embed"这条规范。
//
// 其它子系统仍可保留自己的包装函数，但资源的嵌入必须在本模块内完成：
// 否则同一份资源会被多个包各嵌一遍，发布体积与版本一致性都会失控。
func TestNoStrayEmbed(t *testing.T) {
	repoRoot, err := findRepoRoot()
	if err != nil {
		t.Fatalf("定位仓库根失败: %v", err)
	}
	self := filepath.Join(repoRoot, "subsystem", "assets_embed")
	var offenders []string
	walkErr := filepath.WalkDir(filepath.Join(repoRoot, "subsystem"), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "vendor", "testdata", "node_modules", ".git":
				return fs.SkipDir
			}
			if p == self {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		data, readErr := os.ReadFile(p)
		if readErr != nil {
			return readErr
		}
		if strings.Contains(string(data), "//go:embed") {
			rel, relErr := filepath.Rel(repoRoot, p)
			if relErr != nil {
				rel = p
			}
			offenders = append(offenders, rel)
		}
		return nil
	})
	if walkErr != nil {
		t.Fatalf("扫描子系统失败: %v", walkErr)
	}
	if len(offenders) > 0 {
		t.Fatalf("以下文件仍自行声明 go:embed，应改为引用 assets_embed：\n%s", strings.Join(offenders, "\n"))
	}
}

// findRepoRoot 按标记文件向上探测仓库根（subsystem/ + local_data/config/models.yaml）。
func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for i := 0; i < 8; i++ {
		if _, statErr := os.Stat(filepath.Join(dir, "subsystem")); statErr == nil {
			if _, statErr := os.Stat(filepath.Join(dir, "local_data", "config", "models.yaml")); statErr == nil {
				return dir, nil
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", os.ErrNotExist
}

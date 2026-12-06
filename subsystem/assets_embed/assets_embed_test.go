package assets_embed

import (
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
		DomainFrontend, DomainClients, DomainIcons, DomainVoice,
		DomainGuide, DomainPrompts, DomainLtpx, DomainServer, DomainConfig,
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

// TestClientsPresent 六个前端站点必须各自可挂载。
func TestClientsPresent(t *testing.T) {
	for _, name := range []string{ClientCrystal, ClientLunar, ClientMobile, ClientLibrary, ClientMemory, ClientDatabase} {
		sub := ClientFS(name)
		entries, err := fs.ReadDir(sub, ".")
		if err != nil {
			t.Fatalf("站点 %s 读取失败: %v", name, err)
		}
		if len(entries) == 0 {
			t.Fatalf("站点 %s 为空", name)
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
		"lunar.atlas_engine/index.html",
		"lunar.atlas_engine/manifest.json",
		"lunar.gif_engine/index.html",
		"lunar.live2d_engine/index.html",
		"lunar.rendering_engine/index.html",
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
	if guide := ModelsGuide(); !strings.Contains(guide, "<html") {
		t.Fatalf("模型指南不是 HTML 文档（长度 %d）", len(guide))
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

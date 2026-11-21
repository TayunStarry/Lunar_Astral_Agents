package assets

import (
	"io/fs"
	"os"
	"testing"
)

// TestIconPathExtractsEmbeddedIcons 内嵌图标必须能独立于源码目录解出可用文件：
// 发布版只有可执行文件，这条路径一旦破坏，窗口就会没有图标。
func TestIconPathExtractsEmbeddedIcons(t *testing.T) {
	for _, name := range []string{IconDefault, IconLunar, IconCrystal} {
		path, err := IconPath(name)
		if err != nil {
			t.Fatalf("解出内嵌图标 %s 失败: %v", name, err)
		}
		info, statErr := os.Stat(path)
		if statErr != nil {
			t.Fatalf("内嵌图标 %s 解出后不存在（%s）: %v", name, path, statErr)
		}
		if info.Size() == 0 {
			t.Fatalf("内嵌图标 %s 解出后为空文件: %s", name, path)
		}
		if again, againErr := IconPath(name); againErr != nil || again != path {
			t.Fatalf("内嵌图标 %s 的缓存路径不稳定: %q → %q（%v）", name, path, again, againErr)
		}
	}

	if _, err := IconPath("missing.ico"); err == nil {
		t.Fatal("不存在的图标名应返回错误")
	}
}

// TestFrontendFSEmbedsSharedResources 前端公共资源必须都在同一棵树里：
// 共享模块、第三方依赖与四个渲染引擎入口少任何一个，对应前端就会白屏或 404。
func TestFrontendFSEmbedsSharedResources(t *testing.T) {
	for _, path := range []string{
		"desktop.js",
		"core/avatar.js",
		"styles/tokens.css",
		"fontAwesome/css/all.min.css",
		"marked.min.js",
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
	} {
		info, err := fs.Stat(FrontendFS(), path)
		if err != nil {
			t.Fatalf("前端公共资源 %s 未内嵌: %v", path, err)
		}
		if info.Size() == 0 {
			t.Fatalf("前端公共资源 %s 内容为空", path)
		}
	}

	// Go 源码与图标不属于静态资源树
	for _, path := range []string{"assets.go", "icons/icon.ico"} {
		if _, err := fs.Stat(FrontendFS(), path); err == nil {
			t.Fatalf("%s 不应暴露在静态资源树中", path)
		}
	}
}

// TestRandomBackgroundEmbedsImages 随机背景必须来自内嵌图库，
// 发布版没有 local_data 图片目录也能取到画面。
func TestRandomBackgroundEmbedsImages(t *testing.T) {
	name, data, contentType, err := RandomBackground()
	if err != nil {
		t.Fatalf("随机内嵌背景图失败: %v", err)
	}
	if name == "" || len(data) == 0 {
		t.Fatalf("随机背景图内容为空: %q (%d bytes)", name, len(data))
	}
	if contentType == "" {
		t.Fatal("随机背景图缺少 Content-Type")
	}
}

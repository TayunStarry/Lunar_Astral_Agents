package server

// renderer.go 人物渲染引擎可用性查询。
//
// 设置面板只展示本机确实具备模型资源的引擎，避免用户切到空白引擎。

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"LunarSubsystem/LunarHarness/engine/config"
)

// RendererOptionsHandler 返回当前实例可用的渲染引擎列表（GET /renderer/options）。
func RendererOptionsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"renderers": availableRenderers()})
}

// availableRenderers 按资源存在情况给出可用引擎；精灵图为内嵌资源，恒定可用。
func availableRenderers() []RendererOption {
	options := []RendererOption{{ID: "atlas", Label: "精灵图"}}
	if fileExists(filepath.Join(config.LocalDir, "models", "bedrock", "manifest.json")) {
		options = append(options, RendererOption{ID: "bedrock", Label: "月岩模型"})
	}
	if live2dAvailable() {
		options = append(options, RendererOption{ID: "live2d", Label: "Live2D"})
	}
	if dirHasMedia(filepath.Join(config.LocalDir, "models", "webm")) ||
		dirHasMedia(filepath.Join(config.LocalDir, "models", "gif")) {
		options = append(options, RendererOption{ID: "gif", Label: "动图"})
	}
	return options
}

// live2dAvailable 配置了模型基址，或默认模型目录存在 setting.json 时可用。
func live2dAvailable() bool {
	if strings.TrimSpace(config.Live2DModel) != "" {
		return true
	}
	return fileExists(filepath.Join(config.LocalDir, "models", "live2d", "setting.json"))
}

// fileExists 判断路径是否为已存在的文件。
func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// dirHasMedia 判断目录下是否存在任一可播放的人物资源。
func dirHasMedia(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		switch strings.ToLower(filepath.Ext(entry.Name())) {
		case ".webm", ".gif", ".apng", ".webp", ".png":
			return true
		}
	}
	return false
}

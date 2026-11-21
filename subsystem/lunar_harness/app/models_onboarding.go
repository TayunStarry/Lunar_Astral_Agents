package app

// models_onboarding.go 首次启动（模型目录缺失）时的模型下载引导。
//
// 只在 local_data/models 不存在时触发：先补齐空目录骨架，再异步拉起
// 运行时 / 模型来源页面与本地图文指南，避免用户在模型未就绪时无从下手。

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/assets"
	"LunarSubsystem/LunarHarness/engine/browser"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
)

const (
	// modelsGuideFileName 下载指南在模型目录中的文件名。
	modelsGuideFileName = "模型文件下载指南.html"
	// modelsGuideOpenDelay 启动稍稳定后再拉起浏览器，避免与首帧窗口抢占焦点。
	modelsGuideOpenDelay = 2 * time.Second
)

// modelSkeletonDirs 模型目录骨架：与程序实际读取的路径保持一致。
var modelSkeletonDirs = []string{
	"audio_transcriber",
	"bedrock",
	"broadcaster",
	"broadcaster/espeak",
	"broadcaster/voices",
	"gif",
	"light_reasoning",
	"live2d",
	"llama.cpp",
	"music_generation",
	"music_generation/fluidsynth",
	"music_generation/soundfonts",
	"painter",
	"primary_reasoning",
	"stable_diffusion.cpp",
	"text_embedding",
	"webm",
}

// modelDownloadPages 下载推理运行时与模型所需的页面。
var modelDownloadPages = []string{
	"https://github.com/ggml-org/llama.cpp/releases",
	"https://github.com/leejet/stable-diffusion.cpp/releases",
	"https://www.modelscope.cn/models",
}

// ensureModelsSkeleton 模型目录缺失时创建空骨架并拉起下载引导。
func ensureModelsSkeleton() {
	modelsDir := modelsDirPath()
	created, guidePath := createModelsSkeleton(modelsDir)
	if !created {
		return
	}
	logger.Info("LunarHarness", "未找到模型目录，已创建空骨架并打开模型下载指引：%s", modelsDir)
	go openModelsOnboarding(guidePath)
}

// createModelsSkeleton 在 modelsDir 不存在时创建空目录与图文指南。
// 返回是否新建，以及指南文件路径（供启动引导打开）。
func createModelsSkeleton(modelsDir string) (bool, string) {
	if _, err := os.Stat(modelsDir); err == nil {
		return false, ""
	}
	for _, rel := range modelSkeletonDirs {
		dir := filepath.Join(modelsDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			logger.Warn("LunarHarness", "创建模型目录 %s 失败: %v", rel, err)
		}
	}
	guidePath := filepath.Join(modelsDir, modelsGuideFileName)
	if err := os.WriteFile(guidePath, []byte(assets.ModelsGuideHTML()), 0o644); err != nil {
		logger.Warn("LunarHarness", "生成模型下载指南失败: %v", err)
		return true, ""
	}
	return true, guidePath
}

// modelsDirPath 解析模型目录的绝对路径（以可执行文件目录为基准）。
func modelsDirPath() string {
	base := config.LocalDir
	if !filepath.IsAbs(base) {
		root := "."
		if exe, err := os.Executable(); err == nil {
			root = filepath.Dir(exe)
		}
		base = filepath.Join(root, base)
	}
	return filepath.Join(base, "models")
}

// openModelsOnboarding 依次拉起下载页面，最后打开本地图文指南（指南缺失时省略）。
func openModelsOnboarding(guidePath string) {
	time.Sleep(modelsGuideOpenDelay)
	for _, page := range modelDownloadPages {
		browser.OpenSystemBrowser(page)
		time.Sleep(300 * time.Millisecond)
	}
	if guidePath != "" {
		browser.OpenSystemBrowser(fileURL(guidePath))
	}
}

// fileURL 把本地路径转成 file:// URL，路径含空格时也能被系统浏览器正确打开。
func fileURL(path string) string {
	slash := filepath.ToSlash(path)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	return (&url.URL{Scheme: "file", Path: slash}).String()
}

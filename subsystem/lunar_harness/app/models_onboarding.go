package app

// models_onboarding.go 首次启动（模型目录缺失）时的目录骨架初始化。
//
// 只在 local_data/models 不存在时触发：创建各能力目录，并提示用户到
// 「版本管理器 · 模型库」按需下载。这里不再生成指南文件，也不再拉起浏览器。

import (
	"os"
	"path/filepath"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
)

// modelSkeletonDirs 模型目录骨架：与程序实际读取的路径保持一致。
var modelSkeletonDirs = []string{
	"bedrock",
	"gif",
	"image_generation",
	"live2d",
	"minimax_music3",
	"primary_reasoning",
	"priori_routing_tool",
	"speech_generation",
	"webm",
}

// ensureModelsSkeleton 模型目录缺失时创建空骨架，并给出下载入口提示。
func ensureModelsSkeleton() {
	modelsDir := modelsDirPath()
	if _, err := os.Stat(modelsDir); err == nil {
		return
	}
	for _, rel := range modelSkeletonDirs {
		dir := filepath.Join(modelsDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			logger.Warn("LunarHarness", "创建模型目录 %s 失败: %v", rel, err)
		}
	}
	logger.Info("LunarHarness", "未找到模型目录，已创建空骨架：%s；需要模型时请在「版本管理器 · 模型库」下载", modelsDir)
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
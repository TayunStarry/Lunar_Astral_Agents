package httpapi

// background.go 随机背景图出口。
//
// 背景图库随可执行文件发布（assets/frontend/background），不再读取 local_data 下的图片目录，
// 也不回退到网络图片：随机图完全来自内嵌资源。

import (
	"net/http"

	assets "LunarSubsystem/AssetsEmbed"
	"LunarSubsystem/LunarHarness/engine/console/logger"
)

// RandomBackgroundHandler 从内嵌背景图库随机输出一张图片
func RandomBackgroundHandler(w http.ResponseWriter, _ *http.Request) {
	name, data, contentType, err := assets.RandomBackground()
	if err != nil {
		logger.Warn("FileManager", "获取随机背景图失败: %v", err)
		http.Error(w, "没有可用的背景图片", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", contentType)
	// 每次请求都要换图，禁止浏览器缓存
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	if _, writeErr := w.Write(data); writeErr != nil {
		logger.Error("FileManager", "传输背景图 %s 失败: %v", name, writeErr)
	}
}

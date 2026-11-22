package server

// asset_endpoint.go 内嵌图标资源的对外出口。
//
// 群成员默认头像（月华 / 琉璃）必须与窗口图标同源：直接输出 assets 包 go:embed
// 的那份 ico，前端不再保留副本；替换图标只需更新 assets/icons 下的文件。

import (
	"net/http"
	"strings"

	"LunarSubsystem/LunarHarness/assets"
)

// AssetIconHandler 输出内嵌图标（GET /assets/icon/<文件名>）
func AssetIconHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}

	name := strings.TrimPrefix(r.URL.Path, AssetsIconPrefix)
	data, err := assets.ReadIcon(name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	writeIcon(w, data)
}

// FaviconHandler 响应浏览器自动发起的 /favicon.ico 请求，统一使用月华图标。
// 各前端页面已显式声明图标；这里兜住浏览器对站点根路径的默认请求，
// 避免它落到月华静态目录里命中一份独立维护的旧副本。
func FaviconHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}

	data, err := assets.ReadIcon(assets.IconDefault)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	writeIcon(w, data)
}

// writeIcon 输出 ico 数据并禁止缓存：图标随可执行文件发布，不让浏览器长期保留旧副本。
func writeIcon(w http.ResponseWriter, data []byte) {
	w.Header().Set("Content-Type", "image/x-icon")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Write(data)
}

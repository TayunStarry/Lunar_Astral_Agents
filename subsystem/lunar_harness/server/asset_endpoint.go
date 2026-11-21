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

	w.Header().Set("Content-Type", "image/x-icon")
	// 与前端静态资源保持一致：图标随可执行文件发布，不让浏览器长期保留旧副本。
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Write(data)
}

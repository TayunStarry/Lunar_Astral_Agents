package server

// static.go 前端静态资源挂载（消息终端 / 移动端 / 琉璃桌面 / 资源库 / 记忆库 / 数据库 / 公共资源）。

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strings"

	"LunarSubsystem/AssetsEmbed"
	"LunarSubsystem/LunarHarness/engine/console/logger"
)

// 前端静态挂载路径
const (
	// DesktopPrefix 琉璃桌面的挂载前缀（月华消息终端占用根路径 /）
	DesktopPrefix = "/desktop/"
	// MobilePrefix 月华移动端的挂载前缀
	MobilePrefix = "/mobile/"
	// LibraryPrefix 资源库的挂载前缀（只手动打开，不随程序自动弹出）
	LibraryPrefix = "/library/"
	// MemoryPrefix 记忆库内容管理的挂载前缀（与 /memory/ 数据端点分开，避免静态资源与 API 抢路径）
	MemoryPrefix = "/memory-ui/"
	// DatabasePrefix 数据库管理的挂载前缀（与 /database/api/ 数据端点分开）
	DatabasePrefix = "/database-ui/"
	// AssetsPrefix 前端公共资源的挂载前缀（共享 ES Module / 第三方依赖 / 渲染引擎）
	AssetsPrefix = "/assets/"
	// LicensesPrefix 内嵌许可证全文的挂载前缀（项目许可证与第三方许可证）
	LicensesPrefix = "/licenses/"
)

// noStoreHandler 为静态文件响应补齐缓存控制头。
//
// 背景：各前端都经 http.FileServer 提供内嵌资源，而内嵌文件的 ModTime 恒为零值、
// 且不带 ETag。浏览器据此可长期复用旧副本，于是"后端已换新前端、浏览器仍在跑旧 JS"。
// 前端资源体积很小，这里统一禁止缓存，保证刷新即取到与二进制一致的版本。
func noStoreHandler(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("Expires", "0")
		h.ServeHTTP(w, r)
	})
}

// DesktopEntryPath 桌面 WebView 的入口路径（带一次性进程令牌）。
// 网页端不按窗口宽度切换桌面 / 移动布局，入口由服务端严格判定。
func DesktopEntryPath() string {
	return "/?ui=desktop&token=" + desktopEntryToken
}

// generateDesktopEntryToken 生成桌面入口令牌（32 位十六进制）。
func generateDesktopEntryToken() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		// 随机源不可用时退回固定串；令牌只用于本机 WebView 入口判定
		return "fallback"
	}
	return hex.EncodeToString(buf)
}

// desktopEntryRequested 是否为桌面 WebView 的入口请求：
//   - HTTPS 桥接（X-Forwarded-Proto=https）一律拒绝，远端只能使用移动端；
//   - 必须显式携带 ui=desktop 与本次进程的入口令牌。
func desktopEntryRequested(r *http.Request) bool {
	if strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return false
	}
	if r.URL.Query().Get("ui") != "desktop" {
		return false
	}
	return r.URL.Query().Get("token") == desktopEntryToken
}

// desktopEntryOnly 只放行桌面 WebView 的入口文档请求，其余入口请求重定向到移动端。
// 静态资源（/js、/css 等）不受影响，桌面页面仍可正常加载自己的依赖。
func desktopEntryOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			if !desktopEntryRequested(r) {
				http.Redirect(w, r, MobilePrefix, http.StatusFound)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// registerStatic 挂载全部前端静态资源。
func registerStatic(mux *http.ServeMux, roots StaticRoots) {
	// ==== 月华消息终端：根路径 ====
	// 桌面端只允许本机 WebView 带令牌打开；普通浏览器 / HTTPS 桥接统一进入移动端。
	// noStoreHandler 必须在 FileServer 之前设置响应头；http.ServeContent 不会覆盖已设置的
	// Cache-Control，因此"禁止缓存"对 HTML / JS / CSS 全部生效。
	if roots.Lunar != nil {
		mux.Handle("/", noStoreHandler(desktopEntryOnly(http.FileServer(roots.Lunar))))
	} else {
		logger.Warn("LunarHarness", "月华前端静态资源未就绪，根路径暂不可访问")
	}

	mountSubtree(mux, MobilePrefix, roots.Mobile, "月华移动端")
	mountSubtree(mux, DesktopPrefix, roots.Crystal, "琉璃桌面")
	mountSubtree(mux, LibraryPrefix, roots.Library, "资源库")
	mountSubtree(mux, MemoryPrefix, roots.Memory, "记忆库")
	mountSubtree(mux, DatabasePrefix, roots.Database, "数据库")

	// ==== 前端公共资源：共享 ES Module 与第三方依赖 ====
	// 内嵌在 assets 包，三端与扩展包共用一份；/assets/icon/ 由图标端点单独响应。
	public := http.FS(assets_embed.FrontendFS())
	mountSubtree(mux, AssetsPrefix, public, "前端公共资源")

	// ==== 许可证：随二进制内嵌，提供只读访问 ====
	mountSubtree(mux, LicensesPrefix, http.FS(assets_embed.LicensesFS()), "开源许可证")
}

// mountSubtree 以子树方式挂载一个前端，并为不带斜杠的前缀补一次重定向。
func mountSubtree(mux *http.ServeMux, prefix string, files http.FileSystem, label string) {
	if files == nil {
		logger.Warn("LunarHarness", "%s静态资源未就绪，%s 暂不可访问", label, prefix)
		return
	}
	mux.Handle(prefix, noStoreHandler(http.StripPrefix(prefix, http.FileServer(files))))
	base := strings.TrimSuffix(prefix, "/")
	mux.HandleFunc(base, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, prefix, http.StatusMovedPermanently)
	})
}

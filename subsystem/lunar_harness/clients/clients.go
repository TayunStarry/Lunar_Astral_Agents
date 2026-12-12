// Package clients 收纳六个前端的静态资源投影。
//
// 六个前端是同一类东西（可被挂载的静态站点），资源本体统一由
// subsystem/assets_embed 嵌入（clients/ 域），本包只把它们投影成 http.FileSystem：
//
//	crystal   琉璃桌面（挂载于 /desktop/，含 file-runner/ 编辑运行等内置子页）
//	lunar     月华消息终端（挂载于 /）
//	mobile    月华移动端（挂载于 /mobile/）
//	library   资源库（挂载于 /library/，手动打开、不随程序自动弹出）
//	memory    记忆库内容管理（挂载于 /memory-ui/，由前端群聊入口手动打开）
//	database  数据库管理（挂载于 /database-ui/，由前端群聊入口手动打开）
//
// 安卓客户端的 Web 前端不在这里：它随 APK 打包，由安卓进程内的专用
// HTTP 容器提供页面并代理后端接口，不占用后端的静态路由。
//
// 前端公共资源（桌面端与移动端共用的 ES Module、第三方前端依赖与渲染引擎）
// 在 assets_embed 的 frontend/ 域，由 assets_embed.FrontendFS 统一挂载于 /assets/。
package clients

import (
	"net/http"

	"LunarSubsystem/AssetsEmbed"
)

// CrystalFS 琉璃桌面的静态文件系统（crystal/ 子树）。
// 由装配层经 server.StaticRoots 挂载于 /desktop/。
func CrystalFS() http.FileSystem {
	return clientFS(assets_embed.ClientCrystal)
}

// LunarFS 月华消息终端的静态文件系统（lunar/ 子树）。
// 由装配层经 server.StaticRoots 挂载于根路径 /。
func LunarFS() http.FileSystem {
	return clientFS(assets_embed.ClientLunar)
}

// MobileFS 月华移动端的静态文件系统（mobile/ 子树）。
// 由装配层经 server.StaticRoots 挂载于 /mobile/。
func MobileFS() http.FileSystem {
	return clientFS(assets_embed.ClientMobile)
}

// LibraryFS 资源库的静态文件系统（library/ 子树）。
// 由装配层经 server.StaticRoots 挂载于 /library/，只能由用户手动打开。
func LibraryFS() http.FileSystem {
	return clientFS(assets_embed.ClientLibrary)
}

// MemoryFS 记忆库内容管理前端的静态文件系统（memory/ 子树）。
// 由装配层经 server.StaticRoots 挂载于 /memory-ui/，由前端群聊入口按需打开。
func MemoryFS() http.FileSystem {
	return clientFS(assets_embed.ClientMemory)
}

// DatabaseFS 数据库管理前端的静态文件系统（database/ 子树）。
// 由装配层经 server.StaticRoots 挂载于 /database-ui/，由前端群聊入口按需打开。
func DatabaseFS() http.FileSystem {
	return clientFS(assets_embed.ClientDatabase)
}

// clientFS 把统一资源模块里的站点子树投影为静态文件系统。
//
// 站点名写错时源模块会 panic（启动瞬间暴露），不会把前端悄悄变成一片 404。
func clientFS(name string) http.FileSystem {
	return http.FS(assets_embed.ClientFS(name))
}

// Package clients 收纳六个前端的静态资源，并统一负责它们的内嵌与 http.FileSystem 投影。
//
// 六个前端是同一类东西（可被挂载的静态站点），因此集中在 clients/ 一处收纳：
//
//	clients/lunar/     月华消息终端（挂载于 /）
//	clients/mobile/    月华移动端（挂载于 /mobile/）
//	clients/crystal/   琉璃桌面（挂载于 /desktop/，含 file-runner/ 编辑运行等内置子页）
//	clients/library/   资源库（挂载于 /library/，手动打开、不随程序自动弹出）
//	clients/memory/    记忆库内容管理（挂载于 /memory-ui/，由前端群聊入口手动打开）
//	clients/database/  数据库管理（挂载于 /database-ui/，由前端群聊入口手动打开）
//
// 前端公共资源（桌面端与移动端共用的 ES Module、第三方前端依赖与渲染引擎）
// 已扁平并入 assets 包，由 assets.FrontendFS 统一挂载于 /assets/。
//
// 归属原则：一个 go:embed 指令只能嵌入**本包目录之下**的文件，所以"资源树"与
// "内嵌它的包"必须同处一层。clients 包落在 clients/clients.go 正是为此——
// 资源在 clients/ 下，内嵌与投影代码也在 clients/ 下，两者不可能错位。
package clients

import (
	"embed"
	"io/fs"
	"net/http"
)

// EmbeddedFiles 内嵌的前端资源子树
//
// 注意：go:embed 的模式必须与下方 subFS 的子树名逐字一致。
// 历史缺陷正是两边不一致——指令写 `web/*`，读取方却按 "assets/xxx" 取，
// go 编译器与 tsc 都不报错，只有真跑一遍 handler 才暴露 500。
//
//go:embed crystal/* lunar/* mobile/* library/* memory/* database/*
var EmbeddedFiles embed.FS

// CrystalFS 琉璃桌面的静态文件系统（crystal/ 子树）。
// 由装配层经 server.StaticRoots 挂载于 /desktop/。
func CrystalFS() http.FileSystem {
	return subFS("crystal")
}

// LunarFS 月华消息终端的静态文件系统（lunar/ 子树）。
// 由装配层经 server.StaticRoots 挂载于根路径 /。
func LunarFS() http.FileSystem {
	return subFS("lunar")
}

// MobileFS 月华移动端的静态文件系统（mobile/ 子树）。
// 由装配层经 server.StaticRoots 挂载于 /mobile/。
func MobileFS() http.FileSystem {
	return subFS("mobile")
}

// LibraryFS 资源库的静态文件系统（library/ 子树）。
// 由装配层经 server.StaticRoots 挂载于 /library/，只能由用户手动打开。
func LibraryFS() http.FileSystem {
	return subFS("library")
}

// MemoryFS 记忆库内容管理前端的静态文件系统（memory/ 子树）。
// 由装配层经 server.StaticRoots 挂载于 /memory-ui/，由前端群聊入口按需打开。
func MemoryFS() http.FileSystem {
	return subFS("memory")
}

// DatabaseFS 数据库管理前端的静态文件系统（database/ 子树）。
// 由装配层经 server.StaticRoots 挂载于 /database-ui/，由前端群聊入口按需打开。
func DatabaseFS() http.FileSystem {
	return subFS("database")
}

// subFS 把内嵌文件系统投影为某个前端子树的根。
//
// 子树名写错时 fs.Sub 会返回错误而不是空树；此处直接 panic —— 子树名与 go:embed 模式同处一个文件，一旦改漏应当在启动瞬间炸掉，而不是把前端
// 悄悄变成一片 404。
func subFS(dir string) http.FileSystem {
	sub, err := fs.Sub(EmbeddedFiles, dir)
	if err != nil {
		panic("clients: 内嵌前端子树 [" + dir + "] 不存在（检查 clients.go 的 go:embed 模式）: " + err.Error())
	}
	return http.FS(sub)
}

package assets

// frontend.go 前端公共资源的内嵌与投影。
//
// 原先分散在 clients/shared（两端共用 ES Module）与 clients/reliance（第三方前端依赖）
// 两个目录，现已扁平合并到本包：共享模块是 core/、styles/、desktop.js，
// 第三方依赖直接以包名落位（fontAwesome/、katex/、marked.min.js …）。
//
// 这里只嵌入**对外可访问**的子树：Go 源码与 icons/ 不进入静态资源树，
// 图标仍由 /assets/icon/ 端点按文件名输出。

import (
	"embed"
	"io/fs"
)

//go:embed desktop.js core styles background
//go:embed action_matcher.js echarts.min.js marked.min.js mermaid.min.js qrcode.min.js ws_bridge.js
//go:embed fontAwesome highlight katex multimedia_preview music_player tool_viewer
//go:embed lunar.atlas_engine lunar.gif_engine lunar.live2d_engine lunar.rendering_engine
var frontendFS embed.FS

// FrontendFS 返回前端公共资源树（挂载于 /assets/，三端与扩展包共用一份）。
func FrontendFS() fs.FS {
	return frontendFS
}

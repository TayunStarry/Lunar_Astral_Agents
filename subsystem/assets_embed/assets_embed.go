// Package assets_embed 是全部子系统共用的**唯一**内嵌资源入口。
//
// 定位：内嵌资源（随可执行文件发布的静态前端、图标、音频、提示词、注入脚本、
// 端点文档、默认模型配置）在本模块的 assets/ 目录下统一收纳，并由本文件里的
// 一条 go:embed 指令打进二进制。其他子系统不再各自声明 go:embed，只通过本包
// 的接口取资源。
//
// 为什么集中：
//   - go:embed 只能嵌入**本包目录之下**的文件，一旦"资源在哪、嵌入代码在哪"
//     分散到各子系统，就会出现同一份资源被两个包各嵌一遍、或者资源搬家后
//     嵌入指令忘记同步、启动才炸的问题；
//   - 发布版不含源码目录，资源必须随二进制走，资源布局因此属于程序契约的一部分，
//     集中一处才能被一处测试守住。
//
// 调用规范（任何子系统都适用）：
//  1. 需要内嵌资源时，import 本包，按下表的域取子树或读文件，不要自行 go:embed；
//  2. 需要"某个域内的某个文件"时用 ReadFile / ReadString，需要挂到 http 上时用
//     Sub 或 FS 交给 http.FS；
//  3. 新增资源域时，在 constants 里登记域常量、补一个域访问器，
//     并在 assets_embed_test.go 的域清单里加一条——测试会校验每个域都存在且非空。
//
// 资源域布局（assets/ 之下）：
//
//	frontend/  前端公共资源（core、styles、第三方依赖、渲染引擎、背景图库）
//	clients/   六个前端站点（crystal、lunar、mobile、library、memory、database）
//	icons/     窗口与应用图标
//	voice/     提示音与 TTS 参考音色
//	guide/     离线文档（模型下载指南）
//	prompts/   人格与智能体提示词
//	ltpxhost/  页面注入型智能体脚本
//	server/    生成的端点自述文档
//	config/    运行时默认模型配置
//	licenses/  项目许可证与第三方许可证登记、全文
//	version_manager/ 版本管理器界面（web/）与内嵌模型链接表（catalog/）
package assets_embed

import (
	"embed"
	"fmt"
	"io/fs"
	"path"
)

// assets 是唯一的内嵌资源树，编译期打进所有依赖本模块的二进制。
//
// 用 all: 前缀是为了把将来可能出现的、以 "." 或 "_" 开头的资源文件也纳入，
// 避免"文件在仓库里、二进制里没有"这类只能靠运行期才暴露的缺口。
//
//go:embed all:assets
var assets embed.FS

// root 是 assets/ 这一层的子文件系统，所有对外接口都以它为根。
var root = mustSub(assets, "assets")

// 资源域常量。取子树、读文件都以此为准，不要在调用方硬编码目录名。
const (
	DomainFrontend       = "frontend"
	DomainClients        = "clients"
	DomainIcons          = "icons"
	DomainVoice          = "voice"
	DomainGuide          = "guide"
	DomainPrompts        = "prompts"
	DomainLtpx           = "ltpxhost"
	DomainServer         = "server"
	DomainConfig         = "config"
	DomainLicenses       = "licenses"
	DomainVersionManager = "version_manager"
)

// FS 返回全量内嵌资源树（以 assets/ 为根）。
//
// 只有确实需要跨域遍历时才用它；单域读取请用 Sub 或具体域的访问器。
func FS() fs.FS { return root }

// Sub 返回某个资源域的子树。
//
// 域不存在时返回错误而不是空树——空树会让 http.FS 静默 404，
// 比启动即失败难排查得多。
func Sub(domain string) (fs.FS, error) {
	if !fs.ValidPath(domain) || domain == "." {
		return nil, fmt.Errorf("assets_embed: 资源域名非法: %q", domain)
	}
	sub, err := fs.Sub(root, domain)
	if err != nil {
		return nil, fmt.Errorf("assets_embed: 资源域 %s 不存在: %w", domain, err)
	}
	return sub, nil
}

// MustSub 是 Sub 的启动期版本：域缺失说明二进制与代码不一致，直接 panic。
func MustSub(domain string) fs.FS {
	sub, err := Sub(domain)
	if err != nil {
		panic(err)
	}
	return sub
}

// ReadFile 读取某个资源域内的文件（name 相对域根，如 icons/icon.ico 取
// ReadFile(DomainIcons, "icon.ico")）。
func ReadFile(domain, name string) ([]byte, error) {
	if name == "" || !fs.ValidPath(name) {
		return nil, fmt.Errorf("assets_embed: 资源路径非法: %q", name)
	}
	data, err := fs.ReadFile(root, path.Join(domain, name))
	if err != nil {
		return nil, fmt.Errorf("assets_embed: 资源 %s/%s 不存在: %w", domain, name, err)
	}
	return data, nil
}

// ReadString 与 ReadFile 相同，按 UTF-8 文本返回。
func ReadString(domain, name string) (string, error) {
	data, err := ReadFile(domain, name)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// mustSub 只在包初始化时使用：目录名与嵌入指令同处一文件，写错应当在启动瞬间炸掉。
func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic("assets_embed: 内嵌资源根 " + dir + " 不存在（检查 assets_embed.go 的 go:embed 指令）: " + err.Error())
	}
	return sub
}

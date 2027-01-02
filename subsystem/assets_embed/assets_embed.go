// Package assets_embed 是全部子系统共用的**唯一**内嵌资源入口。
//
// 定位：内嵌资源（随可执行文件发布的静态前端、图标、音频、提示词、注入脚本、
// 端点文档、默认配置、版本管理器界面与模型链接表、许可证）在本模块的 assets/ 目录下统一收纳，
// 并按资源域分别声明 go:embed 打入二进制。其他子系统不再各自声明 go:embed，
// 只通过本包的接口取资源。
//
// 为什么分域嵌入：
//   - go:embed 只能嵌入**本包目录之下**的文件，资源集中一处才能被一处测试守住；
//   - 每个资源域使用独立的 embed 变量，访问器直接引用对应变量。Go 链接器会裁剪
//     未被引用的变量，因此只使用少量域的二进制（例如版本管理器）不会携带整套前端、
//     提示词与音频资源；如果它们共用一个全量变量，则任何依赖本包的二进制都会背满全量资源；
//   - 需要跨域访问时仍可用 Sub / ReadFile / FS，但调用这些通用入口会引入全部通用资源域
//     （许可证与单文件端点文档不归属任何资源域，不会被通用入口带入）。
//
// 调用规范（任何子系统都适用）：
//  1. 需要内嵌资源时，import 本包，按下表的域取子树或读文件，不要自行 go:embed；
//  2. 优先使用具体域访问器，链接器才能按域裁剪；需要"某个域内的某个文件"时用
//     ReadFile / ReadString（仅限确需跨域通用的场景），挂到 http 上用域 FS 或 Sub；
//  3. 新增资源域时，在 constants 里登记域常量、补一个域访问器和独立 embed 变量，
//     并在 assets_embed_test.go 的域清单里加一条——测试会校验每个域都存在且非空。
//
// 资源域布局（assets/ 之下）：
//
//	frontend/  前端公共资源（core、styles、第三方依赖、Live2D 视图、背景图库）
//	desktoppet/ 桌宠资源（Win 原生悬浮窗与安卓悬浮窗共用的动作贴图、食物与按键资源）
//	clients/   前端站点（crystal、host、guest、memory、database、version_manager、art_studio）
//	icons/     窗口与应用图标
//	voice/     提示音与 TTS 参考音色
//	prompts/   人格与智能体提示词
//	ltpxhost/  页面注入型智能体脚本
//	config/    运行时默认配置（*.yaml）与版本管理器模型链接表（version_manager/catalog/）
//	performance/ 艺术工坊演出体系运行期静态资源（主持动作帧、背景与站位清单、BGM 曲库）
//	endpoint_docs.gen.json 生成的端点自述文档（位于 assets/ 根，不归属任何资源域）
//	licenses/  项目许可证与第三方许可证登记、全文（不纳入通用资源域，仅版本管理器通过
//	           LicensesFS / ReadLicense 提供）
package assets_embed

import (
	"embed"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"time"
)

// 每个资源域一个独立 embed 变量：只有被访问器实际引用的变量才会留在最终二进制里。
// all: 前缀保留嵌入以 "." 或 "_" 开头的资源文件，避免"仓库里有、二进制里没有"。
//
//go:embed all:assets/frontend
var frontendAssets embed.FS

// 背景预设（星月之树两张主推图与四张轻量 WebP）是主程序与版本管理器共用的公共图库；
// 单独嵌入同一路径，只取背景的二进制（如版本管理器）不会连带整个 frontend 域。
//
//go:embed assets/frontend/background/tree-water.webp assets/frontend/background/tree-fire.webp assets/frontend/background/mist.webp assets/frontend/background/moonsea.webp assets/frontend/background/starfield.webp assets/frontend/background/ink.webp
var frontendTreeAssets embed.FS

//go:embed all:assets/desktoppet
var desktoppetAssets embed.FS

//go:embed all:assets/clients
var clientsAssets embed.FS

// 版本管理器界面收纳在 clients/version_manager，但单独嵌入同一子树：
// 版本管理器只引用本变量，链接器不会连带其余前端站点；通用 ClientsFS 仍覆盖完整 clients/ 域。
//
//go:embed all:assets/clients/version_manager
var versionManagerClientAssets embed.FS

// 艺术工坊界面收纳在 clients/art_studio，同样单独嵌入同一子树：
// 艺术工坊只引用本变量，链接器不会连带其余前端站点；通用 ClientsFS 仍覆盖完整 clients/ 域。
//
//go:embed all:assets/clients/art_studio
var artStudioClientAssets embed.FS

//go:embed all:assets/icons
var iconsAssets embed.FS

//go:embed all:assets/voice
var voiceAssets embed.FS

//go:embed all:assets/prompts
var promptsAssets embed.FS

//go:embed all:assets/ltpxhost
var ltpxAssets embed.FS

// 端点自述文档位于 assets/ 根目录，不归属任何资源域；由 lunar_harness 的 cmd/endpointdocs 生成。
//
//go:embed assets/endpoint_docs.gen.json
var endpointDocsAssets embed.FS

//go:embed all:assets/config
var configAssets embed.FS

// 版本管理器模型链接表收纳在 config/version_manager/catalog，单独嵌入：
// 版本管理器只引用本变量，不会携带运行时配置模板；通用 ConfigFS 仍覆盖完整 config/ 域。
//
//go:embed assets/config/version_manager/catalog/models.yaml
var versionManagerCatalogAssets embed.FS

// 许可证资源仅版本管理器使用：不纳入通用资源域（Sub / FS），只通过 LicensesFS / ReadLicense 提供。
//
//go:embed all:assets/licenses
var licensesAssets embed.FS

// 演出体系运行期静态资源（主持动作帧、16:9 背景与站位清单、BGM 曲库）。
// 独立嵌入 performance 子树，不会携带前端站点与其他域。
//
//go:embed all:assets/performance
var artStudioPerformanceAssets embed.FS

// 资源域常量。取子树、读文件都以此为准，不要在调用方硬编码目录名。
const (
	DomainFrontend    = "frontend"
	DomainDesktoppet  = "desktoppet"
	DomainClients     = "clients"
	DomainIcons       = "icons"
	DomainVoice       = "voice"
	DomainPrompts     = "prompts"
	DomainLtpx        = "ltpxhost"
	DomainConfig      = "config"
	DomainPerformance = "performance"
)

// domainEmbed 返回资源域对应的 embed 变量与它在包目录下的路径前缀。
// 注意：只有通用入口使用它；具体域访问器必须直接引用对应变量，避免拖入其他域。
func domainEmbed(domain string) (embed.FS, string, error) {
	switch domain {
	case DomainFrontend:
		return frontendAssets, "assets/frontend", nil
	case DomainDesktoppet:
		return desktoppetAssets, "assets/desktoppet", nil
	case DomainClients:
		return clientsAssets, "assets/clients", nil
	case DomainIcons:
		return iconsAssets, "assets/icons", nil
	case DomainVoice:
		return voiceAssets, "assets/voice", nil
	case DomainPrompts:
		return promptsAssets, "assets/prompts", nil
	case DomainLtpx:
		return ltpxAssets, "assets/ltpxhost", nil
	case DomainConfig:
		return configAssets, "assets/config", nil
	case DomainPerformance:
		return artStudioPerformanceAssets, "assets/performance", nil
	}
	return embed.FS{}, "", fmt.Errorf("assets_embed: 资源域 %s 不存在", domain)
}

// FS 返回跨全部资源域的只读视图（以资源域名为第一层目录）。
//
// 只有确实需要跨域遍历时才用它；单域读取请用具体域访问器或 Sub。
// 调用 FS 会引入全部资源域，轻量二进制不要使用。
func FS() fs.FS { return allDomainsFS{} }

// Sub 返回某个资源域的子树。
//
// 域不存在时返回错误而不是空树——空树会让 http.FS 静默 404，
// 比启动即失败难排查得多。调用 Sub 会引入全部资源域；已知域名时优先用具体域访问器。
func Sub(domain string) (fs.FS, error) {
	if !fs.ValidPath(domain) || domain == "." {
		return nil, fmt.Errorf("assets_embed: 资源域名非法: %q", domain)
	}
	src, root, err := domainEmbed(domain)
	if err != nil {
		return nil, err
	}
	sub, err := fs.Sub(src, root)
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
// ReadFile(DomainIcons, "icon.ico")）。调用它同样会引入全部资源域。
func ReadFile(domain, name string) ([]byte, error) {
	if name == "" || !fs.ValidPath(name) {
		return nil, fmt.Errorf("assets_embed: 资源路径非法: %q", name)
	}
	src, root, err := domainEmbed(domain)
	if err != nil {
		return nil, err
	}
	data, err := fs.ReadFile(src, path.Join(root, name))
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

// mustSubEmbed 把单个域 embed 变量切成子目录，供具体域访问器使用。
func mustSubEmbed(src embed.FS, dir string) fs.FS {
	sub, err := fs.Sub(src, dir)
	if err != nil {
		panic("assets_embed: 内嵌资源目录不存在（检查 assets_embed.go 的分域 go:embed 指令）: " + err.Error())
	}
	return sub
}

// readEmbedded 从单个域 embed 变量读取文件；该函数只接收调用方传入的变量，
// 自身不会引用其他域。
func readEmbedded(src embed.FS, domain, name string) ([]byte, error) {
	if name == "" || !fs.ValidPath(name) {
		return nil, fmt.Errorf("assets_embed: 资源路径非法: %q", name)
	}
	full := "assets/" + domain + "/" + name
	data, err := fs.ReadFile(src, full)
	if err != nil {
		return nil, fmt.Errorf("assets_embed: 资源 %s/%s 不存在: %w", domain, name, err)
	}
	return data, nil
}

// allDomainsFS 把各资源域拼成一个只读文件系统，供 FS() 使用。
type allDomainsFS struct{}

var allDomainOrder = []string{
	DomainFrontend, DomainDesktoppet, DomainClients, DomainIcons, DomainVoice,
	DomainPrompts, DomainLtpx, DomainConfig, DomainPerformance,
}

func (allDomainsFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if name == "." {
		return &allDomainsDir{}, nil
	}
	domain, rest, _ := strings.Cut(name, "/")
	sub, err := Sub(domain)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	if rest == "" {
		return sub.Open(".")
	}
	return sub.Open(rest)
}

func (allDomainsFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
	}
	if name == "." {
		entries := make([]fs.DirEntry, 0, len(allDomainOrder))
		for _, domain := range allDomainOrder {
			entries = append(entries, allDomainEntry(domain))
		}
		return entries, nil
	}
	domain, rest, _ := strings.Cut(name, "/")
	sub, err := Sub(domain)
	if err != nil {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}
	if rest == "" {
		return fs.ReadDir(sub, ".")
	}
	return fs.ReadDir(sub, rest)
}

func (allDomainsFS) ReadFile(name string) ([]byte, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrInvalid}
	}
	domain, rest, _ := strings.Cut(name, "/")
	if rest == "" {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrInvalid}
	}
	sub, err := Sub(domain)
	if err != nil {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrNotExist}
	}
	return fs.ReadFile(sub, rest)
}

type allDomainsDir struct{}

func (*allDomainsDir) Stat() (fs.FileInfo, error) { return allDomainInfo{name: "."}, nil }
func (*allDomainsDir) Read([]byte) (int, error)   { return 0, io.EOF }
func (*allDomainsDir) Close() error               { return nil }
func (*allDomainsDir) ReadDir(int) ([]fs.DirEntry, error) {
	entries, _ := (allDomainsFS{}).ReadDir(".")
	return entries, nil
}

type allDomainEntry string

func (e allDomainEntry) Name() string               { return string(e) }
func (allDomainEntry) IsDir() bool                  { return true }
func (allDomainEntry) Type() fs.FileMode            { return fs.ModeDir }
func (e allDomainEntry) Info() (fs.FileInfo, error) { return allDomainInfo{name: string(e)}, nil }

type allDomainInfo struct{ name string }

func (i allDomainInfo) Name() string     { return i.name }
func (allDomainInfo) Size() int64        { return 0 }
func (allDomainInfo) Mode() fs.FileMode  { return fs.ModeDir | 0o555 }
func (allDomainInfo) ModTime() time.Time { return time.Time{} }
func (allDomainInfo) IsDir() bool        { return true }
func (allDomainInfo) Sys() any           { return nil }

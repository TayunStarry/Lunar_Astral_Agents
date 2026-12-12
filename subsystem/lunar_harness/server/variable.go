package server

import (
	"net/http"

	"LunarSubsystem/LunarHarness/engine/dbadmin"
	"LunarSubsystem/LunarHarness/engine/library"
	media "LunarSubsystem/LunarHarness/engine/media/httpapi"
	image "LunarSubsystem/LunarHarness/engine/multimodal/httpapi"
	file "LunarSubsystem/LunarHarness/engine/persistence/httpapi"
	"LunarSubsystem/LunarHarness/server/ltpxhost"
	"LunarSubsystem/SelenodeRuntime/endpoints"
)

// LibraryChannel 资源库前端接入的 WebSocket 频道名（与 app 层 libraryTerminalChannel 一致）。
const LibraryChannel = "library"

// AssetsIconPrefix 内嵌图标资源的挂载前缀。
// 群成员默认头像与窗口图标共用 assets_embed 的 icons 资源域。
const AssetsIconPrefix = "/assets/icon/"

// httpMux HTTP 路由复用器实例（Start 中创建）
var httpMux *http.ServeMux

// desktopEntryToken 桌面 WebView 入口令牌（每次进程启动重新生成）。
// 只有持有该令牌的 http 请求才允许打开桌面端 Web；HTTPS 桥接与普通浏览器一律进入移动端。
var desktopEntryToken = generateDesktopEntryToken()

// OpenDesktopWindowFunc 打开前端桌面窗口的注入钩子。
// 窗口规格（URL / 标题 / 尺寸 / 图标）归装配层持有，server 只做请求转发与错误回传。
var OpenDesktopWindowFunc func(id string) error

// CloseDesktopWindowFunc 关闭前端桌面窗口的注入钩子。
var CloseDesktopWindowFunc func(id string) error

// systemEndpoints 宿主自有端点（自述 / 窗口 / 消息 / 资源 / 数据库 / 截图 / 代理 / 工具包）。
//
// 推理引擎的端点不在这里：它们由 SelenodeRuntime 的 endpoints.Routes 提供，
// 宿主只引用、不实现。本字面量仍由端点自述文档生成器解析（-var systemEndpoints）。
var systemEndpoints = []SystemEndpoint{
	// ==================== 宿主平台（自述 / 窗口） ====================
	{Path: "/api-docs", Handler: docsHandler, Method: "GET", Description: "服务自述文档"},
	{Path: "/window/open", Handler: WindowOpenHandler, Method: "POST", Description: "打开前端窗口（id: chat/crystal/library/memory/database/float）"},
	{Path: "/window/close", Handler: WindowCloseHandler, Method: "POST", Description: "关闭前端窗口（id: crystal/library/memory/database/float；chat 为主窗口不支持关闭）"},
	{Path: "/renderer/options", Handler: RendererOptionsHandler, Method: "GET", Description: "人物渲染引擎可用列表（atlas/bedrock/live2d/gif，仅返回本机已具备模型资源的引擎）"},
	{Path: "/config/read/", Handler: ConfigReadHandler, Method: "GET", Description: "读取配置文件（YAML 转 JSON；name: general/painter/archive/layout/labels/bilibili/forum/napcat/user/release）"},
	{Path: "/config/write/", Handler: ConfigWriteHandler, Method: "POST", Description: "覆盖写入配置文件（JSON 转 YAML，写入前按结构校验）"},

	// ==================== 消息队列 ====================
	{Path: "/write/message", Handler: messageBatchHandler, Method: "POST", Description: "消息写入队列（文本/六类内容信封数组）"},
	{Path: "/chat/history", Handler: file.ChatHistoryHandler, Method: "GET", Description: "聊天历史游标拉取（since 为客户端本地最新时间戳，只返回不早于它的记录；before 为向上翻页游标，只返回严格早于它的记录；两者互斥，最多 limit 条）"},
	{Path: "/media/video-platform-hosts", Handler: mediaPlatformHostsHandler, Method: "GET", Description: "共享视频平台域名表（前端抽取 webpage 信封时声明 web_video 的唯一来源）"},

	// ==================== 应用与资源 ====================
	{Path: "/assets/icon/", Handler: AssetIconHandler, Method: "GET", Description: "内嵌图标资源（群成员默认头像，与窗口图标同源）"},
	{Path: "/favicon.ico", Handler: FaviconHandler, Method: "GET", Description: "站点默认图标（月华；兜住浏览器对根路径的自动请求）"},
	{Path: "/avatar/defaults", Handler: image.AvatarDefaultsHandler, Method: "GET", Description: "头像绘制默认正/负面提示词（读取 prompts/avatarPortrait.md）"},
	{Path: "/avatar/users", Handler: file.UserAvatarsHandler, Method: "ANY", Description: "用户名到头像地址映射（统一配置 local_data/config/user.yaml 的 avatars 段；GET 读取 / PUT 写入 / DELETE 删除）"},
	{Path: "/user/profile", Handler: file.UserProfileHandler, Method: "ANY", Description: "用户称呼（统一配置 local_data/config/user.yaml 的 profile.name 段；GET 读取 / PUT 写入）"},
	{Path: "/background", Handler: file.RandomBackgroundHandler, Method: "GET", Description: "随机背景图片（内嵌 frontend/background 图库）"},
	{Path: "/load/application", Handler: ltpxhost.LoadApplicationHandler, Method: "POST", Description: "加载应用"},

	// ==================== 文件操作 ====================
	{Path: "/file/write", Handler: file.SaveHandler, Method: "POST", Description: "文件保存（自动登记句柄；判重键为内容哈希 + 扩展名，文件名不参与判定，重复内容收敛到既有实体）"},
	{Path: "/file/read/", Handler: file.ReadHandler, Method: "GET", Description: "文件读取（内容仓库内路径自动续期，失效句柄同步清理）"},
	{Path: "/file/delete/", Handler: file.DeleteHandler, Method: "DELETE", Description: "文件删除（同步移除对应句柄）"},
	{Path: "/file/list/", Handler: file.FileListHandler, Method: "POST", Description: "文件列表（内容仓库内文件返回句柄 / 类型 / 内容哈希）"},
	{Path: "/file/move", Handler: file.MoveHandler, Method: "POST", Description: "文件移动操作（含冲突处理，同步改写句柄路径）"},
	{Path: "/file/resource/admit", Handler: file.ResourceAdmitHandler, Method: "POST", Description: "文本文件句柄入库/刷新（统一句柄体系：按内容哈希 + 扩展名稳定复用）"},
	{Path: "/file/resource/resolve", Handler: file.ResourceResolveHandler, Method: "GET", Description: "按句柄解析资源目录条目（统一句柄体系：不存在返回「句柄无效,文件不存在」）"},

	{Path: "/file/download/", Handler: file.DownloadHandler, Method: "GET", Description: "文件下载"},
	{Path: "/file/preview", Handler: file.PreviewHandler, Method: "GET", Description: "全局文件预览（图片/视频/文本）"},
	{Path: "/file/organize", Handler: file.OrganizeHandler, Method: "POST", Description: "批量文件整理操作"},
	{Path: "/file/hash-rename", Handler: file.HashRenameHandler, Method: "POST", Description: "哈希命名（MD5前16位）"},

	// ==================== 资源库（内嵌前端） ====================
	{Path: "/library/api/tree", Handler: library.TreeHandler, Method: "GET", Description: "资源库递归清单（documents / multimedia / unknown）"},
	{Path: "/library/api/edits", Handler: library.EditsHandler, Method: "GET", Description: "资源库文件状态与最近 10 次操作（支持 since 增量、offset/limit 分页）"},
	{Path: "/library/api/meta", Handler: library.MetaHandler, Method: "GET", Description: "资源库文件详情（入库时间 / 句柄 / 引用积分 / 描述状态）"},
	{Path: "/library/api/rename", Handler: library.RenameHandler, Method: "POST", Description: "资源库重命名（限 3 个存储根）"},
	{Path: "/library/api/move", Handler: library.MoveHandler, Method: "POST", Description: "资源库移动（限 3 个存储根）"},
	{Path: "/library/api/delete", Handler: library.DeleteHandler, Method: "POST", Description: "资源库删除文件（同步清理句柄）"},
	{Path: "/library/api/archive", Handler: library.ArchiveHandler, Method: "GET", Description: "资源库压缩包条目分页（只读元数据，支持 zip / tar / tar.gz / gz）"},

	// ==================== 文件归档（ZIP） ====================
	{Path: "/file/archive", Handler: file.ArchiveHandler, Method: "POST", Description: "文件归档"},
	{Path: "/file/archive/create", Handler: file.CreateZipHandler, Method: "POST", Description: "服务端压缩（支持文件夹）"},
	{Path: "/file/archive/metadata", Handler: file.ZipMetadataHandler, Method: "POST", Description: "ZIP压缩包元数据查询"},
	{Path: "/file/archive/extract", Handler: file.ExtractZipHandler, Method: "POST", Description: "ZIP解压到服务器目录"},

	// ==================== 扩展包与模块 ====================
	{Path: "/file/package/install", Handler: file.InstallPackageHandler, Method: "POST", Description: "安装扩展包"},
	{Path: "/file/package/export", Handler: file.ExportPackageHandler, Method: "POST", Description: "导出扩展包"},
	{Path: "/file/package/delete", Handler: file.DeletePackageHandler, Method: "POST", Description: "删除扩展包"},
	{Path: "/api/packages", Handler: ltpxhost.ScanPackagesHandler, Method: "GET", Description: "扫描包目录"},
	{Path: "/api/module/create", Handler: ltpxhost.ModuleCreateHandler, Method: "POST", Description: "创建模块（URL/路径/ZIP，支持 Mini-LTP 注入智能体）"},
	{Path: "/api/module/inspect", Handler: ltpxhost.ModuleInspectHandler, Method: "POST", Description: "检查 HTML 项目内容（供 AI 生成模块元信息）"},

	// ==================== 控制台数据导出 ====================
	{Path: "/debug/dump/logs", Handler: DataDumpLogsHandler, Method: "POST", Description: "导出原始日志为 JSON Lines（.log）"},
	{Path: "/debug/dump/transcript", Handler: DataDumpTranscriptHandler, Method: "POST", Description: "导出核心智能实况的模型调用轮次（输出/工具序列/时长）为 Markdown（.md）"},
	{Path: "/debug/dump/context", Handler: DataDumpContextHandler, Method: "POST", Description: "导出 Go 智能体上下文/状态为 JSON（dialogue 对话者 / web_search / bilibili / desktop / dialogue_bridging 通讯桥接 / mutual_forum 互助论坛）"},

	// ==================== 知识库与记忆库 ====================
	{Path: "/knowledge/", Handler: file.KnowledgeHandler, Method: "POST", Description: "知识库管理"},
	{Path: "/memory/", Handler: file.MemoryHandler, Method: "ANY", Description: "记忆库（全局类型化读写/条目列举/分组集合管理/重建）"},

	// ==================== 独立数据库管理 ====================
	{Path: "/database/api/list", Handler: dbadmin.ListHandler, Method: "GET", Description: "数据库文件列表（database/ 子树）"},
	{Path: "/database/api/tables", Handler: dbadmin.TablesHandler, Method: "GET", Description: "数据库表与视图清单"},
	{Path: "/database/api/schema", Handler: dbadmin.SchemaHandler, Method: "GET", Description: "单表结构（列 / 主键 / 生成列 / 可写状态）"},
	{Path: "/database/api/schemas", Handler: dbadmin.SchemasHandler, Method: "GET", Description: "全库表结构（自然语言生成 SQL 的上下文）"},
	{Path: "/database/api/rows", Handler: dbadmin.RowsHandler, Method: "ANY", Description: "行数据（GET 分页读取 / POST 新增 / PUT 更新 / DELETE 删除）"},
	{Path: "/database/api/query", Handler: dbadmin.QueryHandler, Method: "POST", Description: "执行一条 SQL（只读查询 + 行级增删改，禁止 DDL 与多语句）"},

	// ==================== 截图与图像处理 ====================
	{Path: "/capture", Handler: image.HandleCapture, Method: "ANY", Description: "统一截图（auto/window/fullscreen/display/region）"},
	{Path: "/capture/displays", Handler: image.HandleGetDisplays, Method: "GET", Description: "屏幕列表"},
	{Path: "/convert/image", Handler: media.ConvertImageHandler, Method: "POST", Description: "单张图片格式转换"},
	{Path: "/convert/batch", Handler: media.BatchConvertHandler, Method: "POST", Description: "批量图片格式转换"},
	{Path: "/convert/list", Handler: media.ListImagesHandler, Method: "POST", Description: "列出文件夹中的图片文件"},
	{Path: "/gguf/metadata", Handler: media.GGUFMetadataHandler, Method: "POST", Description: "GGUF模型元数据解析"},

	// ==================== 代理请求 ====================
	{Path: "/proxy", Handler: proxyHandler, Method: "POST", Description: "代理访问服务"},

	// ==================== LTPX 工具包调度 ====================
	{Path: "/ltpx/tools", Handler: ltpxhost.LTPRemoteToolsHandler, Method: "GET", Description: "拉取工具链（动态扫描包 AtoA 能力）"},
	{Path: "/ltpx/call", Handler: ltpxhost.LTPRemoteCallHandler, Method: "POST", Description: "调用工具（异步受理，立即返回 request_id）"},
	{Path: "/ltpx/result", Handler: ltpxhost.LTPRemoteResultHandler, Method: "POST", Description: "前端包执行完毕后回执结果"},
	{Path: "/mini-ltp-agent.js", Handler: ltpxhost.MiniLTPAgentHandler, Method: "GET", Description: "通用页面操作智能体脚本（Mini-LTP）"},
	{Path: "/shared-input.js", Handler: ltpxhost.SharedInputHandler, Method: "GET", Description: "统一键鼠操作共享模块"},
	{Path: "/self-ltp-agent.js", Handler: ltpxhost.SelfLTPAgentHandler, Method: "GET", Description: "自主页面操作智能体脚本（Self-LTP）"},
}

// SystemEndpoints 统一路由注册表 = 宿主自有端点 + 推理引擎端点。
//
// 推理端点的路径、处理器与说明全部来自 SelenodeRuntime/endpoints：宿主这里只做
// 引用与装配，因此「以宿主为主体编译」与「引擎独立编译」对外暴露的推理面完全一致。
var SystemEndpoints = append(systemEndpoints, selenodeEndpoints()...)

// selenodeEndpoints 把运行时模块的端点清单映射成宿主路由表元素。
func selenodeEndpoints() []SystemEndpoint {
	routes := endpoints.Routes
	out := make([]SystemEndpoint, 0, len(routes))
	for _, route := range routes {
		out = append(out, SystemEndpoint{
			Path:        route.Path,
			Handler:     route.Handler,
			Method:      route.Method,
			Description: route.Description,
		})
	}
	return out
}

// ==== 跨层能力注入（app 装配时接线；server 不反向依赖 chain / agents） ====
//
// 与搜索能力的注入做法一致：server 只声明 handler 需要的函数变量，
// 具体实现由装配层（app）注入。这样 HTTP 层不会 import 编排层与智能体实现。

// MessageBatchHandlerFunc 消息写入队列处理器（装配层注入 chain/persona.MessageBatchHandler）
var MessageBatchHandlerFunc http.HandlerFunc

// LibraryCreationSubmitFunc 资源库创作任务受理（装配层注入文件操作智能体任务入口）
var LibraryCreationSubmitFunc func(req LibraryCreationRequest) (LibraryCreationTask, error)

// LibraryCreationStatusFunc 资源库创作任务状态查询（装配层注入文件操作智能体任务入口）
var LibraryCreationStatusFunc func(taskID string) (LibraryCreationTask, bool)

// LibraryCreationListFunc 资源库创作任务列表（装配层注入文件操作智能体任务入口）
var LibraryCreationListFunc func(limit int) []LibraryCreationTask

// LibraryStoryboardSubmitFunc 演绎任务受理（装配层注入 agents/Storyboard.SubmitTask）
var LibraryStoryboardSubmitFunc func(req LibraryStoryboardRequest) (LibraryStoryboardTask, error)

// LibraryStoryboardStatusFunc 演绎任务状态查询（装配层注入 agents/Storyboard.TaskStatus）
var LibraryStoryboardStatusFunc func(taskID string) (LibraryStoryboardTask, bool)

// LibraryStoryboardListFunc 演绎任务列表（装配层注入 agents/Storyboard.TaskList）
var LibraryStoryboardListFunc func(limit int) []LibraryStoryboardTask

// LibraryStoryboardConfirmFunc 审查稿确认（装配层注入 agents/Storyboard.ConfirmTask）
var LibraryStoryboardConfirmFunc func(taskID, title string, shots []LibraryStoryboardShotInput) (LibraryStoryboardTask, error)

// LibraryStoryboardPauseFunc 暂停演绎任务（装配层注入 agents/Storyboard.PauseTask）
var LibraryStoryboardPauseFunc func(taskID string) (LibraryStoryboardTask, error)

// LibraryStoryboardResumeFunc 继续演绎任务（装配层注入 agents/Storyboard.ResumeTask）
var LibraryStoryboardResumeFunc func(taskID string) (LibraryStoryboardTask, error)

// LibraryStoryboardCancelFunc 终止演绎任务（装配层注入 agents/Storyboard.CancelTask）
var LibraryStoryboardCancelFunc func(taskID, reason string) (LibraryStoryboardTask, error)

// ==== 数据导出类型常量 ====

const (
	// DataDumpLogs 导出原始日志（JSON Lines）
	DataDumpLogs DataDumpKind = "logs"
	// DataDumpTranscript 导出核心智能实况轮次（Markdown）
	DataDumpTranscript DataDumpKind = "transcript"
	// DataDumpContext 导出智能体上下文/状态（JSON，按功能分组）
	DataDumpContext DataDumpKind = "context"
	// DataDumpAgentContext 导出单个智能体的完整调用上下文（Markdown）
	DataDumpAgentContext DataDumpKind = "agent_context"
)

package server

import (
	"encoding/json"
	"net/http"
)

// StaticRoots 前端静态资源根（主控端 / 访客端 / 琉璃桌面 / 记忆库 / 数据库）
type StaticRoots struct {
	// Host 月华主控端（挂载于 /）
	Host http.FileSystem
	// Guest 月华访客端（挂载于 /guest/）
	Guest http.FileSystem
	// Crystal 琉璃桌面（挂载于 /desktop/）
	Crystal http.FileSystem
	// Memory 记忆库内容管理（挂载于 /memory-ui/）
	Memory http.FileSystem
	// Database 数据库管理（挂载于 /database-ui/）
	Database http.FileSystem
}

// Ready 月华主控端与琉璃桌面的静态资源是否均已就绪
func (r StaticRoots) Ready() bool {
	return r.Host != nil && r.Crystal != nil
}

// WindowOpenRequest /window/open 请求体
type WindowOpenRequest struct {
	// ID 目标前端窗口标识（chat / crystal / memory / database / float）
	ID string `json:"id"`
}

// WindowOpenResponse /window/open 响应体
type WindowOpenResponse struct {
	// Success 是否成功
	Success bool `json:"success"`
	// Message 结果说明
	Message string `json:"message"`
}

// MediaPlatformHostsResponse 共享媒体平台域名表响应（前端抽取 webpage 信封时使用）
type MediaPlatformHostsResponse struct {
	// VideoPlatformHosts 共享视频平台域名（与 engine/mediaobject.VideoPlatformHosts 同源）
	VideoPlatformHosts []string `json:"video_platform_hosts"`
}

// ProxyRequest 代理请求结构（/proxy 入参）
type ProxyRequest struct {
	URL         string      `json:"url"`
	RequestInit RequestInit `json:"requestInit"`
}

// RequestInit 请求初始化参数
type RequestInit struct {
	Method      string            `json:"method,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Body        any               `json:"body,omitempty"`
	Redirect    string            `json:"redirect,omitempty"`
	Credentials string            `json:"credentials,omitempty"`
}

// ProxyResponse 代理响应结构
type ProxyResponse struct {
	Status     int               `json:"status"`
	StatusText string            `json:"statusText"`
	Headers    map[string]string `json:"headers"`
	Body       json.RawMessage   `json:"body"`
}

// SystemEndpoint 单条系统端点定义（统一路由注册表的元素）。
// Handler 与 Path 由 server 装配层消费，Method/Description 供 /api-docs 与自检使用。
type SystemEndpoint struct {
	// Path 端点路径（ServeMux 模式，末尾带 / 表示子树匹配）
	Path string `json:"path"`
	// Handler 处理函数
	Handler http.HandlerFunc `json:"handler"`
	// Method 允许的方法（"GET"/"POST"/"ANY" 等，仅文档与自检用途）
	Method string `json:"method"`
	// Description 端点说明（供自述文档展示）
	Description string `json:"description"`
}

// LibraryCreationRequest 创作提交请求体（WS 命令 creation.submit）：资源句柄 + 自然语言描述。
type LibraryCreationRequest struct {
	// Mode assigned（默认，需要 description）或 random（随机目标池自主选题）
	Mode string `json:"mode"`
	// Domain 创作领域：story（故事创作）/ edit（文件编辑）；为空时按描述推断
	Domain string `json:"domain"`
	// Description 自然语言描述
	Description string `json:"description"`
	// Handle 单个目标资源句柄
	Handle string `json:"handle"`
	// Handles 多个目标资源句柄
	Handles []string `json:"handles"`
}

// LibraryCreationTask 创作任务对外状态（提交、查询、推送共用同一结构）。
type LibraryCreationTask struct {
	TaskID    string   `json:"task_id"`
	Mode      string   `json:"mode"`
	Domain    string   `json:"domain,omitempty"`
	Status    string   `json:"status"`
	Stage     string   `json:"stage,omitempty"`
	Progress  int      `json:"progress"`
	Summary   string   `json:"summary,omitempty"`
	Handles   []string `json:"handles,omitempty"`
	Error     string   `json:"error,omitempty"`
	CreatedAt string   `json:"created_at"`
	UpdatedAt string   `json:"updated_at"`
}

// LibraryCreationResponse 提交 / 查询单个任务的响应。
type LibraryCreationResponse struct {
	OK    bool                 `json:"ok"`
	Task  *LibraryCreationTask `json:"task,omitempty"`
	Error string               `json:"error,omitempty"`
}

// LibraryCreationListResponse 最近任务列表响应。
type LibraryCreationListResponse struct {
	OK    bool                  `json:"ok"`
	Tasks []LibraryCreationTask `json:"tasks,omitempty"`
	Error string                `json:"error,omitempty"`
}

// LibraryWSEnvelope 资源库 WebSocket 上行命令信封。
//
// 前端只发这一种上行结构；服务端以 {"type":"library_reply","data":{...}}
// 定向回执到发起命令的连接，id 用于把回执与请求配对。
type LibraryWSEnvelope struct {
	Type   string          `json:"type"`
	ID     string          `json:"id"`
	Action string          `json:"action"`
	Data   json.RawMessage `json:"data,omitempty"`
}

// LibraryWSReply 命令回执；Result 为对应动作的响应体（与 HTTP 接口同构）。
type LibraryWSReply struct {
	ID     string `json:"id"`
	OK     bool   `json:"ok"`
	Error  string `json:"error,omitempty"`
	Result any    `json:"result,omitempty"`
}

// LibraryTaskQuery 按任务标识查询状态 / 列表的通用入参。
type LibraryTaskQuery struct {
	TaskID string `json:"task_id,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// DataDumpKind 数据导出类型
type DataDumpKind string

// DataDumpRequest 一次数据导出请求（TUI 与 HTTP handler 共用同一服务入口）
type DataDumpRequest struct {
	// Kind 导出类型
	Kind DataDumpKind
	// Agent 智能体上下文导出目标（仅 DataDumpContext 使用）
	Agent string
	// IncludeImages 是否保留图片原始 base64（仅 DataDumpContext 使用）
	IncludeImages bool
}

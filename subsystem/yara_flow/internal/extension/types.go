// Package extension 提供 YaraFlow 扩展模块的管理功能
// 扩展模块是独立进程，通过 HTTP API 与主程序通信，拥有独立的 LLM 配置和前端面板
package extension

import "time"

// ModuleStatus 扩展模块的运行状态
type ModuleStatus string

const (
	StatusUnknown    ModuleStatus = "unknown"    // 未注册或从未连接
	StatusOnline     ModuleStatus = "online"     // 在线，正常运行
	StatusOffline    ModuleStatus = "offline"    // 离线，曾注册但当前不可达
	StatusGenerating ModuleStatus = "generating" // 正在执行生成任务
)

// Manifest manifest.json 的结构化定义
type Manifest struct {
	ManifestVersion int           `json:"manifestVersion"`
	ID              string        `json:"id"`
	Name            string        `json:"name"`
	Type            string        `json:"type"`
	Version         string        `json:"version"`
	Entry           string        `json:"entry"` // 可执行文件路径，如 "music-extension.exe"
	Description     string        `json:"description"`
	AutoStart       *bool         `json:"autoStart,omitempty"` // 是否随主程序自动拉起，缺省为 true
	Button          *ButtonConfig `json:"button,omitempty"`
	Panel           *PanelConfig  `json:"panel,omitempty"`
	Tools           []ToolDef     `json:"tools,omitempty"`
}

// ShouldAutoStart 未声明 autoStart 时保持旧行为（自动启动）
func (m *Manifest) ShouldAutoStart() bool {
	return m.AutoStart == nil || *m.AutoStart
}

// ButtonConfig 工具栏按钮定义
type ButtonConfig struct {
	Icon    string `json:"icon"`
	Label   string `json:"label"`
	Tooltip string `json:"tooltip"`
}

// PanelConfig 面板定义
type PanelConfig struct {
	Title string `json:"title"`
	Path  string `json:"path"`
}

// ToolDef 工具定义
type ToolDef struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Parameters  []ToolParam `json:"parameters"`
	ToolType    string      `json:"toolType,omitempty"`
	Visibility  string      `json:"visibility,omitempty"`
	Group       string      `json:"group,omitempty"` // 所属工具组，deferred 按组发现/展示
	Guide       string      `json:"guide,omitempty"` // 使用教程，deferred 被发现注入时拼进当轮消息
}

// ToolParam 工具参数定义
type ToolParam struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description"`
	Required    bool   `json:"required"`
}

// ProcessInfo 扩展模块子进程运行时信息
type ProcessInfo struct {
	ModuleID     string       `json:"module_id"`
	Name         string       `json:"name"`
	Port         int          `json:"port"`
	Entry        string       `json:"entry"`
	DirPath      string       `json:"dir_path"`      // 扩展模块文件夹路径
	PID          int          `json:"pid"`           // 子进程 PID
	Status       ModuleStatus `json:"status"`        // 在线/离线/崩溃
	RestartCount int          `json:"restart_count"` // 当前重启次数
	MaxRestarts  int          `json:"-"`             // 最大重启次数（默认3）
	// 进程控制
	cmd    any // *exec.Cmd，不序列化
	stopCh chan struct{}
}

// ModuleInfo 已注册扩展模块的元信息
type ModuleInfo struct {
	ID           string       `json:"id"`            // 唯一模块标识，如 com.yaraflow.music-dlc
	Name         string       `json:"name"`          // 显示名称
	Description  string       `json:"description"`   // 功能描述
	Version      string       `json:"version"`       // 模块版本
	Port         int          `json:"port"`          // 模块 HTTP 服务端口
	Status       ModuleStatus `json:"status"`        // 当前状态
	RegisteredAt time.Time    `json:"registered_at"` // 首次注册时间
	LastSeenAt   time.Time    `json:"last_seen_at"`  // 最后一次心跳时间
	SecretKey    string       `json:"-"`             // 共享密钥（不序列化到 JSON）
	Token        string       `json:"-"`             // 当前 JWT 令牌（不序列化到 JSON）
	TokenExpiry  time.Time    `json:"-"`             // 令牌过期时间
	// 前端按钮信息（由扩展模块的 manifest.json 提供，注册时上报）
	ButtonIcon  string `json:"button_icon,omitempty"`
	ButtonLabel string `json:"button_label,omitempty"`
	PanelTitle  string `json:"panel_title,omitempty"`
	// 工具与使用策略（注册/重注册时上报，主程序据此注入决策链与鉴权）
	Tools         []ToolDef    `json:"tools,omitempty"`
	Commands      []CommandDef `json:"commands,omitempty"`
	AllowedGroups []string     `json:"allowed_groups,omitempty"`
	AllowedUsers  []string     `json:"allowed_users,omitempty"`
	StopKeywords  []string     `json:"stop_keywords,omitempty"`
}

// CommandDef 扩展模块注册的命令：由扩展自己声明（等价于插件命令注册），
// 命中后主程序将按 Tool 绑定执行该扩展的工具（命令参数来自正则命名组）。
type CommandDef struct {
	Name    string `json:"name"`               // 命令名（全局唯一），如 "电脑操作"
	Pattern string `json:"pattern"`            // 匹配正则，如 "^/电脑\\s+(?P<task>.+)$"
	Tool    string `json:"tool"`               // 命中的命令绑定的扩展工具名（主程序执行用）
	ArgsKey string `json:"args_key,omitempty"` // 可选：把哪个命名组的值作为工具主参数（缺省取 task/整个组映射）
}

// RegistrationRequest 扩展模块注册请求
type RegistrationRequest struct {
	ModuleID    string `json:"module_id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     string `json:"version"`
	Port        int    `json:"port"`
	SecretKey   string `json:"secret_key"` // 首次注册为空，后续携带已有密钥
	// 前端按钮信息（由扩展模块的 manifest.json 提供）
	ButtonIcon  string `json:"button_icon,omitempty"`  // 工具栏按钮图标，如 "🎵"
	ButtonLabel string `json:"button_label,omitempty"` // 按钮文字
	PanelTitle  string `json:"panel_title,omitempty"`  // 面板标题
	// 工具注册（供 Planner 决策链使用）
	Tools []ToolDef `json:"tools,omitempty"`
	// 命令注册（由扩展自己声明，注册成功后主程序动态挂到命令处理器）
	Commands []CommandDef `json:"commands,omitempty"`
	// 使用策略：白名单与停止关键词由扩展配置决定，注册时上报主程序缓存
	AllowedGroups []string `json:"allowed_groups,omitempty"` // 平台:群号
	AllowedUsers  []string `json:"allowed_users,omitempty"`  // 平台:用户ID
	StopKeywords  []string `json:"stop_keywords,omitempty"`  // 任务中断关键词
}

// RegistrationResponse 扩展模块注册响应
type RegistrationResponse struct {
	Success   bool   `json:"success"`
	Token     string `json:"token,omitempty"`      // JWT 令牌
	ExpiresIn int64  `json:"expires_in,omitempty"` // 过期秒数
	SecretKey string `json:"secret_key,omitempty"` // 首次注册时返回新生成的密钥
	Message   string `json:"message,omitempty"`
}

// TokenReportRequest Token 消耗上报
type TokenReportRequest struct {
	ModuleID         string `json:"module_id"`
	ModelName        string `json:"model_name"`
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
	TaskID           string `json:"task_id,omitempty"`
}

// PlannerNotifyRequest 向 Planner 会话注入上下文通知
type PlannerNotifyRequest struct {
	SessionID string `json:"session_id"` // 关联的聊天会话 ID
	Content   string `json:"content"`    // 通知内容，如「音乐已生成并发送」
	TaskID    string `json:"task_id"`    // 关联的任务 ID
}

// SendMessageRequest 扩展模块发送消息请求
type SendMessageRequest struct {
	SessionID   string `json:"session_id,omitempty"` // 关联会话（主程序据此解析真实聊天流记录与目标）
	GroupID     string `json:"group_id"`             // 目标群（私聊为空）
	MessageType string `json:"message_type"`         // text, image, file
	Content     string `json:"content"`
	FilePath    string `json:"file_path,omitempty"`
}

// FrontendManifest 扩展模块前端面板描述
type FrontendManifest struct {
	ModuleID    string `json:"module_id"`
	ButtonIcon  string `json:"button_icon"`  // 工具栏按钮图标，如 "🎵"
	ButtonLabel string `json:"button_label"` // 按钮提示文字
	PanelTitle  string `json:"panel_title"`  // 面板标题
	PanelURL    string `json:"panel_url"`    // 面板 HTML 页面 URL（相对于模块）
	HasConfig   bool   `json:"has_config"`   // 是否有独立配置页
}

// ToolDefinition 扩展模块注册的工具定义（供 Planner 使用）
type ToolDefinition struct {
	ModuleID    string `json:"module_id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Parameters  any    `json:"parameters"` // JSON Schema 格式
}

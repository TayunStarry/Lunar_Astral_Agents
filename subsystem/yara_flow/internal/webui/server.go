// Package webui 提供 YaraFlow Web 仪表盘
// 嵌入前端 SPA 并通过 REST API + SSE 提供实时数据
package webui

import (
	"context"
	"encoding/json"
	"expvar"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/pprof"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	frontend "YaraFlow/webui"

	"YaraFlow/internal/browser"
	"YaraFlow/internal/eventlog"
	"YaraFlow/internal/extension"
	"YaraFlow/internal/jargon"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/mcp"
	"YaraFlow/internal/psyche"
	websearch "YaraFlow/internal/search"
)

// duoDefaultRightURL 双面板模式下右侧真浏览器的初始页面（真实可交互的网页）
const duoDefaultRightURL = "https://cn.bing.com" // 必应国内版，可直接访问

// Server WebUI HTTP 服务器
type Server struct {
	host       string
	port       int
	httpServer *http.Server
	startTime  time.Time
	running    bool

	jargonManager        JargonProvider
	localChatProvider    LocalChatProvider
	extensionManager     *extension.Manager
	mcpManager           *mcp.Manager
	rateLimiter          *RateLimiter
	browserAgentProvider BrowserAgentProvider
	emotionProvider      EmotionProvider
	psycheWatcher        *psyche.Watcher
	psycheEnableHook     func(bool) // 心灵开关变化时同步工具注册
	builtinToolProvider  ToolDefProvider
	officeToolCatalog    func() []psyche.OfficeToolInfo
	toolOwnership        ToolOwnershipProvider
	clockDebug           func() any // 时钟只读快照（Next/Recent），替代逐 tick 日志
	legacyContext        func(sessionID string, limit int) []eventlog.ContextEntry
}

// SetClockDebugProvider 注入统一时钟的只读快照函数。
func (s *Server) SetClockDebugProvider(fn func() any) {
	s.clockDebug = fn
}

// SetLegacyContextProvider 注入"现有会话历史"的只读快照，用于与事件投影对账。
func (s *Server) SetLegacyContextProvider(fn func(sessionID string, limit int) []eventlog.ContextEntry) {
	s.legacyContext = fn
}

// JargonProvider 黑话管理器接口（避免循环依赖）
type JargonProvider interface {
	List(limit int) ([]*jargon.JargonEntry, error)
	GetStats() map[string]any
	Update(id int, meaning string, frequency int) error
	Delete(id int) error
}

// LocalChatAttachment 本地聊天消息附件：表情、图片或语音。
type LocalChatAttachment struct {
	Kind        string `json:"kind"` // emoji / image / audio
	URL         string `json:"url"`
	Description string `json:"description,omitempty"`
	Tag         string `json:"tag,omitempty"`
	MediaID     string `json:"media_id,omitempty"`
}

// LocalChatToolTrace 一次本地工具调用的可折叠过程记录。
type LocalChatToolTrace struct {
	Name       string `json:"name"`
	Arguments  string `json:"arguments,omitempty"`
	Result     string `json:"result,omitempty"`
	DurationMs int64  `json:"duration_ms"`
	Success    bool   `json:"success"`
}

// LocalChatMCPServerInfo 本地聊天可见的 MCP 服务器状态。
type LocalChatMCPServerInfo struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Enabled      bool   `json:"enabled"`
	LocalEnabled bool   `json:"local_enabled"`
	Status       string `json:"status,omitempty"`
	ToolCount    int    `json:"tool_count"`
}

// LocalChatMCPState 本地聊天 MCP 工具开关与服务器匹配状态。
type LocalChatMCPState struct {
	AllowMCPTools bool                     `json:"allow_mcp_tools"`
	Servers       []LocalChatMCPServerInfo `json:"servers"`
}

// LocalChatIdentity 本地聊天的用户身份配置；助手人设只来自配置文件。
type LocalChatIdentity struct {
	UserNickname        string `json:"user_nickname"`
	UserAddress         string `json:"user_address"`
	StoredUserNickname  string `json:"stored_user_nickname,omitempty"`
	StoredUserAddress   string `json:"stored_user_address,omitempty"`
	DefaultUserNickname string `json:"default_user_nickname"`
	DefaultUserAddress  string `json:"default_user_address"`
}

// LocalChatOffice 本地聊天的办公区选择：workspace 为当前生效目录，allowed 为白名单。
type LocalChatOffice struct {
	Workspace string   `json:"workspace"`
	Default   string   `json:"default"`
	Allowed   []string `json:"allowed"`
}

// LocalChatHistoryItem 本地聊天历史条目
type LocalChatHistoryItem struct {
	Role        string                `json:"role"` // "user" 或 "assistant"
	Content     string                `json:"content"`
	Timestamp   int64                 `json:"timestamp,omitempty"` // 消息发出时间（毫秒），语音消息取音频落盘完成时刻
	Attachments []LocalChatAttachment `json:"attachments,omitempty"`
}

// LocalChatRequest 本地聊天请求；上下文由服务端按会话读取。
type LocalChatRequest struct {
	Content       string                `json:"content"`
	ClientMsgID   string                `json:"client_msg_id,omitempty"`
	Source        string                `json:"source,omitempty"`
	CallerContext map[string]any        `json:"caller_context,omitempty"`
	ActionHint    string                `json:"action_hint,omitempty"`
	Attachments   []LocalChatAttachment `json:"attachments,omitempty"`
}

// LocalChatResult 本地聊天返回。
type LocalChatResult struct {
	Reply         string                `json:"reply"`
	SessionID     string                `json:"session_id"`
	TurnID        string                `json:"turn_id"`
	Status        string                `json:"status"`
	Source        string                `json:"source,omitempty"`
	CallerContext map[string]any        `json:"caller_context,omitempty"`
	ActionHint    string                `json:"action_hint,omitempty"`
	Attachments   []LocalChatAttachment `json:"attachments,omitempty"`
	ToolTrace     []LocalChatToolTrace  `json:"tool_trace,omitempty"`
	CreatedAt     int64                 `json:"created_at,omitempty"`
}

// LocalChatStatus 本地聊天运行/等待状态。
type LocalChatStatus struct {
	State         string `json:"state"`
	TurnID        string `json:"turn_id"`
	WaitReason    string `json:"wait_reason,omitempty"`
	WaitRemaining int    `json:"wait_remaining,omitempty"`
	WaitUntil     int64  `json:"wait_until,omitempty"`
	WaitCount     int    `json:"wait_count,omitempty"`
}

// LocalChatEvent 本地聊天 SSE 事件。status/waiting/reply/turn_completed 等类型共用该结构。
type LocalChatEvent struct {
	Type          string                `json:"type"`
	ID            int64                 `json:"id,omitempty"`
	SessionID     string                `json:"session_id,omitempty"`
	TurnID        string                `json:"turn_id,omitempty"`
	State         string                `json:"state,omitempty"`
	WaitReason    string                `json:"wait_reason,omitempty"`
	WaitRemaining int                   `json:"wait_remaining,omitempty"`
	WaitUntil     int64                 `json:"wait_until,omitempty"`
	Reply         string                `json:"reply,omitempty"`
	Attachments   []LocalChatAttachment `json:"attachments,omitempty"`
	ToolTrace     []LocalChatToolTrace  `json:"tool_trace,omitempty"`
	Source        string                `json:"source,omitempty"`
	CallerContext map[string]any        `json:"caller_context,omitempty"`
	ActionHint    string                `json:"action_hint,omitempty"`
	Error         string                `json:"error,omitempty"`
	Replayed      bool                  `json:"replayed,omitempty"`
	CreatedAt     int64                 `json:"created_at,omitempty"`
	// voice_chunk 事件：语音按段落盘后立即下发，前端按序追加气泡。
	VoiceIndex      int    `json:"voice_index,omitempty"`
	VoiceTotal      int    `json:"voice_total,omitempty"`
	VoiceMediaID    string `json:"voice_media_id,omitempty"`
	VoiceDurationMs int64  `json:"voice_duration_ms,omitempty"`
}

// LocalChatProvider 本地聊天提供者接口
type LocalChatProvider interface {
	LocalChat(ctx context.Context, req LocalChatRequest) (LocalChatResult, error)
	LocalChatHistory(ctx context.Context, sessionID string, limit int) ([]LocalChatHistoryItem, error)
	ClearLocalChatHistory(ctx context.Context, sessionID string) error
	LocalChatStatus(ctx context.Context, sessionID string) (LocalChatStatus, error)
	CancelLocalChat(ctx context.Context, sessionID string) error
	UploadLocalChatMedia(ctx context.Context, filename, contentType string, data []byte) (LocalChatAttachment, error)
	ReadLocalChatMedia(ctx context.Context, mediaID string) ([]byte, string, error)
	LocalChatMCPState(ctx context.Context) (LocalChatMCPState, error)
	SetLocalChatMCPEnabled(ctx context.Context, enabled bool) error
	SetLocalChatMCPServerEnabled(ctx context.Context, serverID string, enabled bool) error
	LocalChatIdentity(ctx context.Context) (LocalChatIdentity, error)
	SetLocalChatIdentity(ctx context.Context, req LocalChatIdentity) (LocalChatIdentity, error)
	LocalChatOffice(ctx context.Context) (LocalChatOffice, error)
	SetLocalChatOffice(ctx context.Context, req LocalChatOffice) (LocalChatOffice, error)
}

// EmotionProvider 语瞳当前情绪提供者接口（避免循环依赖）。
// 供仪表盘展示"当前心情"，返回心情标签与各情绪维度。
type EmotionProvider interface {
	EmotionSnapshot() map[string]any
}

// JargonEntry 黑话条目（避免循环依赖）
type JargonEntry struct {
	ID        int       `json:"id"`
	Word      string    `json:"word"`
	Meaning   string    `json:"meaning"`
	Frequency int       `json:"frequency"`
	Source    string    `json:"source"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// SetJargonManager 设置黑话管理器
func (s *Server) SetJargonManager(jm JargonProvider) {
	s.jargonManager = jm
}

// SetLocalChatProvider 设置本地聊天提供者
func (s *Server) SetLocalChatProvider(p LocalChatProvider) {
	s.localChatProvider = p
}

// SetEmotionProvider 设置语瞳当前情绪提供者（供仪表盘展示心情）
func (s *Server) SetEmotionProvider(p EmotionProvider) {
	s.emotionProvider = p
}

// SetPsycheWatcher 设置心灵模块（MVP：看 B 站）。
func (s *Server) SetPsycheWatcher(w *psyche.Watcher) {
	s.psycheWatcher = w
}

// SetPsycheEnabledHook 心灵开关变化时回调（用于同步生活工具的注册/移除）。
func (s *Server) SetPsycheEnabledHook(fn func(bool)) {
	s.psycheEnableHook = fn
}

// SetExtensionManager 设置扩展模块管理器
func (s *Server) SetExtensionManager(mgr *extension.Manager) {
	s.extensionManager = mgr
}

// SetMcpManager 设置 MCP 服务器管理器（工具清单展示与服务器 CRUD）
func (s *Server) SetMcpManager(mgr *mcp.Manager) {
	s.mcpManager = mgr
}

// NewServer 创建 WebUI 服务器
func NewServer(port int) *Server {
	return &Server{
		host:        "0.0.0.0",
		port:        port,
		startTime:   time.Now(),
		rateLimiter: NewRateLimiter(120, 5000),
	}
}

// recoverMiddleware panic 恢复中间件，防止 handler panic 导致进程崩溃
func recoverMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				logger.Sugar.Errorw("[WebUI] handler panic 已恢复",
					"path", r.URL.Path, "method", r.Method, "panic", rec)
				// 如果响应尚未写入 header，返回 500
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusInternalServerError)
				json.NewEncoder(w).Encode(map[string]any{
					"error":   true,
					"message": "服务器内部错误",
				})
			}
		}()
		next(w, r)
	}
}

// apiHandler 包装 API 处理器：CORS → 认证 → 限流 → recover → 实际处理
// CORS 必须放在最外层，确保 OPTIONS 预检请求在认证之前被处理
func (s *Server) apiHandler(handler http.HandlerFunc) http.HandlerFunc {
	return corsMiddleware(authMiddleware(rateLimitMiddleware(s.rateLimiter, recoverMiddleware(handler))))
}

// sseHandler 包装 SSE 长连接处理器：CORS → 认证 → recover → 实际处理
// SSE 长连接不走限流，避免长连接占用限流配额
func (s *Server) sseHandler(handler http.HandlerFunc) http.HandlerFunc {
	return corsMiddleware(authMiddleware(recoverMiddleware(handler)))
}

// Start 启动 HTTP 服务器
func (s *Server) Start() error {
	mux := http.NewServeMux()

	// 将日志输出连接到前端 SSE 日志流
	logger.SetLogHook(func(level, msg string) {
		PushLog(fmt.Sprintf("[%s] %s", strings.ToUpper(level), msg))
	})

	mux.HandleFunc("/api/status", s.apiHandler(s.handleStatus))
	mux.HandleFunc("/api/dashboard", s.apiHandler(s.handleDashboard))
	mux.HandleFunc("/api/plugins", s.apiHandler(s.handlePlugins))
	mux.HandleFunc("/api/plugins/", s.apiHandler(s.handlePluginAction))
	mux.HandleFunc("/api/tools", s.apiHandler(s.handleTools))
	mux.HandleFunc("/api/mcp/servers", s.apiHandler(s.handleMcpServers))
	mux.HandleFunc("/api/mcp/servers/", s.apiHandler(s.handleMcpServerAction))
	mux.HandleFunc("/api/config/bot", s.apiHandler(s.handleBotConfig))
	mux.HandleFunc("/api/config/llm", s.apiHandler(s.handleLLMConfig))
	mux.HandleFunc("/api/config/llm/", s.apiHandler(s.handleLLMAction))
	mux.HandleFunc("/api/tts/voice-config", s.apiHandler(s.handleTTSVoiceConfig))
	mux.HandleFunc("/api/tts/translate", s.apiHandler(s.handleTTSTranslate))
	mux.HandleFunc("/api/tts/engines", s.apiHandler(s.handleTTSEngines))
	mux.HandleFunc("/api/tts/preview", s.apiHandler(s.handleTTSPreview))
	mux.HandleFunc("/api/local-models", s.apiHandler(s.handleLocalModels))
	mux.HandleFunc("/api/local-models/", s.apiHandler(s.handleLocalModelsAction))
	mux.HandleFunc("/api/knowledge", s.apiHandler(s.handleKnowledge))
	mux.HandleFunc("/api/knowledge/", s.apiHandler(s.handleKnowledgeAction))
	mux.HandleFunc("/api/tong-shadow", s.apiHandler(s.handleTongShadow))
	mux.HandleFunc("/api/tong-shadow/", s.apiHandler(s.handleTongShadowAction))
	mux.HandleFunc("/api/psyche/state", s.apiHandler(s.handlePsycheState))
	mux.HandleFunc("/api/psyche/intents", s.apiHandler(s.handlePsycheIntents))
	mux.HandleFunc("/api/psyche/watch", s.apiHandler(s.handlePsycheWatch))
	mux.HandleFunc("/api/psyche/listen", s.apiHandler(s.handlePsycheListen))
	mux.HandleFunc("/api/psyche/acts", s.apiHandler(s.handlePsycheActs))
	mux.HandleFunc("/api/psyche/enabled", s.apiHandler(s.handlePsycheEnabled))
	mux.HandleFunc("/api/psyche/thoughts", s.apiHandler(s.handlePsycheThoughts))
	mux.HandleFunc("/api/psyche/think", s.apiHandler(s.handlePsycheThink))
	mux.HandleFunc("/api/psyche/diaries", s.apiHandler(s.handlePsycheDiaries))
	mux.HandleFunc("/api/psyche/diary", s.apiHandler(s.handlePsycheDiary))
	mux.HandleFunc("/api/psyche/self", s.apiHandler(s.handlePsycheSelf))
	mux.HandleFunc("/api/psyche/speak", s.apiHandler(s.handlePsycheSpeak))
	mux.HandleFunc("/api/psyche/web", s.apiHandler(s.handlePsycheWeb))
	mux.HandleFunc("/api/psyche/stimuli", s.apiHandler(s.handlePsycheStimuli))
	mux.HandleFunc("/api/psyche/wishes", s.apiHandler(s.handlePsycheWishes))
	mux.HandleFunc("/api/psyche/tasks", s.apiHandler(s.handlePsycheTasks))
	mux.HandleFunc("/api/psyche/tasks/", s.apiHandler(s.handlePsycheTaskItem))
	mux.HandleFunc("/api/psyche/stimuli/", s.apiHandler(s.handlePsycheStimulusAction))
	mux.HandleFunc("/api/psyche/pending", s.apiHandler(s.handlePsychePending))
	mux.HandleFunc("/api/psyche/pending/", s.apiHandler(s.handlePsychePending))
	mux.HandleFunc("/api/psyche/bili/events", s.apiHandler(s.handlePsycheBiliEvents))
	mux.HandleFunc("/api/psyche/bili/account", s.apiHandler(s.handlePsycheBiliAccount))
	mux.HandleFunc("/api/psyche/bili/qr/start", s.apiHandler(s.handlePsycheBiliQRStart))
	mux.HandleFunc("/api/psyche/bili/qr/poll", s.apiHandler(s.handlePsycheBiliQRPoll))
	mux.HandleFunc("/api/psyche/bili/outbox", s.apiHandler(s.handlePsycheBiliOutbox))
	mux.HandleFunc("/api/psyche/bili/outbox/", s.apiHandler(s.handlePsycheBiliOutboxItem))
	mux.HandleFunc("/api/psyche/bili/cleanup", s.apiHandler(s.handlePsycheBiliCleanup))
	mux.HandleFunc("/api/psyche/bili/whitelist", s.apiHandler(s.handlePsycheBiliWhitelist))
	mux.HandleFunc("/api/chat/recent", s.apiHandler(s.handleChatRecent))
	mux.HandleFunc("/api/logs/stream", s.sseHandler(s.handleLogStream))
	mux.HandleFunc("/api/messages/stream", s.sseHandler(s.handleMessageStream))
	mux.HandleFunc("/api/system/restart", s.apiHandler(s.handleRestart))
	mux.HandleFunc("/api/config/yaml", s.apiHandler(s.handleYAMLConfig))
	mux.HandleFunc("/api/stats", s.apiHandler(s.handleStats))
	mux.HandleFunc("/api/stats/models", s.apiHandler(s.handleModelUsage))
	mux.HandleFunc("/api/memory/debug", s.apiHandler(s.handleMemoryDebug))
	mux.HandleFunc("/api/memory/stats", s.apiHandler(s.handleMemoryStats))
	mux.HandleFunc("/api/memory/ingest", s.apiHandler(s.handleMemoryIngest))
	mux.HandleFunc("/api/memory/delete", s.apiHandler(s.handleMemoryDelete))
	mux.HandleFunc("/api/memory/fact", s.apiHandler(s.handleMemoryFactUpdate))
	mux.HandleFunc("/api/memory/list", s.apiHandler(s.handleMemoryList))
	mux.HandleFunc("/api/memory/episodes", s.apiHandler(s.handleMemoryEpisodes))
	mux.HandleFunc("/api/profile/list", s.apiHandler(s.handleProfileList))
	mux.HandleFunc("/api/profile/detail", s.apiHandler(s.handleProfileDetail))
	mux.HandleFunc("/api/profile/consolidate", s.apiHandler(s.handleProfileConsolidate))
	mux.HandleFunc("/api/profile/update", s.apiHandler(s.handleProfileUpdate))
	mux.HandleFunc("/api/profile/delete", s.apiHandler(s.handleProfileDelete))
	mux.HandleFunc("/api/profile/conflict/resolve", s.apiHandler(s.handleProfileConflictResolve))
	mux.HandleFunc("/api/profile/export", s.apiHandler(s.handleProfileExport))
	mux.HandleFunc("/api/metrics", s.apiHandler(s.handleMetrics))
	mux.HandleFunc("/api/config/adapter", s.apiHandler(s.handleAdapterConfig))
	mux.HandleFunc("/api/browser-agent/state", s.apiHandler(s.handleBrowserAgentState))
	mux.HandleFunc("/api/browser-agent/view", s.apiHandler(s.handleBrowserAgentView))
	mux.HandleFunc("/api/browser-agent/stream", s.sseHandler(s.handleBrowserAgentStream))
	mux.HandleFunc("/api/config/validate", s.apiHandler(s.handleConfigValidate))
	mux.HandleFunc("/api/circuit-breaker", s.apiHandler(s.handleCircuitBreaker))
	mux.HandleFunc("/api/pool/stats", s.apiHandler(s.handlePoolStats))

	// 监控端点：Prompt 预览 + 阶段状态
	mux.HandleFunc("/api/monitor/previews", s.apiHandler(s.handleMonitorPreviews))
	mux.HandleFunc("/api/monitor/preview", s.apiHandler(s.handleMonitorPreview))
	mux.HandleFunc("/api/monitor/stages", s.apiHandler(s.handleMonitorStages))
	mux.HandleFunc("/api/monitor/stages/stream", s.sseHandler(s.handleMonitorStagesStream))
	mux.HandleFunc("/api/downloads/progress/stream", s.sseHandler(s.handleDownloadProgressStream))
	mux.HandleFunc("/api/downloads/thunder/check", s.apiHandler(s.handleThunderCheck))

	mux.HandleFunc("/api/jargon/list", s.apiHandler(s.handleJargonList))
	mux.HandleFunc("/api/jargon/stats", s.apiHandler(s.handleJargonStats))
	mux.HandleFunc("/api/jargon/update", s.apiHandler(s.handleJargonUpdate))
	mux.HandleFunc("/api/jargon/delete", s.apiHandler(s.handleJargonDelete))

	// WebSocket 心跳检测（不走限流，WebSocket 长连接）
	mux.HandleFunc("/api/ws/heartbeat", s.sseHandler(s.handleWSHeartbeat))

	// 背景管理
	mux.HandleFunc("/api/backgrounds", s.apiHandler(s.handleBackgrounds))
	mux.HandleFunc("/api/backgrounds/select", s.apiHandler(s.handleBackgroundSelect))
	mux.HandleFunc("/api/backgrounds/file/", s.apiHandler(s.handleBackgroundFile))
	mux.HandleFunc("/api/backgrounds/", s.apiHandler(s.handleBackgrounds))

	// 表情包管理
	mux.HandleFunc("/api/emoji/list", s.apiHandler(s.handleEmojiList))
	mux.HandleFunc("/api/emoji/add", s.apiHandler(s.handleEmojiAdd))
	mux.HandleFunc("/api/emoji/delete", s.apiHandler(s.handleEmojiDelete))
	mux.HandleFunc("/api/emoji/batch-delete", s.apiHandler(s.handleEmojiBatchDelete))
	mux.HandleFunc("/api/emoji/cleanup", s.apiHandler(s.handleEmojiCleanup))
	mux.HandleFunc("/api/emoji/file", s.apiHandler(s.handleEmojiFile))

	// 本地聊天
	mux.HandleFunc("/api/local-chat", s.apiHandler(s.handleLocalChat))
	mux.HandleFunc("/api/local-chat/history", s.apiHandler(s.handleLocalChatHistory))
	mux.HandleFunc("/api/local-chat/status", s.apiHandler(s.handleLocalChatStatus))
	mux.HandleFunc("/api/local-chat/cancel", s.apiHandler(s.handleLocalChatCancel))
	mux.HandleFunc("/api/local-chat/events", s.sseHandler(s.handleLocalChatEvents))
	mux.HandleFunc("/api/local-chat/upload", s.apiHandler(s.handleLocalChatUpload))
	mux.HandleFunc("/api/local-chat/media/", s.apiHandler(s.handleLocalChatMedia))
	mux.HandleFunc("/api/local-chat/mcp", s.apiHandler(s.handleLocalChatMCP))
	mux.HandleFunc("/api/local-chat/mcp/servers/", s.apiHandler(s.handleLocalChatMCPServer))
	mux.HandleFunc("/api/local-chat/identity", s.apiHandler(s.handleLocalChatIdentity))
	mux.HandleFunc("/api/local-chat/office", s.apiHandler(s.handleLocalChatOffice))

	// 插件图标（LTPX 默认图标库）
	mux.HandleFunc("/api/icon/ltpx/", s.apiHandler(s.handleIconLTPX))

	// 备份恢复
	mux.HandleFunc("/api/backup", s.apiHandler(s.handleBackup))
	mux.HandleFunc("/api/backup/", s.apiHandler(s.handleBackupAction))

	// 扩展模块路由
	if s.extensionManager != nil {
		// 注册端点：无需 WebUI token（扩展模块自己注册），仅限流
		mux.HandleFunc("/api/extensions/register", rateLimitMiddleware(s.rateLimiter,
			corsMiddleware(recoverMiddleware(s.handleExtensionRegister))))

		// 前端查询端点：需要 WebUI token
		mux.HandleFunc("/api/extensions/list", s.apiHandler(s.handleExtensionList))
		// 已安装扩展模块（含未启动的），供扩展开关列表使用
		mux.HandleFunc("/api/extensions/discovered", s.apiHandler(s.handleExtensionDiscovered))

		// 扩展模块路由：根据子路径选择不同认证方式
		mux.HandleFunc("/api/extensions/", func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/api/extensions/")
			parts := strings.SplitN(path, "/", 3)
			if len(parts) >= 2 {
				action := parts[1]
				// 扩展进程调用的端点（心跳/LLM）：需要扩展模块 JWT 认证
				if action == "llm-chat" || action == "llm-vision" || action == "heartbeat" {
					extensionAuthMiddleware(s.extensionManager,
						corsMiddleware(recoverMiddleware(func(w http.ResponseWriter, r *http.Request) {
							s.handleExtensionRoute(w, r)
						})))(w, r)
					return
				}
				// panel 和 api 子路由：从 iframe 内调用，iframe 无法携带 Authorization header
				// 仅需 CORS + 限流（安全性由扩展模块仅监听 127.0.0.1 保证）
				if action == "panel" || action == "api" {
					corsMiddleware(rateLimitMiddleware(s.rateLimiter,
						recoverMiddleware(s.handleExtensionRoute)))(w, r)
					return
				}
			}
			// 其他路由（status/frontend）：需要 WebUI token
			s.apiHandler(s.handleExtensionRoute)(w, r)
		})

		// 扩展模块回调端点：需要扩展模块 JWT 认证
		mux.HandleFunc("/api/extensions/messages/send",
			extensionAuthMiddleware(s.extensionManager, recoverMiddleware(s.handleExtensionSendMessage)))
		mux.HandleFunc("/api/extensions/planner/notify",
			extensionAuthMiddleware(s.extensionManager, recoverMiddleware(s.handleExtensionPlannerNotify)))
		mux.HandleFunc("/api/extensions/token-report",
			extensionAuthMiddleware(s.extensionManager, recoverMiddleware(s.handleExtensionTokenReport)))

		// SSE 端点：推送系统通知给前端（需要 WebUI token）
		mux.HandleFunc("/api/extensions/notifications/stream", s.apiHandler(s.handleExtensionNotificationsStream))
	}

	// 认证端点（无需 token，但有限流 + recover）
	mux.HandleFunc("/api/auth/login", rateLimitMiddleware(s.rateLimiter, corsMiddleware(recoverMiddleware(s.handleLogin))))
	mux.HandleFunc("/api/auth/status", rateLimitMiddleware(s.rateLimiter, corsMiddleware(recoverMiddleware(s.handleAuthStatus))))

	s.registerHealthCheck(mux)

	// Prometheus 指标端点（无需鉴权，供监控系统抓取）
	mux.HandleFunc("/metrics", corsMiddleware(recoverMiddleware(s.handlePrometheusMetrics)))

	mux.HandleFunc("/debug/vars", authMiddleware(recoverMiddleware(func(w http.ResponseWriter, r *http.Request) {
		expvar.Handler().ServeHTTP(w, r)
	})))

	mux.HandleFunc("/debug/pprof/trace", authMiddleware(recoverMiddleware(pprof.Trace)))

	// 事件日志只读投影：/debug/events?session=<session_id>&limit=500
	// 影子阶段用来回答"这一轮当时发生了什么"，不参与生产决策。
	mux.HandleFunc("/debug/events", authMiddleware(recoverMiddleware(func(w http.ResponseWriter, r *http.Request) {
		sessionID := strings.TrimSpace(r.URL.Query().Get("session"))
		if sessionID == "" {
			http.Error(w, "missing session", http.StatusBadRequest)
			return
		}
		limit := 500
		if raw := r.URL.Query().Get("limit"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 2000 {
				limit = n
			}
		}
		events, err := eventlog.Default().Since(r.Context(), sessionID, 0, limit)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(eventlog.ProjectConversation(sessionID, events))
	})))

	// 会话列表：/debug/sessions?limit=20
	// 排障时先拿到最近活跃的 session_id，再用 /debug/events 看某一轮。
	mux.HandleFunc("/debug/sessions", authMiddleware(recoverMiddleware(func(w http.ResponseWriter, r *http.Request) {
		limit := 20
		if raw := r.URL.Query().Get("limit"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
				limit = n
			}
		}
		list, err := eventlog.Default().Sessions(r.Context(), limit)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(list)
	})))

	mux.HandleFunc("/debug/clock", authMiddleware(recoverMiddleware(func(w http.ResponseWriter, r *http.Request) {
		if s.clockDebug == nil {
			http.Error(w, "clock debug unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(s.clockDebug())
	})))

	// 新旧上下文对账（只读）：/debug/context-diff?session=<session_id>&limit=200
	// 影子阶段回答"事件投影和现有会话历史差在哪"，不改变任何生产行为。
	mux.HandleFunc("/debug/context-diff", authMiddleware(recoverMiddleware(func(w http.ResponseWriter, r *http.Request) {
		sessionID := strings.TrimSpace(r.URL.Query().Get("session"))
		if sessionID == "" {
			http.Error(w, "missing session", http.StatusBadRequest)
			return
		}
		if s.legacyContext == nil {
			http.Error(w, "context diff unavailable", http.StatusServiceUnavailable)
			return
		}
		limit := 200
		if raw := r.URL.Query().Get("limit"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 1000 {
				limit = n
			}
		}
		// 事件里还夹着 tick/决策/工具，历史消息只占其中一部分；多取几倍才能覆盖会话窗口。
		eventLimit := limit * 4
		if eventLimit < 200 {
			eventLimit = 200
		}
		if eventLimit > 1000 {
			eventLimit = 1000
		}
		events, err := eventlog.Default().Tail(r.Context(), sessionID, eventLimit)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		legacy := s.legacyContext(sessionID, limit)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(eventlog.DiffContext(sessionID, legacy, events))
	})))

	mux.HandleFunc("/", recoverMiddleware(s.handleSPA))

	listenAddr := fmt.Sprintf("%s:%d", s.host, s.port)
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return fmt.Errorf("WebUI 端口监听失败 %s: %w", listenAddr, err)
	}

	s.httpServer = &http.Server{
		Handler:      mux,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 300 * time.Second, // 扩展模块 LLM 调用可能耗时较长（旋律生成需 ~90s）
		IdleTimeout:  120 * time.Second,
	}

	s.running = true
	logger.Sugar.Debugw("[WebUI] 仪表盘已启动", "port", s.port)

	// 定期清理过期限流记录
	go func() {
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			s.rateLimiter.Cleanup()
		}
	}()

	// 自动打开浏览器（优先 WebView 嵌入式窗口，回退系统浏览器）
	go func() {
		url := browser.GetLocalURL(s.port)
		// 无头/测试/服务器环境：YARAFLOW_NO_BROWSER=1 时只起 HTTP 服务，不拉起 WebView/浏览器进程。
		// 这是 "--no-browser" 的等价开关，便于隔离验证 WebUI 启动与鉴权。
		if os.Getenv("YARAFLOW_NO_BROWSER") == "1" {
			logger.Sugar.Infow("[WebUI] YARAFLOW_NO_BROWSER=1，跳过自动打开浏览器", "url", url)
			return
		}
		logger.Sugar.Debugw("[WebUI] 正在打开浏览器", "url", url)
		// 真浏览器（右面板）常驻：无论 browser_agent 是否启用，都启动"控制面板 + 真浏览器"
		// 双面板窗口（右面板默认隐藏，进浏览器代理页才显示）。browser_agent.enabled 仅控制
		// 是否注册 browser_operate 工具，不再决定真浏览器是否启动。
		if port, err := browser.OpenDuoView(url, duoDefaultRightURL); err != nil {
			logger.Sugar.Warnw("[WebUI] 双面板窗口启动失败，回退单窗口", "error", err)
			browser.OpenBrowser(url)
		} else {
			// 把右面板真浏览器的 CDP 端口交给搜索子系统，让 browser_operate 智能体
			// 直接操作用户能看到的那台真浏览器（同一实例），而非另起独立常驻 Chrome
			websearch.SetAgentLifeBrowserCDP(port)
			logger.Sugar.Infow("[WebUI] 双面板窗口已启动（真浏览器 CDP 端口）", "cdp_port", port)
		}
	}()

	go func() {
		if err := s.httpServer.Serve(listener); err != nil && err != http.ErrServerClosed {
			logger.Sugar.Errorw("[WebUI] 服务异常", "error", err)
		}
	}()

	return nil
}

// Stop 优雅关闭
func (s *Server) Stop() error {
	s.running = false
	if s.httpServer != nil {
		s.httpServer.Close()
	}
	return nil
}

// IsRunning 检查是否运行中
func (s *Server) IsRunning() bool {
	return s.running
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	filePath := strings.TrimPrefix(r.URL.Path, "/")
	if filePath == "" {
		filePath = "index.html"
	}

	// 对于 SPA 路由（无后缀的路径），返回 index.html
	if !strings.Contains(filePath, ".") {
		filePath = "index.html"
	}

	// 尝试读取嵌入的文件
	data, err := fs.ReadFile(frontend.Dist, "dist/"+filePath)
	if err != nil {
		// 如果找不到，返回 index.html（SPA fallback）
		data, err = fs.ReadFile(frontend.Dist, "dist/index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
	}

	// 设置 Content-Type
	contentType := "text/html; charset=utf-8"
	switch {
	case strings.HasSuffix(filePath, ".js"):
		contentType = "application/javascript; charset=utf-8"
	case strings.HasSuffix(filePath, ".css"):
		contentType = "text/css; charset=utf-8"
	case strings.HasSuffix(filePath, ".svg"):
		contentType = "image/svg+xml"
	case strings.HasSuffix(filePath, ".png"):
		contentType = "image/png"
	case strings.HasSuffix(filePath, ".webp"):
		contentType = "image/webp"
	case strings.HasSuffix(filePath, ".json"):
		contentType = "application/json"
	}
	w.Header().Set("Content-Type", contentType)
	// SPA 安全响应头
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
	if contentType == "text/html; charset=utf-8" {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https:; media-src 'self' blob: data:; connect-src 'self' ws: wss:; font-src 'self'")
		// index.html 不缓存：前端资源名带内容哈希，每次重建后都需浏览器重新校验 index.html
		// 才能拿到最新的资源引用，避免缓存旧页面导致懒加载 chunk 404、功能无响应
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.Write(data)
}

func corsMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			// 解析 Origin 中的 host，与请求的 Host 对比
			// 只允许同源请求，防止其他网站通过跨域请求窃取仪表盘数据
			u, err := url.Parse(origin)
			if err != nil || u.Host != r.Host {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusForbidden)
				json.NewEncoder(w).Encode(map[string]any{
					"error":   true,
					"message": "跨域请求被拒绝，Origin 与 Host 不匹配",
				})
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET,POST,PUT,DELETE,OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		// 安全响应头
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusOK)
			return
		}
		next(w, r)
	}
}

// jsonResponse 统一 JSON 响应
func jsonResponse(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(data)
}

func jsonError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]any{
		"error":   true,
		"message": msg,
	})
}

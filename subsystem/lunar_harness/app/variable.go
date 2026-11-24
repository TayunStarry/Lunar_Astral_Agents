package app

import (
	"net/http"
	"time"

	"LunarSubsystem/LunarHarness/engine/websocket"
	"LunarSubsystem/LunarHarness/server"
)

// shutdownTimeout 优雅关闭的兜底超时。
// 卡在 webview Run() 中的窗口可能使 Terminate / HTTP 关闭无法及时返回，
// 超时后不再等待，由 main 的 os.Exit(0) 强制结束进程。
const shutdownTimeout = 3 * time.Second

// ==== 桌面前端窗口标识 ====
const (
	// WindowChat 前端群聊窗口
	WindowChat = "chat"
	// WindowCrystal 琉璃桌面窗口（由前端群聊按需唤起）
	WindowCrystal = "crystal"
	// WindowLibrary 资源库窗口（由前端群聊按需唤起）
	WindowLibrary = "library"
	// WindowMemory 记忆库内容管理窗口（由前端群聊按需唤起）
	WindowMemory = "memory"
	// WindowDatabase 数据库管理窗口（由前端群聊按需唤起）
	WindowDatabase = "database"
	// WindowFloat 桌面悬浮窗（无边框置顶的桌面宠物，由前端群聊按需唤起）
	WindowFloat = "float"
	// libraryTerminalChannel 资源库前端的 WebSocket 频道（前端页面自行声明）
	libraryTerminalChannel = "library"
)

// ==== WebSocket 总线频道（与前端页面声明的 channel 参数对齐） ====
const (
	// lunarTerminalChannel 月华消息终端（含手机端）声明的接入频道。
	// 该终端不订阅引擎总线（bus=0），故在线判定按「频道连接数」而非「总线订阅数」统计。
	lunarTerminalChannel = websocket.ChannelLunarTerminal
)

// ==== 窗口尺寸 ====
const (
	chatWindowWidth     = 1080
	chatWindowHeight    = 810
	chatWindowMinWidth  = 640
	chatWindowMinHeight = 640

	crystalWindowWidth  = 1500
	crystalWindowHeight = 1050

	libraryWindowWidth  = 1180
	libraryWindowHeight = 820

	memoryWindowWidth  = 1180
	memoryWindowHeight = 820

	databaseWindowWidth  = 1280
	databaseWindowHeight = 860
)

// ==== 装配期共享状态 ====

// httpServer 当前运行的 HTTP 服务实例
var httpServer *http.Server

// StaticRootsProvider 桌面前端静态资源提供者（由人格层在装配时注入）
var StaticRootsProvider func() server.StaticRoots

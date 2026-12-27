package config

// Developer 开发诊断模式开关：告警调试快照、WebView 开发者工具、启动时不自动弹前端。
// 不控制日志输出——日志始终全量进入 logbuf 管线（落盘与 Astral Deck 日志视图）。
var Developer = false

// SyncFetchTimeout 模型与宿主内部请求超时时间（秒），默认 300 秒。
var SyncFetchTimeout = 300

// AllowLAN 是否允许局域网访问引擎 HTTP/WS 服务。
var AllowLAN = false

// AIServerMode 命令行 -ai-server 显式覆盖：以纯服务器模式启动本次进程（兼容既有脚本）。
// 运行时真实模式以 PureServerMode 为准；TUI 总览开关可在运行期切换并持久化到 general.yaml。
var AIServerMode = false

// PureServerMode 当前运行模式：true 为纯服务器模式（暂停人格与前端交互，仅保留非人格核心能力）。
var PureServerMode = false

// InsecureTLS 插件沙箱网络是否跳过 TLS 证书校验。
var InsecureTLS = false

// AutoHTTPSProxy 启动时是否自动用默认参数启动 HTTPS 桥接（system.auto_https_proxy）。
var AutoHTTPSProxy = false

// 远程桥接（local_data/config/remote.yaml 的 remote_bridge_url / remote_bridge_key）：
// 公网中转地址与身份密钥，两者都非空时启用；密钥同时用于派生房间号与端到端加密密钥。
var (
	RemoteBridgeURL = ""
	RemoteBridgeKey = ""
)

// 记忆整理（巩固/压缩）不再提供运行开关。
//
// 它已收敛为生活回合的固定步骤三（更新心情 → 更新对他人态度 → 记忆待合并），
// 不再是权重事件，也没有「自动 / 手动」两条入口。整理只合并语义高度相似的条目，
// 并保留全部既有保障（最新 50 条不参与、保留下限 50%、空结果拒绝删除、
// 先写后删、指纹校验、失败回滚）；没有待合并条目时整步为空操作。

// 模型重复输出检测（loopguard）参数覆盖：0 表示沿用 loopguard 包的默认值
// （1024 字节点 / 每节点 8 个 128 字段 / 平均相似度 0.65）。
// 放在 system 下是为了不改代码即可按实际运行效果调阈值。
var (
	LoopNodeRunes    = 0
	LoopSegmentRunes = 0
	LoopSimilarity   = 0.0
)

// 系统运行状态变量
var (
	// ModelReady 表示模型是否准备就绪的状态标识，0 可表示未准备就绪。
	ModelReady = 0
	// MaxModelAmount 表示系统支持的最大模型数量，0 可作为初始未设置值。
	MaxModelAmount = 0
	// ServerAddress 存储服务器的IP地址信息
	ServerAddress = []string{}
)

// 定义文件扩展名与 MIME 类型的映射关系
var MimeMap = map[string]string{
	".html":           "text/html",
	".htm":            "text/html",
	".css":            "text/css",
	".js":             "application/javascript",
	".json":           "application/json",
	".code-workspace": "application/json",
	".png":            "image/png",
	".jpg":            "image/jpeg",
	".jpeg":           "image/jpeg",
	".gif":            "image/gif",
	".svg":            "image/svg+xml",
	".ico":            "image/x-icon",
	// 音频资源部分格式如 WAV 需要显式给出 MIME，避免依赖系统注册表导致 <audio> 无法播放
	".wav":   "audio/wav",
	".mp3":   "audio/mpeg",
	".txt":   "text/plain",
	".xml":   "application/xml",
	".pdf":   "application/pdf",
	".woff":  "font/woff",
	".woff2": "font/woff2",
	".ttf":   "font/ttf",
	".eot":   "application/vnd.ms-fontobject",
	".otf":   "font/otf",
}

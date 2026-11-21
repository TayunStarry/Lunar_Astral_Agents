package ltp9

// ==== 常量与变量集中区 ====

import (
	"os"
	"path/filepath"
	"sync"
	"time"
)

// ServiceName 模块标识。
const ServiceName = "LTP9"

// EngineBuild 引擎构建标记：每次改动 callFn/导出回传逻辑时递增，供运行实例自证版本。
const EngineBuild = "2026-09-10"

// LTP9Tag metadata.json 标识 LTP9 包的标签。
const LTP9Tag = "LTP9"

// DefaultMain 插件主脚本（打包后的单一 JS）。
const DefaultMain = "execute.js"

// DefaultConfigFile 插件配置文件。
const DefaultConfigFile = "config.yaml"

// DataDirName 插件运行时数据目录（写入隔离，哈希校验时跳过）。
const DataDirName = "data"

// KeyFileName 权限密钥文件（被代码文件哈希加密的 allow-* 清单）。
const KeyFileName = "permissions.key"

// reconcileInterval 包目录对账轮询间隔。
const reconcileInterval = 3 * time.Second

// priorityUnset 事件订阅器未设置优先级时的标记（排序时视作最大的优先级，排在所有设置者之后，按时间顺序）。
const priorityUnset = -1

// ProbeDataDirName 前端可视化测试探针的文件区目录名（local_data/data 下）。
const ProbeDataDirName = "ltp9_probe"

// ProbePluginID 虚拟探针插件标识（文件区隔离用，非真实加载插件）。
const ProbePluginID = "__probe__"

// ==== LTP9 权限全集（allow-*） ====

// AllowPermissionNames LTP9 支持的全部权限。
var AllowPermissionNames = []string{
	"allow-file",
	"allow-database",
	"allow-memory",
	"allow-network",
	"allow-call",
	"allow-agent",
	"allow-signal",
	"allow-certificate",
	"allow-send",
	"allow-socket",
}

// AllPermissions 权限名 → bool 查询集。
var allowedSet = func() map[string]bool {
	set := map[string]bool{}
	for _, p := range AllowPermissionNames {
		set[p] = true
	}
	return set
}()

// ==== 配置与全局（宿主可改动的可移植配置） ====

// LocalDir LTP9 运行时数据根目录（宿主可在 Init 前覆盖）。
var LocalDir = "local_data"

// DeveloperMode 开发模式：默认 false 启用 permissions.key 代码哈希校验；
// 宿主可 SetDeveloperMode(true) 跳过校验并授予全部 allow-* 权限。
var DeveloperMode = false

// InsecureTLS 是否跳过服务端 TLS 证书校验（engine 网络 fetch / http 用）。
var InsecureTLS = false

// Engine 引擎管理器全局实例（Init 时创建）。
var Engine *engine

// outboundMu 保护 outboundFn 与 agentInvoker 的并发读写。
var outboundMu sync.RWMutex

// outboundFn 插件单向通报接收实现（engine.signal 的目标，由主机注入）。
// 延迟注入：运行期任意时刻可设，故与 sendInvoker 一致用包级变量而非 Engine 字段，
// 注入早于 Init 也不会丢失。
var outboundFn func(pluginID, topic string, payload any)

// agentInvoker 前端智能体调用实现（engine.agent 真实通道，由主机注入）。
var agentInvoker func(appID, instruction string) (string, error)

// sendMu 保护 sendInvoker 的并发读写。
var sendMu sync.RWMutex

// sendInvoker 发送通道（engine.send 真实实现，由主机注入）。
// pluginID 为发起发送的插件（供宿主查会话做统一记录）。
var sendInvoker func(pluginID, kind, target string, payload any) error

// htmlRenderMu 保护 htmlRenderFn 的并发读写。
var htmlRenderMu sync.RWMutex

// htmlRenderFn HTML→图片渲染实现（engine.render.html 真实实现，由主机注入）。
// 入参为自包含 HTML 与画布尺寸，返回裸 base64 图片（JPEG）；未注入时 engine.render 返回错误提示。
var htmlRenderFn func(html string, width, height int) (string, error)

// wsMu 保护 wsServicer 的并发读写。
var wsMu sync.RWMutex

// wsServicer WebSocket 服务端传输（engine.ws 真实实现，由主机注入）。
var wsServicer *WsBridge

// platformMu 保护 platformResolver 的并发读写。
var platformMu sync.RWMutex

// platformResolver 平台能力解析器（engine.platform 真实实现，由主机注入）。
// method 取值 getName / getGroupId / lookupUser，args 为方法参数；未注入时 engine.platform 返回错误提示。
var platformResolver func(method string, args map[string]any) (any, error)

// StickerCollection LTP9 表情包记忆库集合名（image 型集合，复用记忆库的 stickers 约定；未接入时占位）。
const StickerCollection = "stickers"

// ==== 模型池（engine.llm 扩充：宿主可注入 invoker + 可选 ltp9_models.json + 回退默认） ====

// modelInvokerMu / embedInvokerMu 保护对应注入函数（延迟注入：运行期后任意时刻可设）。
var modelInvokerMu sync.RWMutex
var modelInvoker func(messages []any, opts map[string]any) (any, error)

var embedInvokerMu sync.RWMutex
var embedInvoker func(input any, opts map[string]any) (any, error)

// visionInvokerMu / visionInvoker 保护 engine.llm.vision 的宿主注入实现（识图模型池）。
var visionInvokerMu sync.RWMutex
var visionInvoker func(images []string, prompt, taskType string) (any, error)

// poolMu 保护池配置的并发读取/重载。
var poolMu sync.RWMutex
var pooledConfig *ltmpPoolConfig // nil 表示未加载（回退默认单模型路径）
var poolConfigPath string        // {LocalDir}/ltp9_models.json（首次惰性解析后缓存）

// modelUsageMu 保护模型调用次数（balance 选择策略用）。
var modelUsageMu sync.Mutex
var modelUsageCounts = map[string]int{}

// globalModelStats 全局 LLM 调用记录收集器（engine.llm 调用记录）。
var globalModelStats = &ltmStatsCollector{records: make([]ltmCallRecord, 0, 256), maxSize: 10000}

// ==== 模型/算法配置（默认直读路径，不硬编码项目私有配置） ====

// rootOverride 宿主显式指定的 LTP9 包根目录；非空时优先于 LocalDir/package。
var rootOverride string

// disabledProviderMu 保护 disabledProvider 的并发读写。
var disabledProviderMu sync.RWMutex

// disabledProvider 宿主注入的插件禁用判定：返回 true 的插件不加载（已加载的会被卸载）。
// 未注入（nil）时引擎加载全部插件，保持对其他宿主的兼容。
var disabledProvider func(pluginID string) bool

// packageRoot 计算 LTP9 包根目录。
// 默认扫描 可执行目录/LocalDir/package/，按 metadata.json 的 LTP9 标签筛选插件；
// 宿主可用 SetRootOverride 指定显式根目录（如 YaraFlow 的 goja.script_path 插件目录）。
func packageRoot() string {
	if rootOverride != "" {
		return rootOverride
	}
	execPath, err := os.Executable()
	if err != nil {
		return filepath.Join(LocalDir, "package")
	}
	execDir := filepath.Dir(execPath)
	return filepath.Join(execDir, LocalDir, "package")
}

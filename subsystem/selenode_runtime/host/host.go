// Package host 是统一推理运行时**唯一**向宿主索取能力的端口层。
//
// 设计约束（与仓库「单向依赖」约定一致）：
//   - 本模块不得 import 宿主（LunarSubsystem/LunarHarness）的任何包；
//   - 运行期需要的宿主能力全部收敛到这里，由宿主的装配层在启动时注入；
//   - 每个端口都有可用的默认实现：未注入时模块仍可独立编译、独立测试，
//     只是对应能力退化为「无日志接收端 / 临时目录 / 无进度展示 / 无句柄登记」。
//
// 端口一览：
//   - Logger       日志接收端（宿主 TUI 的日志管线）
//   - LocalDir     本地数据根目录（模型产物、缓存、状态文件都落在它下面）
//   - LocalBaseURL 本机服务根地址（把 /file/... 相对地址补成绝对地址）
//   - TaskProgress 后台任务进度（宿主 TUI 的进度视图）
//   - MediaRegistrar 媒体产物句柄登记（宿主资源库）
//   - DirectChat   外部推理直驱（非流式 / 流式）
//   - LiveSink     推理实况接收端（宿主 TUI 的「推理实况」，智能体调用与 HTTP 调用同屏）
package host

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
)

// ==== 日志 ====

// Logger 宿主日志接收端：签名与宿主 console/logger 的对外函数一一对应，
// 参数是格式化模板与参数本身（不预格式化），保证宿主侧的钩子、着色、
// 告警与音效行为与迁移前完全一致。
type Logger interface {
	// Info 打印一条信息级日志（无子标题）
	Info(module, format string, v ...any)
	// SubInfo 打印一条带子标题的信息级日志
	SubInfo(module, sub, format string, v ...any)
	// Warn 打印一条警告级日志
	Warn(module, format string, v ...any)
	// Error 打印一条错误级日志
	Error(module, format string, v ...any)
}

var (
	loggerMu sync.RWMutex
	logger   Logger
)

// SetLogger 注入宿主日志接收端；传 nil 恢复默认（写到标准错误）。
func SetLogger(l Logger) {
	loggerMu.Lock()
	logger = l
	loggerMu.Unlock()
}

// currentLogger 读取已注入的日志接收端（持锁取值，调用方在锁外使用）。
func currentLogger() Logger {
	loggerMu.RLock()
	defer loggerMu.RUnlock()
	return logger
}

// Info 打印一条信息级日志（无子标题）。
func Info(module, format string, v ...any) {
	if l := currentLogger(); l != nil {
		l.Info(module, format, v...)
		return
	}
	fallbackPrint("INFO", module, "", format, v...)
}

// SubInfo 打印一条带子标题的信息级日志。
func SubInfo(module, sub, format string, v ...any) {
	if l := currentLogger(); l != nil {
		l.SubInfo(module, sub, format, v...)
		return
	}
	fallbackPrint("INFO", module, sub, format, v...)
}

// Warn 打印一条警告级日志。
func Warn(module, format string, v ...any) {
	if l := currentLogger(); l != nil {
		l.Warn(module, format, v...)
		return
	}
	fallbackPrint("WARN", module, "", format, v...)
}

// Error 打印一条错误级日志。
func Error(module, format string, v ...any) {
	if l := currentLogger(); l != nil {
		l.Error(module, format, v...)
		return
	}
	fallbackPrint("ERROR", module, "", format, v...)
}

// fallbackPrint 未注入日志接收端时的最小输出（宿主的日志管线不参与）。
func fallbackPrint(level, module, sub, format string, v ...any) {
	tag := module
	if sub != "" {
		tag = module + "-" + sub
	}
	fmt.Fprintf(os.Stderr, "[%s][%s] -> %s\n", level, tag, fmt.Sprintf(format, v...))
}

// ==== 本地数据根目录 / 服务地址 ====

var (
	pathMu   sync.RWMutex
	localDir = func() string { return "local_data" }
	baseURL  = func() string { return "" }
)

// SetLocalDirProvider 注入本地数据根目录提供者（宿主传自己的 config.LocalDir）。
func SetLocalDirProvider(fn func() string) {
	if fn == nil {
		return
	}
	pathMu.Lock()
	localDir = fn
	pathMu.Unlock()
}

// SetLocalBaseURLProvider 注入本机服务根地址提供者（宿主传自己的 LocalBaseURL）。
func SetLocalBaseURLProvider(fn func() string) {
	if fn == nil {
		return
	}
	pathMu.Lock()
	baseURL = fn
	pathMu.Unlock()
}

// SwapLocalDir 临时把本地数据根目录固定为 dir，返回恢复函数。
//
// 供测试隔离使用：t.Cleanup(host.SwapLocalDir(t.TempDir())) 即可把产物写进临时目录。
func SwapLocalDir(dir string) func() {
	fixed := func() string { return dir }
	pathMu.Lock()
	previous := localDir
	localDir = fixed
	pathMu.Unlock()
	return func() {
		pathMu.Lock()
		localDir = previous
		pathMu.Unlock()
	}
}

// SwapBaseURL 临时把本机服务根地址固定为 base，返回恢复函数（测试隔离用）。
func SwapBaseURL(base string) func() {
	fixed := func() string { return base }
	pathMu.Lock()
	previous := baseURL
	baseURL = fixed
	pathMu.Unlock()
	return func() {
		pathMu.Lock()
		baseURL = previous
		pathMu.Unlock()
	}
}

// LocalDir 返回本地数据根目录（未注入时为相对路径 local_data）。
func LocalDir() string {
	pathMu.RLock()
	fn := localDir
	pathMu.RUnlock()
	if fn == nil {
		return "local_data"
	}
	return fn()
}

// LocalBaseURL 返回本机服务根地址（未注入时为空串，调用方按「保持原样」处理）。
func LocalBaseURL() string {
	pathMu.RLock()
	fn := baseURL
	pathMu.RUnlock()
	if fn == nil {
		return ""
	}
	return fn()
}

// ==== 后台任务进度 ====

// TaskProgress 后台任务进度接收端（宿主 TUI 的进度视图）。
type TaskProgress interface {
	// Begin 登记一个任务（同 key 重复调用重置进度）
	Begin(key, label string)
	// Report 按「已完成 / 总数」上报阶段进度
	Report(key, stage string, done, total int)
	// End 标记任务结束
	End(key string)
	// Fail 标记任务失败并保留原因
	Fail(key, reason string)
}

var (
	progressMu sync.RWMutex
	progress   TaskProgress
)

// SetTaskProgress 注入后台任务进度接收端；传 nil 表示不展示进度。
func SetTaskProgress(p TaskProgress) {
	progressMu.Lock()
	progress = p
	progressMu.Unlock()
}

// BeginTask 登记一个后台任务（未注入进度接收端时为空操作）。
func BeginTask(key, label string) {
	if p := currentProgress(); p != nil {
		p.Begin(key, label)
	}
}

// ReportTask 上报阶段进度（未注入进度接收端时为空操作）。
func ReportTask(key, stage string, done, total int) {
	if p := currentProgress(); p != nil {
		p.Report(key, stage, done, total)
	}
}

// EndTask 标记任务结束（未注入进度接收端时为空操作）。
func EndTask(key string) {
	if p := currentProgress(); p != nil {
		p.End(key)
	}
}

// FailTask 标记任务失败并保留原因（未注入进度接收端时为空操作）。
func FailTask(key, reason string) {
	if p := currentProgress(); p != nil {
		p.Fail(key, reason)
	}
}

func currentProgress() TaskProgress {
	progressMu.RLock()
	defer progressMu.RUnlock()
	return progress
}

// ==== 媒体产物句柄登记 ====

// MediaRegistrar 宿主资源库的句柄登记入口。
type MediaRegistrar interface {
	// RegisterAbsPath 为本地绝对路径登记句柄，返回规范化相对路径与句柄
	RegisterAbsPath(absPath string) (canonicalRel string, handle string)
}

var (
	registrarMu sync.RWMutex
	registrar   MediaRegistrar
)

// SetMediaRegistrar 注入媒体产物登记端；传 nil 表示不登记（产物仍落盘可用）。
func SetMediaRegistrar(r MediaRegistrar) {
	registrarMu.Lock()
	registrar = r
	registrarMu.Unlock()
}

// RegisterMedia 为本地媒体产物登记句柄；未注入时返回空串（调用方保留原相对路径）。
func RegisterMedia(absPath string) (canonicalRel string, handle string) {
	registrarMu.RLock()
	r := registrar
	registrarMu.RUnlock()
	if r == nil {
		return "", ""
	}
	return r.RegisterAbsPath(absPath)
}

// ==== 外部非流式推理直驱 ====

// DirectRequest 一次直驱请求：消息数组与其余参数原样透传。
type DirectRequest struct {
	// Model 调用方给的模型名（OpenAI 的 model 字段）：空表示按配置默认的主推理模型；
	// 由 HTTP 面解析成运行期可装载的键（用途名或备用模型 id）后传到这里。
	Model string
	// Messages 完整消息数组（原样透传给模型）
	Messages json.RawMessage
	// Params 其余请求参数（temperature / top_p / tools 等）
	Params map[string]json.RawMessage
}

// DirectResult 直驱结果。
//
// 思考正文（Reasoning）随结果返回：HTTP 面以 DeepSeek 风格的 reasoning_content
// 输出思考，这是 HTTP 调用方与 TUI 实况共同需要的字段；它不进入智能体上下文，
// 也不进入任何导出结构。
type DirectResult struct {
	// Content 助手正文
	Content string
	// Reasoning 思考正文（DeepSeek 风格 reasoning_content）
	Reasoning string
	// ToolCalls 模型要求的工具调用（原样 JSON，未触发时为 nil）
	ToolCalls json.RawMessage
	// FinishReason 结束原因（stop / tool_calls / length）
	FinishReason string
	// PromptTokens 本次输入 token（引擎实测；未回报时为 0）
	PromptTokens int
	// CompletionTokens 本次输出 token（引擎实测；未回报时为 0）
	CompletionTokens int
	// CachedTokens 输入里命中 KV 前缀缓存的 token（引擎实测；未回报时为 0）
	CachedTokens int
	// AppendOnly 该模型只能按纯追加方式复用上下文
	AppendOnly bool
}

// DirectDeltaFunc 流式增量回调：kind 为 content / think，返回 false 表示取消。
type DirectDeltaFunc func(kind, text string) bool

var (
	directMu     sync.RWMutex
	directChat   func(ctx context.Context, req DirectRequest) (DirectResult, error)
	directStream func(ctx context.Context, req DirectRequest, onDelta DirectDeltaFunc) (DirectResult, error)
)

// SetDirectChat 注入外部非流式推理直驱实现（宿主把引擎接到协议层后提供）。
func SetDirectChat(fn func(ctx context.Context, req DirectRequest) (DirectResult, error)) {
	directMu.Lock()
	directChat = fn
	directMu.Unlock()
}

// SetDirectStream 注入外部流式推理直驱实现。
//
// 未注入时由运行时模块自带的直驱实现（chat 包）承担，因此独立编译的引擎
// 不需要宿主提供任何实现即可对外提供流式输出。
func SetDirectStream(fn func(ctx context.Context, req DirectRequest, onDelta DirectDeltaFunc) (DirectResult, error)) {
	directMu.Lock()
	directStream = fn
	directMu.Unlock()
}

// DirectChatFunc 返回已注入的非流式直驱实现（未注入时 ok=false）。
func DirectChatFunc() (func(ctx context.Context, req DirectRequest) (DirectResult, error), bool) {
	directMu.RLock()
	defer directMu.RUnlock()
	return directChat, directChat != nil
}

// DirectStreamFunc 返回已注入的流式直驱实现（未注入时 ok=false）。
func DirectStreamFunc() (func(ctx context.Context, req DirectRequest, onDelta DirectDeltaFunc) (DirectResult, error), bool) {
	directMu.RLock()
	defer directMu.RUnlock()
	return directStream, directStream != nil
}

// DirectChat 执行一次外部非流式推理；未注入时返回明确错误。
func DirectChat(ctx context.Context, req DirectRequest) (DirectResult, error) {
	directMu.RLock()
	fn := directChat
	directMu.RUnlock()
	if fn == nil {
		return DirectResult{}, fmt.Errorf("统一推理引擎未接入直驱入口")
	}
	return runDirect(ctx, req, fn)
}

// runDirect 做直驱请求的公共校验后调用实现。
func runDirect(ctx context.Context, req DirectRequest, fn func(context.Context, DirectRequest) (DirectResult, error)) (DirectResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(strings.TrimSpace(string(req.Messages))) == 0 {
		return DirectResult{}, fmt.Errorf("messages 不能为空")
	}
	return fn(ctx, req)
}

package console

import (
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// SetFrontendHooks 注入前端管理能力（宿主在 TUI 启动前调用）：
//   - chatProbe：前端群聊在线探针（nil 表示未知状态）
//   - chatRelaunch：前端群聊窗口唤起器（nil 表示不支持重启）
func SetFrontendHooks(chatProbe func() bool, chatRelaunch func() error) {
	frontendStatusMu.Lock()
	defer frontendStatusMu.Unlock()
	statusChat = chatProbe
	relaunchChat = chatRelaunch
}

// ==== 数据导出钩子注入 ====

// DataDumpResult 一次数据导出的结果
type DataDumpResult struct {
	Path    string // 落盘路径（相对程序根目录，供用户查找）
	Bytes   int    // 文件字节数
	Records int    // 记录条数（日志行数 / 轮次数 / 上下文消息数）
}

var (
	// dumpHookMu 保护数据导出钩子
	dumpHookMu sync.RWMutex
	// logsDumpHook 原始日志导出（由宿主注入）
	logsDumpHook func() (DataDumpResult, error)
	// transcriptDumpHook 核心智能实况（模型调用轮次）导出（由宿主注入）
	transcriptDumpHook func() (DataDumpResult, error)
	// agentContextDumpHook 单个智能体的全部模型上下文导出（由宿主注入；agent 为智能体 ID）
	agentContextDumpHook func(agent string) (DataDumpResult, error)
)

// SetDataDumpHooks 注入数据导出能力（宿主在 TUI 启动前调用）：
//   - logs：导出原始日志缓冲为文件；
//   - transcript：导出核心智能实况的模型调用轮次为文件；
//   - agentContext：按智能体 ID 导出该智能体的全部模型上下文为文件。
//
// 三者都由宿主落盘：数据虽分别来自本包（日志缓冲 / 轮次缓冲）与基座的调用快照，
// 但**落盘路径与配置属于宿主**，且导出格式必须与对外端点共用同一份定义
// （宿主实现进程内直调端点处理器，避免"控制台导出的文件"与"端点拿到的文件"分叉）。
func SetDataDumpHooks(
	logs func() (DataDumpResult, error),
	transcript func() (DataDumpResult, error),
	agentContext func(agent string) (DataDumpResult, error),
) {
	dumpHookMu.Lock()
	defer dumpHookMu.Unlock()
	logsDumpHook = logs
	transcriptDumpHook = transcript
	agentContextDumpHook = agentContext
}

// DumpLogs 导出原始日志（钩子未注入时返回 errNotWired）
func DumpLogs() (DataDumpResult, error) {
	dumpHookMu.RLock()
	hook := logsDumpHook
	dumpHookMu.RUnlock()
	if hook == nil {
		return DataDumpResult{}, errNotWired
	}
	return hook()
}

// DumpTranscript 导出核心智能实况的模型调用轮次（钩子未注入时返回 errNotWired）
func DumpTranscript() (DataDumpResult, error) {
	dumpHookMu.RLock()
	hook := transcriptDumpHook
	dumpHookMu.RUnlock()
	if hook == nil {
		return DataDumpResult{}, errNotWired
	}
	return hook()
}

// DumpAgentContext 导出指定智能体的全部模型上下文（钩子未注入时返回 errNotWired）
func DumpAgentContext(agent string) (DataDumpResult, error) {
	dumpHookMu.RLock()
	hook := agentContextDumpHook
	dumpHookMu.RUnlock()
	if hook == nil {
		return DataDumpResult{}, errNotWired
	}
	return hook(agent)
}

// ==== 统一推理运行时状态钩子 ====
//
// 统一推理运行时是独立模块，控制台不 import 它：引擎是否就绪、选定的推理后端
// 与槽位在位情况都由宿主在启动时注入。控制台只负责展示，不参与推理与装载。

// RuntimeSlot 一个推理槽位的在位状态
type RuntimeSlot struct {
	Slot   string // 槽位名（gpu_generate / cpu_tool / cpu_align / tts 等）
	Model  string // 当前在位模型 ID（空表示未装载）
	Loaded bool   // 是否已装载
}

// RuntimeStatus 统一推理运行时的状态摘要（渲染数据源，由宿主注入的 status 钩子提供）
type RuntimeStatus struct {
	Enabled bool          // 引擎是否已就绪
	Backend string        // 选定的推理后端（cuda / cpu；空表示未知）
	Slots   []RuntimeSlot // 槽位状态
}

var (
	// runtimeStatusMu 保护运行时状态钩子
	runtimeStatusMu sync.RWMutex
	// runtimeStatusHook 读取运行时状态（由宿主注入）
	runtimeStatusHook func() RuntimeStatus
)

// SetRuntimeStatusHook 注入运行时状态读取能力（宿主在 TUI 启动前调用）。
func SetRuntimeStatusHook(hook func() RuntimeStatus) {
	runtimeStatusMu.Lock()
	defer runtimeStatusMu.Unlock()
	runtimeStatusHook = hook
}

// getRuntimeStatus 读取运行时状态；未注入时返回零值与 false。
func getRuntimeStatus() (RuntimeStatus, bool) {
	runtimeStatusMu.RLock()
	hook := runtimeStatusHook
	runtimeStatusMu.RUnlock()
	if hook == nil {
		return RuntimeStatus{}, false
	}
	return hook(), true
}

// ==== 模型推理人工中断钩子 ====
//
// 「推理实况」屏的 c 键需要取消进行中的模型请求并原地重试。
// 取消与重试的实现归 protocol/agentbase（唯一模型入口），控制台只负责触发与展示回执。

var (
	// modelInterruptMu 保护模型中断钩子
	modelInterruptMu sync.RWMutex
	// modelInterruptHook 中断并重启进行中的模型推理，返回被中断的角色标签
	modelInterruptHook func() []string
)

// SetModelInterruptHook 注入模型推理中断能力（宿主在 TUI 启动前调用）。
func SetModelInterruptHook(hook func() []string) {
	modelInterruptMu.Lock()
	defer modelInterruptMu.Unlock()
	modelInterruptHook = hook
}

// interruptModelInference 中断当前全部模型推理并要求重新执行。
// 未注入钩子或当前没有进行中的调用时返回空切片。
func interruptModelInference() []string {
	modelInterruptMu.RLock()
	hook := modelInterruptHook
	modelInterruptMu.RUnlock()
	if hook == nil {
		return nil
	}
	return hook()
}

// ==== Go 智能体工具目录 ====

var (
	// toolCatalogMu 保护工具目录钩子
	toolCatalogMu sync.RWMutex
	// toolCatalogHook 由宿主汇总全部 Go 智能体的工具清单
	toolCatalogHook func() []agentinfo.Agent
)

// SetToolCatalogHook 注入 Go 智能体工具目录（宿主在 TUI 启动前调用）。
func SetToolCatalogHook(hook func() []agentinfo.Agent) {
	toolCatalogMu.Lock()
	defer toolCatalogMu.Unlock()
	toolCatalogHook = hook
}

// getToolCatalog 读取工具目录；未注入时返回 nil，由界面明确提示。
func getToolCatalog() []agentinfo.Agent {
	toolCatalogMu.RLock()
	hook := toolCatalogHook
	toolCatalogMu.RUnlock()
	if hook == nil {
		return nil
	}
	return hook()
}

// ==== 桌面操纵钩子 ====
//
// 桌面操纵直接操作真实桌面键鼠，存在安全风险：不从月华 LTPX 工具链暴露，
// 控制台也不再发起任务。本屏只做两件事：展示桌面操纵的运行状态并允许随时中断，
// 以及展示 / 接收桌面操作密钥——琉璃必须先由用户在本机输入密钥解锁，才能操作桌面。

// DesktopOperatorStatus 桌面操纵运行状态摘要（渲染数据源，由宿主注入的 status 钩子提供）
type DesktopOperatorStatus struct {
	Running     bool      // 是否正在运行
	Stopping    bool      // 是否已请求中断、正在等待退出
	Instruction string    // 本轮指令
	StartedAt   time.Time // 启动时间
	FinishedAt  time.Time // 结束时间（未结束时为零值）
	Result      string    // 成功时的结果文本
	Error       string    // 失败/中断原因（空串表示无）
}

// DesktopKeyState 桌面操作密钥与解锁状态（渲染数据源，由宿主注入的 state 钩子提供）
type DesktopKeyState struct {
	Key      string // 当前桌面操作密钥：完整展示，用户需照抄输入才能解锁
	Unlocked bool   // 是否已解锁；解锁后琉璃才能操作桌面
}

var (
	// desktopOperatorHookMu 保护桌面操纵控制钩子
	desktopOperatorHookMu sync.RWMutex
	// desktopOperatorStopHook 中断当前任务（返回是否确有任务在运行）
	desktopOperatorStopHook func() bool
	// desktopOperatorStatusHook 读取运行状态
	desktopOperatorStatusHook func() DesktopOperatorStatus
	// desktopKeyStateHook 读取桌面操作密钥与解锁状态
	desktopKeyStateHook func() DesktopKeyState
	// desktopKeyUnlockHook 校验密钥并解锁（密钥不符时返回错误且保持锁定）
	desktopKeyUnlockHook func(key string) error
	// desktopKeyLockHook 撤销解锁
	desktopKeyLockHook func()
)

// SetDesktopOperatorHooks 注入桌面操纵的中断与状态能力（宿主在 TUI 启动前调用；nil 表示不支持）
// stop 返回是否确有任务被中断，便于调用方决定是否提示。
func SetDesktopOperatorHooks(stop func() bool, status func() DesktopOperatorStatus) {
	desktopOperatorHookMu.Lock()
	defer desktopOperatorHookMu.Unlock()
	desktopOperatorStopHook = stop
	desktopOperatorStatusHook = status
}

// SetDesktopKeyHooks 注入桌面操作密钥的读取与解锁 / 上锁能力（宿主在 TUI 启动前调用）。
func SetDesktopKeyHooks(state func() DesktopKeyState, unlock func(key string) error, lock func()) {
	desktopOperatorHookMu.Lock()
	defer desktopOperatorHookMu.Unlock()
	desktopKeyStateHook = state
	desktopKeyUnlockHook = unlock
	desktopKeyLockHook = lock
}

// stopDesktopOperator 中断桌面操纵并返回是否确有任务在运行（未注入时返回 false）
func stopDesktopOperator() bool {
	desktopOperatorHookMu.RLock()
	hook := desktopOperatorStopHook
	desktopOperatorHookMu.RUnlock()
	if hook == nil {
		return false
	}
	return hook()
}

// getDesktopOperatorStatus 读取桌面操纵状态；宿主未注入时返回空状态
func getDesktopOperatorStatus() (DesktopOperatorStatus, bool) {
	desktopOperatorHookMu.RLock()
	hook := desktopOperatorStatusHook
	desktopOperatorHookMu.RUnlock()
	if hook == nil {
		return DesktopOperatorStatus{}, false
	}
	return hook(), true
}

// getDesktopKeyState 读取桌面操作密钥与解锁状态；未注入时返回 false。
func getDesktopKeyState() (DesktopKeyState, bool) {
	desktopOperatorHookMu.RLock()
	hook := desktopKeyStateHook
	desktopOperatorHookMu.RUnlock()
	if hook == nil {
		return DesktopKeyState{}, false
	}
	return hook(), true
}

// unlockDesktopKey 校验并解锁桌面操作（未注入时返回 errNotWired）。
func unlockDesktopKey(key string) error {
	desktopOperatorHookMu.RLock()
	hook := desktopKeyUnlockHook
	desktopOperatorHookMu.RUnlock()
	if hook == nil {
		return errNotWired
	}
	return hook(key)
}

// lockDesktopKey 撤销桌面操作解锁（未注入时静默）。
func lockDesktopKey() {
	desktopOperatorHookMu.RLock()
	hook := desktopKeyLockHook
	desktopOperatorHookMu.RUnlock()
	if hook != nil {
		hook()
	}
}

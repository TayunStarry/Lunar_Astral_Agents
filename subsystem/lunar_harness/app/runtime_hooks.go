package app

// runtime_hooks.go 统一推理运行时的宿主端口与 TUI 钩子装配。
//
// 统一推理运行时（subsystem/selenode_runtime）是独立模块，只允许本模块单向依赖它；
// 它运行期需要的宿主能力全部由这里注入，模块内部不再 import 本项目的任何包：
//   - 日志            → engine/console/logger（原始日志 / 告警 / 音效与迁移前一致）
//   - 后台任务进度    → engine/taskprogress（控制台进度视图）
//   - 媒体句柄登记    → engine/resource（产物进资源库）
//   - 推理实况        → engine/console（HTTP 调用的「网络请求」条目与智能体同屏）
//
// 直驱实现不在这里注入：非流式 / 流式直驱都由运行时模块自带的 chat 包承担，
// 宿主只把实况接收端接上，两端（宿主主导编译 / 引擎独立编译）走同一条实现路径。
//
// 数据根目录与本机服务地址不在这里注入：它们由 engine/config 的 init 直接挂上
// 「读取函数」，配置一经改写运行时立刻可见，不依赖装配顺序。
//
// 注入必须在引擎装配与其他子系统首次调用之前完成：运行时的日志、落盘与句柄
// 登记都依赖这些端口，晚注入会丢掉装配期的日志与首个产物。

import (
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"LunarSubsystem/LunarHarness/engine/console"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/resource"
	"LunarSubsystem/LunarHarness/engine/taskprogress"
	"LunarSubsystem/SelenodeRuntime/host"
	"LunarSubsystem/SelenodeRuntime/runtime"
)

// runtimeLogSink 把运行时日志原样转进统一日志层。
//
// 只做转发，不预格式化：格式化模板与参数一起交给 logger，宿主的子标题着色、
// 告警音效与调试快照钩子因此与迁移前完全一致。
type runtimeLogSink struct{}

// Info 信息级日志（无子标题）
func (runtimeLogSink) Info(module, format string, v ...any) { logger.Info(module, format, v...) }

// SubInfo 带子标题的信息级日志
func (runtimeLogSink) SubInfo(module, sub, format string, v ...any) {
	logger.SubInfo(module, sub, format, v...)
}

// Warn 警告级日志
func (runtimeLogSink) Warn(module, format string, v ...any) { logger.Warn(module, format, v...) }

// Error 错误级日志
func (runtimeLogSink) Error(module, format string, v ...any) { logger.Error(module, format, v...) }

// runtimeProgressSink 把运行时的后台任务进度接进控制台进度视图。
type runtimeProgressSink struct{}

// Begin 登记任务
func (runtimeProgressSink) Begin(key, label string) { taskprogress.Begin(key, label) }

// Report 上报阶段进度
func (runtimeProgressSink) Report(key, stage string, done, total int) {
	taskprogress.Report(key, stage, done, total)
}

// End 结束任务
func (runtimeProgressSink) End(key string) { taskprogress.End(key) }

// runtimeMediaSink 把运行时产物登记进资源库。
type runtimeMediaSink struct{}

// RegisterAbsPath 为产物登记句柄（返回规范化相对路径与句柄）
func (runtimeMediaSink) RegisterAbsPath(absPath string) (string, string) {
	return resource.RegisterAbsPath(absPath)
}

// runtimeLiveSink 把运行时侧的推理实况接进控制台「推理实况」屏。
//
// 外部 HTTP 调用不携带智能体 ID，运行时统一给它「网络请求」角色：这里原样转成
// 控制台的流式事件，与前端的智能体条目共用一套轮次缓冲，所以一次生成在界面上
// 只有一条时间线，不区分调用方是谁。
//
// 只做展示：不记模型计量、不续热点名单——那两项按智能体归属统计，网络请求
// 掺进来会把命中率与热点判断带偏。
type runtimeLiveSink struct{}

// Begin 登记一轮开始
func (runtimeLiveSink) Begin(role string) { console.StreamBegin(role) }

// Model 上报本轮实测模型
func (runtimeLiveSink) Model(role, model string) { console.StreamModel(role, model) }

// Delta 推送增量（思考 / 正文）
func (runtimeLiveSink) Delta(role, kind, text string) {
	streamKind := console.KindContent
	if kind == "think" {
		streamKind = console.KindThink
	}
	console.StreamDelta(role, streamKind, text)
}

// End 标记一轮结束
func (runtimeLiveSink) End(role string) { console.StreamEnd(role) }

// wireRuntimeHostPorts 注入统一推理运行时所需的全部宿主能力。
func wireRuntimeHostPorts() {
	host.SetLogger(runtimeLogSink{})
	host.SetTaskProgress(runtimeProgressSink{})
	host.SetMediaRegistrar(runtimeMediaSink{})
	host.SetLiveSink(runtimeLiveSink{})
}

// WireTUIRuntimeHooks 把运行时状态注入控制台「推理实况」屏。
//
// 控制台不 import 运行时：它只读宿主注入的状态摘要，用于展示引擎是否就绪、
// 选定的推理后端与槽位在位情况。槽位逐个列出会挤掉更重要的速度 / 命中率指标，
// 因此这里只给聚合后的在位数量，细节仍以「模型清单」端点为准。
//
// 这里注入的是**缓存读取器**而不是实时读取器：控制台在每一帧都会调用它，
// 而实时读取要跨进运行时、解析后端 JSON，一旦运行时侧任何一环开始等待
// （例如未来又有人把状态查询接到推理锁上），整个界面就会跟着停帧。
// 快照由独立协程按固定节拍刷新，渲染路径只做一次原子读。
func WireTUIRuntimeHooks() {
	startRuntimeStatusCache()
	console.SetRuntimeStatusHook(currentRuntimeStatus)
}

// runtimeStatusInterval 控制台运行时状态缓存的刷新节拍。
//
// 250ms 与「运行实况」的计量采样同量级：界面看到的在位变化不会有可感知的滞后，
// 刷新协程也远远跟不上渲染帧率，不会去和推理抢 CPU。
const runtimeStatusInterval = 250 * time.Millisecond

var (
	// runtimeStatusCache 最近一次刷新的运行时状态（渲染路径只读它）。
	runtimeStatusCache atomic.Pointer[console.RuntimeStatus]
	// runtimeStatusMu 保护刷新协程的启停（只在装配与优雅关闭线程上争用）。
	runtimeStatusMu sync.Mutex
	// runtimeStatusStop 停止缓存刷新协程的通道（未启动时为 nil）。
	runtimeStatusStop chan struct{}
)

// currentRuntimeStatus 读取缓存快照；缓存尚未建立时返回「未知」而不是去实时查询。
//
// 渲染路径必须无条件快速返回：宁可这一帧显示「未知」，也不能让某一帧去等推理。
func currentRuntimeStatus() console.RuntimeStatus {
	if p := runtimeStatusCache.Load(); p != nil {
		return *p
	}
	return console.RuntimeStatus{}
}

// startRuntimeStatusCache 建立初始快照并启动刷新协程（重复调用为空操作）。
func startRuntimeStatusCache() {
	runtimeStatusMu.Lock()
	defer runtimeStatusMu.Unlock()
	if runtimeStatusStop != nil {
		return
	}
	stop := make(chan struct{})
	runtimeStatusStop = stop
	// 先同步落一份，保证控制台首帧就有内容可读。
	snapshot := readRuntimeStatus()
	runtimeStatusCache.Store(&snapshot)
	go func() {
		ticker := time.NewTicker(runtimeStatusInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				next := readRuntimeStatus()
				runtimeStatusCache.Store(&next)
			}
		}
	}()
}

// stopRuntimeStatusCache 停止刷新协程（控制台退出后由优雅关闭调用）。
func stopRuntimeStatusCache() {
	runtimeStatusMu.Lock()
	defer runtimeStatusMu.Unlock()
	if runtimeStatusStop != nil {
		close(runtimeStatusStop)
		runtimeStatusStop = nil
	}
}

// readRuntimeStatus 实时组装一次运行时状态（只在刷新协程里调用）。
func readRuntimeStatus() console.RuntimeStatus {
	status := console.RuntimeStatus{Enabled: runtime.Enabled()}
	// 展示用摘要（选定后端在进程内固定），不取实时设备信息：
	// 这里 4 次/秒，没必要为一串不变的字符去问原生库。
	if raw := runtime.BackendSummary(); raw != "" {
		var info struct {
			Selected string `json:"selected"`
		}
		if json.Unmarshal([]byte(raw), &info) == nil {
			status.Backend = info.Selected
		}
	}
	for _, slot := range runtime.SlotSnapshot() {
		status.Slots = append(status.Slots, console.RuntimeSlot{
			Slot:   slot.Slot,
			Model:  slot.Model,
			Loaded: slot.Loaded,
		})
	}
	return status
}

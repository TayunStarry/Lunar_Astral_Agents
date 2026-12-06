package app

// runtime_hooks.go 统一推理运行时的宿主端口与 TUI 钩子装配。
//
// 统一推理运行时（subsystem/selenode_runtime）是独立模块，只允许本模块单向依赖它；
// 它运行期需要的宿主能力全部由这里注入，模块内部不再 import 本项目的任何包：
//   - 日志            → engine/console/logger（原始日志 / 告警 / 音效与迁移前一致）
//   - 后台任务进度    → engine/taskprogress（控制台进度视图）
//   - 媒体句柄登记    → engine/resource（产物进资源库）
//   - 直驱入口        → engine/selenodebridge（把引擎接到 protocol/agentbase 的直驱）
//
// 数据根目录与本机服务地址不在这里注入：它们由 engine/config 的 init 直接挂上
// 「读取函数」，配置一经改写运行时立刻可见，不依赖装配顺序。
//
// 注入必须在引擎装配与其他子系统首次调用之前完成：运行时的日志、落盘与句柄
// 登记都依赖这些端口，晚注入会丢掉装配期的日志与首个产物。

import (
	"encoding/json"

	"LunarSubsystem/LunarHarness/engine/console"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/resource"
	"LunarSubsystem/LunarHarness/engine/selenodebridge"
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

// wireRuntimeHostPorts 注入统一推理运行时所需的全部宿主能力。
func wireRuntimeHostPorts() {
	host.SetLogger(runtimeLogSink{})
	host.SetTaskProgress(runtimeProgressSink{})
	host.SetMediaRegistrar(runtimeMediaSink{})
	host.SetDirectChat(selenodebridge.DirectChat)
}

// WireTUIRuntimeHooks 把运行时状态注入控制台「推理实况」屏。
//
// 控制台不 import 运行时：它只读宿主注入的状态摘要，用于展示引擎是否就绪、
// 选定的推理后端与槽位在位情况。槽位逐个列出会挤掉更重要的速度 / 命中率指标，
// 因此这里只给聚合后的在位数量，细节仍以「模型清单」端点为准。
func WireTUIRuntimeHooks() {
	console.SetRuntimeStatusHook(func() console.RuntimeStatus {
		status := console.RuntimeStatus{Enabled: runtime.Enabled()}
		if raw := runtime.BackendInfo(); raw != "" {
			var info struct {
				Selected string `json:"selected"`
			}
			if json.Unmarshal([]byte(raw), &info) == nil {
				status.Backend = info.Selected
			}
		}
		if sched := runtime.Scheduler(); sched != nil {
			for _, slot := range sched.Status() {
				status.Slots = append(status.Slots, console.RuntimeSlot{
					Slot:   slot.Slot,
					Model:  slot.Model,
					Loaded: slot.Loaded,
				})
			}
		}
		return status
	})
}

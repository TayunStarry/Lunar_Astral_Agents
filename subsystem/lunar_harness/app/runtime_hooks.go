package app

// runtime_hooks.go 统一推理运行时的宿主端口装配。
//
// 统一推理运行时（subsystem/selenode_runtime）是独立模块，只允许本模块单向依赖它；
// 它运行期需要的宿主能力全部由这里注入，模块内部不再 import 本项目的任何包：
//   - 日志            → engine/logger（原始日志 / 告警 / 音效）
//   - 后台任务进度    → engine/taskprogress（任务进度状态）
//   - 媒体句柄登记    → engine/resource（产物进资源库）
//   - 推理实况        → engine/logbuf（HTTP 调用的「网络请求」轮次）
//
// 直驱实现不在这里注入：非流式 / 流式直驱都由运行时模块自带的 chat 包承担。
// 数据根目录与本机服务地址由 engine/config 挂上读取函数，配置改写后运行时立即可见。
// 注入必须在引擎装配与其他子系统首次调用之前完成。

import (
	"LunarSubsystem/LunarHarness/engine/logbuf"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/resource"
	"LunarSubsystem/LunarHarness/engine/taskprogress"
	"LunarSubsystem/SelenodeRuntime/host"
)

// runtimeLogSink 把运行时日志原样转进统一日志层。
type runtimeLogSink struct{}

func (runtimeLogSink) Info(module, format string, v ...any) { logger.Info(module, format, v...) }

func (runtimeLogSink) SubInfo(module, sub, format string, v ...any) {
	logger.SubInfo(module, sub, format, v...)
}

func (runtimeLogSink) Warn(module, format string, v ...any) { logger.Warn(module, format, v...) }

func (runtimeLogSink) Error(module, format string, v ...any) { logger.Error(module, format, v...) }

// runtimeProgressSink 把运行时后台任务进度接进宿主进度状态。
type runtimeProgressSink struct{}

func (runtimeProgressSink) Begin(key, label string) { taskprogress.Begin(key, label) }

func (runtimeProgressSink) Report(key, stage string, done, total int) {
	taskprogress.Report(key, stage, done, total)
}

func (runtimeProgressSink) End(key string) { taskprogress.End(key) }

func (runtimeProgressSink) Fail(key, reason string) { taskprogress.Fail(key, reason) }

// runtimeMediaSink 把运行时产物登记进资源库。
type runtimeMediaSink struct{}

func (runtimeMediaSink) RegisterAbsPath(absPath string) (string, string) {
	rel, handle, err := resource.RegisterAbsPath(absPath)
	if err != nil {
		logger.Warn("RuntimeMedia", "登记生成产物句柄失败(%s): %v", absPath, err)
	}
	return rel, handle
}

// runtimeLiveSink 把运行时侧的推理实况接进遥测轮次缓冲。
// 外部 HTTP 调用不携带智能体 ID，统一登记为「网络请求」角色。
type runtimeLiveSink struct{}

func (runtimeLiveSink) Begin(role string) { logbuf.StreamBegin(role) }

func (runtimeLiveSink) Model(role, model string) { logbuf.StreamModel(role, model) }

func (runtimeLiveSink) Delta(role, kind, text string) {
	streamKind := logbuf.KindContent
	if kind == "think" {
		streamKind = logbuf.KindThink
	}
	logbuf.StreamDelta(role, streamKind, text)
}

func (runtimeLiveSink) End(role string) { logbuf.StreamEnd(role) }

// wireRuntimeHostPorts 注入统一推理运行时所需的全部宿主能力。
func wireRuntimeHostPorts() {
	host.SetLogger(runtimeLogSink{})
	host.SetTaskProgress(runtimeProgressSink{})
	host.SetMediaRegistrar(runtimeMediaSink{})
	host.SetLiveSink(runtimeLiveSink{})
}

package runmode

// runmode.go 宿主运行模式门控（完整模式 / 纯服务器模式）。
//
// 纯服务器模式用于把同一个 Lunar_Harness 进程当作 AI 服务器使用：
// 只保留统一推理、资源库与任务服务等非人格核心能力，暂停全部人格思维 Tick、
// 前端/桌宠窗口与人格消息/交互。门控状态放在独立叶子包中，避免
// app / persona / agentstatus / config 等包之间产生循环依赖。
//
// 状态由 TUI 总览开关或启动参数通过 app 层统一写入；各消费入口在
// 调度、入队、出站推送与开窗处读取该状态。

import "sync/atomic"

var pureServer atomic.Bool

// PureServerMode 报告当前是否处于纯服务器模式。
func PureServerMode() bool { return pureServer.Load() }

// SetPureServerMode 设置纯服务器模式开关。
func SetPureServerMode(enabled bool) { pureServer.Store(enabled) }

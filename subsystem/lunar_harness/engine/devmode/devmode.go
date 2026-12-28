package devmode

// devmode.go 开发者模式（general.system.developer）的运行时门控。
//
// 开关支持运行期热切换，无需重启进程：
//   - 开启后启动时不自动弹出前端窗口（启动阶段读取当前门控）；
//   - 新建的 WebView 窗口开放内置开发者工具（F12）；
//   - 暂停人格思维 Tick 调度与桌宠运行，前端界面与其他业务机制保持原有运行状态；
//   - 告警调试快照全局始终生效，不再受该开关控制。
//
// 门控只保存一个原子布尔值：config 包负责解析配置文件，app 层负责
// 把初始值与热切换结果写入这里；下层包只读取 Enabled()。

import "sync/atomic"

var enabled atomic.Bool

// Enabled 报告开发者模式当前是否开启。
func Enabled() bool { return enabled.Load() }

// Set 设置开发者模式开关（仅由 app 层调用）。
func Set(on bool) { enabled.Store(on) }
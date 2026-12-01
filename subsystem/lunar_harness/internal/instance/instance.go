// Package instance 处置单实例闸门里的旧实例：
// 定位同一程序的旧进程，关闭其控制台窗口并等待退出，超时后再强制终止。
//
// 为什么必须关闭控制台：TUI 跑在控制台的备用屏幕上，进程被强杀时来不及恢复，
// 会留下一个无法操作的终端页面。关闭控制台窗口会让 conhost 向挂接进程派发
// CTRL_CLOSE_EVENT（Go 运行时映射为 SIGTERM），旧实例因此走正常退出路径还原屏幕。
package instance

import "strconv"

// InstanceFlag 内部位置参数名：主程序启动时自拉起，用于关闭指定 PID 的旧实例。
//
// 刻意用位置参数而不是命令行标志：config 包的 init 会先于 main 解析命令行，
// 未注册的 -flag 会让助手进程以「flag provided but not defined」直接退出。
const InstanceFlag = "close-instance"

// CloseInstanceArg 解析关闭助手的位置参数 close-instance <pid>。
func CloseInstanceArg(args []string) (int, bool) {
	if len(args) != 2 || args[0] != InstanceFlag {
		return 0, false
	}
	pid, err := strconv.Atoi(args[1])
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}

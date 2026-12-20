package logbuf

// console.go 标准流接管所需的控制台输出句柄探测。
//
// 日志管线接管进程级 stdout/stderr 后，原生库直写诊断仍可能落到终端；
// 这里在接管前自取一个独立读写句柄作为安全输出目标，避免后续关闭继承句柄
// 影响终端呈现。

import (
	"os"

	"golang.org/x/term"
)

// isConsoleFile 句柄是否为可用的控制台句柄。
func isConsoleFile(f *os.File) bool {
	return f != nil && term.IsTerminal(int(f.Fd()))
}

// consoleOut 取控制台输出句柄（优先 O_RDWR，取不到再退回只写）。
func consoleOut() *os.File {
	if f, err := os.OpenFile("CONOUT$", os.O_RDWR, 0); err == nil {
		return f
	}
	if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		return f
	}
	return nil
}

// resolveRenderTarget 选择独立控制台句柄；无控制台环境退回继承的 stdout。
func resolveRenderTarget() interface{ Write([]byte) (int, error) } {
	if f := consoleOut(); f != nil {
		return f
	}
	return os.Stdout
}

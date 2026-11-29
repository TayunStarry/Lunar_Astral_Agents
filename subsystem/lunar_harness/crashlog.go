package main

// crashlog.go Go 运行时致命错误落盘，与 engine/console/logfile.go 的常规日志旁路互补：
//   - 常规日志：每行同步追加到 local_data/logs/app-YYYYMMDD.log；
//   - 本文件：未恢复的 panic / fatal error 由 runtime 直接写进 local_data/logs/crash.log。
// 两者都不依赖 TUI 内存缓冲，进程被杀后仍可诊断。

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"
)

// installCrashOutput 把运行时崩溃输出接到 crash.log，返回的文件句柄由 runtime 复制，
// 调用方可以立即关闭；返回值为实际文件路径（失败时为空）。
func installCrashOutput() string {
	dir := filepath.Join("local_data", "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	path := filepath.Join(dir, "crash.log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return ""
	}
	defer f.Close()

	_, _ = fmt.Fprintf(f, "\n===== run %s pid=%d =====\n", time.Now().Format(time.RFC3339), os.Getpid())
	if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
		return ""
	}
	return path
}

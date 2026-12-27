package main

// crashlog.go Go 运行时致命错误落盘：未恢复的 panic / fatal error 由 runtime 直接
// 追加写进当日运行日志 local_data/logs/app-YYYYMMDD.log，与 engine/logbuf 的常规
// 日志旁路共用同一个扁平目录与文件，不再单独维护 crash.log。
// runtime 直写文件描述符、不经过 Go 日志管线，因此必须在启动最早期接管。

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"
)

// crashLogPath 返回给定时刻对应的运行日志路径。
func crashLogPath(now time.Time) string {
	return filepath.Join("local_data", "logs", "app-"+now.Format("20060102")+".log")
}

// installCrashOutput 把运行时崩溃输出接到当日运行日志，返回实际文件路径（失败时为空）。
// 文件句柄由 runtime 复制，调用方可以立即关闭。
func installCrashOutput() string {
	now := time.Now()
	path := crashLogPath(now)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return ""
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return ""
	}
	defer f.Close()

	_, _ = fmt.Fprintf(f, "\n===== run %s pid=%d =====\n", now.Format(time.RFC3339), os.Getpid())
	if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
		return ""
	}
	return path
}
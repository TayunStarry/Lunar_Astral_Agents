//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// startDetached 以独立会话启动子进程并立即释放句柄，不等待其退出
func startDetached(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

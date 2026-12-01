//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

// 创建独立控制台与进程组：被启动程序不继承启动器的标准流，
// 因此启动器不会因管道未关闭而阻塞；脚本结束后其控制台窗口自动关闭。
const (
	createNewProcessGroup = 0x00000200
	createNewConsole      = 0x00000010
)

// startDetached 以独立控制台启动子进程并立即释放句柄，不等待其退出
func startDetached(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: createNewProcessGroup | createNewConsole,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

//go:build !windows

package main

import (
	"os/exec"
	"runtime"
)

// hideOwnConsole 非 Windows 平台没有独立终端窗口问题。
func hideOwnConsole() {}

// 非 Windows 平台由系统命令直接打开浏览器，命令会立即返回，无法跟踪页面关闭。
func openWindow(url, root string, width, height int, _ func()) error {
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		cmd = exec.Command("open", url)
	} else {
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}

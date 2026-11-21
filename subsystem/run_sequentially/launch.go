package main

import (
	"os/exec"
	"path/filepath"
	"strings"
)

// buildLaunchCommand 按扩展名构造启动命令：
//   - exe：直接创建进程；
//   - bat / cmd：交给 cmd /c call 执行，call 能正确处理带空格的路径并在脚本结束后退出；
//   - ps1：交给 Windows PowerShell 以 -File 执行，并绕过执行策略限制。
//
// 工作目录统一设为目标所在目录，与资源管理器中双击启动的行为一致。
func buildLaunchCommand(target string) *exec.Cmd {
	var cmd *exec.Cmd
	switch strings.ToLower(filepath.Ext(target)) {
	case ".bat", ".cmd":
		cmd = exec.Command("cmd", "/c", "call", target)
	case ".ps1":
		cmd = exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", target)
	default:
		cmd = exec.Command(target)
	}
	cmd.Dir = filepath.Dir(target)
	return cmd
}

// launch 启动单个目标；只负责“拉起”，不等待被启动程序退出
func launch(target string) error {
	return startDetached(buildLaunchCommand(target))
}

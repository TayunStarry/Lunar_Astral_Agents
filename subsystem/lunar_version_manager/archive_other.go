//go:build !windows

package main

import "os/exec"

// newArchiveCommand 在非 Windows 平台直接创建命令。
func newArchiveCommand(name string, args ...string) *exec.Cmd {
	return exec.Command(name, args...)
}

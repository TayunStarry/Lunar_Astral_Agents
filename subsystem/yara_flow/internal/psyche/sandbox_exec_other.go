//go:build !windows

package psyche

import (
	"os"
	"path/filepath"
	"syscall"
)

// isReparsePoint 非 Windows 上没有重解析点概念；符号链接由 EvalSymlinks 解析。
func isReparsePoint(string) bool { return false }

// isHardLinked 判断文件是否被多个目录项链接（POSIX 用 nlink）。
func isHardLinked(p string) bool {
	info, err := os.Lstat(p)
	if err != nil {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Nlink > 1
}

// prepareCommandTree 用进程组当进程树边界：超时/取消时整组一起杀。
func prepareCommandTree() (*commandTree, error) {
	return &commandTree{
		sys:  &syscall.SysProcAttr{Setpgid: true},
		kill: func(pid int) { _ = syscall.Kill(-pid, syscall.SIGKILL) },
	}, nil
}

// killProcessTree 结束整个进程组（Job/进程组不可用时的兜底）。
func killProcessTree(pid int) { _ = syscall.Kill(-pid, syscall.SIGKILL) }

// prepareShellSandbox 在非 Windows 上只做进程组和运行目录收拢；
// 写入边界依赖文件工具自己的路径校验（这里没有低完整性令牌那样的 OS 级隔离）。
func prepareShellSandbox(root string) (*shellSandbox, error) {
	if _, err := ensureShellRuntimeDirs(root); err != nil {
		return nil, err
	}
	return &shellSandbox{
		env: sandboxEnvWith(map[string]string{
			"TMPDIR":          filepath.Join(root, ".sandbox", "tmp"),
			"HOME":            filepath.Join(root, ".sandbox", "home"),
			"XDG_CACHE_HOME":  filepath.Join(root, ".sandbox", "xdg", "cache"),
			"XDG_CONFIG_HOME": filepath.Join(root, ".sandbox", "xdg", "config"),
			"GOCACHE":         filepath.Join(root, ".sandbox", "go", "cache"),
			"GOMODCACHE":      filepath.Join(root, ".sandbox", "go", "mod"),
			"GOPATH":          filepath.Join(root, ".sandbox", "go", "path"),
		}),
		sys: &syscall.SysProcAttr{Setpgid: true},
		kill: func(pid int) {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		},
	}, nil
}

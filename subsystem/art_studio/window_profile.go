package main

import (
	"path/filepath"
	"runtime"
	"strings"
)

// 浏览器进程命令行解析（纯函数，便于在任意平台单测）。

// commandLineSwitchValue 从 Chromium 进程命令行中读取形如 --flag=value / --flag="value" 的开关值。
// flag 需包含开头的 "--" 与结尾的 "="；开关名不区分大小写，且必须位于命令行开头或空白之后，
// 避免命中其它参数值里的子串。值带双引号时会在闭合引号处截断（无闭合引号则取到行尾）。
func commandLineSwitchValue(cmdline, flag string) (string, bool) {
	lower := strings.ToLower(cmdline)
	needle := strings.ToLower(flag)
	for search := 0; search < len(lower); {
		pos := strings.Index(lower[search:], needle)
		if pos < 0 {
			return "", false
		}
		start := search + pos
		end := start + len(needle)
		if start == 0 || cmdline[start-1] == ' ' || cmdline[start-1] == '\t' {
			rest := cmdline[end:]
			if strings.HasPrefix(rest, `"`) {
				if quote := strings.IndexByte(rest[1:], '"'); quote >= 0 {
					return rest[1 : 1+quote], true
				}
				return rest[1:], true
			}
			if sp := strings.IndexAny(rest, " \t"); sp >= 0 {
				return rest[:sp], true
			}
			return rest, true
		}
		search = start + 1
	}
	return "", false
}

// isProfileBrowserMainProcess 判断一条浏览器进程命令行是否属于指定 profile 的浏览器主进程。
// Chromium 的子进程（渲染器、GPU、网络服务、crashpad 等）命令行都带 --type=，需要排除。
func isProfileBrowserMainProcess(cmdline, profile string) bool {
	if _, isChild := commandLineSwitchValue(cmdline, "--type="); isChild {
		return false
	}
	dir, ok := commandLineSwitchValue(cmdline, "--user-data-dir=")
	if !ok || strings.TrimSpace(dir) == "" {
		return false
	}
	return sameProfileDir(dir, profile)
}

func cleanProfileDir(dir string) string {
	return filepath.Clean(strings.TrimSpace(dir))
}

func isWindowsPathMode() bool {
	return runtime.GOOS == "windows"
}

// sameProfileDir 比较两个 profile 目录是否指向同一位置（Windows 不区分大小写与斜杠方向）。
func sameProfileDir(a, b string) bool {
	ca := cleanProfileDir(a)
	cb := cleanProfileDir(b)
	if isWindowsPathMode() {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

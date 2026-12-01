//go:build !windows

package main

// initConsole 非 Windows 平台无需处理控制台代码页
func initConsole() {}

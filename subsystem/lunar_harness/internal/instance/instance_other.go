//go:build !windows

package instance

// CloseInstance 非 Windows 平台没有控制台窗口语义，无法处置。
func CloseInstance(pid int) int { return 1 }

// TerminateRunning 非 Windows 平台不参与旧实例处置。
func TerminateRunning() bool { return false }

// ReleaseConsole 非 Windows 平台无需解除控制台挂接。
func ReleaseConsole() {}

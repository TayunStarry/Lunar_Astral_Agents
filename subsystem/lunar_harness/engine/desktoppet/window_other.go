//go:build !windows

package desktoppet

// window_other.go 非 Windows 平台不提供原生透明悬浮精灵。

import "errors"

// Open 非 Windows 平台不支持原生分层窗口。
func Open(opts Options) error {
	return errors.New("桌面悬浮窗仅支持 Windows")
}

// Close 非 Windows 平台无窗口可关闭。
func Close() {}

// IsOpen 非 Windows 平台始终未打开。
func IsOpen() bool { return false }

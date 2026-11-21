//go:build !windows

package browser

import (
	"fmt"
	"os/exec"
	"runtime"
)

// IsWebViewSupported 检查平台是否支持 WebView（非 Windows 平台不支持）
func IsWebViewSupported() bool {
	return false
}

// OpenBrowser 使用系统默认浏览器打开 URL
func OpenBrowser(url string) {
	var cmd string
	var args []string

	switch runtime.GOOS {
	case "darwin":
		cmd = "open"
		args = []string{url}
	default:
		cmd = "xdg-open"
		args = []string{url}
	}

	_ = exec.Command(cmd, args...).Start()
}

// GetLocalURL 返回本地 URL
func GetLocalURL(port int) string {
	return fmt.Sprintf("http://localhost:%d", port)
}

// SetDuoAgentActive 通知宿主智能体接入/结束真浏览器（非 Windows 平台无双面板，无操作）
func SetDuoAgentActive(active bool) {}

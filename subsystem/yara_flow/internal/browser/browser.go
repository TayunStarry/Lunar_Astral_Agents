//go:build windows

package browser

import (
	"flag"
	"os/exec"
	"runtime"
)

var (
	WebViewTitle     = flag.String("webview-title", "YaraFlow", "webview 窗口标题")
	WebViewWidth     = flag.Int("webview-width", 1024, "webview 窗口宽度")
	WebViewHeight    = flag.Int("webview-height", 768, "webview 窗口高度")
	WebViewMinWidth  = flag.Int("webview-min-width", 400, "webview 窗口最小宽度")
	WebViewMinHeight = flag.Int("webview-min-height", 400, "webview 窗口最小高度")
	WebViewResizable = flag.Bool("webview-resizable", true, "webview 窗口是否可调整大小")
	Developer        = flag.Bool("developer", false, "启用调试模式, 显示详细日志和 F12 开发者工具")
)

// DeveloperEnabled 是否启用 F12 开发者工具（由 config 驱动，默认 false）
var DeveloperEnabled = false

// openSystemBrowser 在系统默认浏览器中打开指定 URL
func openSystemBrowser(url string) {
	var cmd string
	var args []string

	switch runtime.GOOS {
	case "windows":
		cmd = "cmd"
		args = []string{"/c", "start", url}
	case "darwin":
		cmd = "open"
		args = []string{url}
	default:
		cmd = "xdg-open"
		args = []string{url}
	}

	if err := exec.Command(cmd, args...).Start(); err != nil {
	}
}

// OpenBrowser 使用浏览器打开指定 URL（优先 WebView，回退系统浏览器）
func OpenBrowser(url string) {
	if !IsWebViewSupported() {
		openSystemBrowser(url)
		return
	}
	go StartWebViewBrowser(url)
}

// IsWebViewSupported 检查平台是否支持 WebView
func IsWebViewSupported() bool {
	switch runtime.GOOS {
	case "windows", "darwin", "linux":
		return true
	default:
		return false
	}
}

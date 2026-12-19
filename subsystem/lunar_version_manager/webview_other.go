//go:build !windows || !cgo

package main

// 无 WebView2 / 非 Windows 时的兜底：用系统浏览器承载同一套界面。

func runDesktop(url string, quit <-chan struct{}) {
	if err := openSystemBrowser(url); err != nil {
		logf("[ERROR] 打开浏览器失败: %v", err)
		return
	}
	<-quit
}

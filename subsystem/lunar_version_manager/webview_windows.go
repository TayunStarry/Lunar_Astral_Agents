//go:build windows && cgo

package main

// WebView2 原生窗口：只承载本地界面，不显示地址栏与终端。

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	webview "github.com/webview/webview_go"
)

func runDesktop(url string, quit <-chan struct{}) {
	root := filepath.Dir(selfPath())
	if root != "" {
		_ = os.Setenv("WEBVIEW2_USER_DATA_FOLDER", filepath.Join(root, "local_data", "cache", "webview2"))
	}
	ready := make(chan webview.WebView, 1)
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		w := webview.New(false)
		if w == nil {
			ready <- nil
			close(done)
			return
		}
		w.SetTitle("星月智能 · 版本管理器")
		w.SetSize(1320, 840, webview.HintNone)
		w.SetSize(1100, 700, webview.HintMin)
		w.Navigate(url)
		ready <- w
		w.Run()
		close(done)
	}()

	w := <-ready
	if w == nil {
		logf("[WARN] WebView2 不可用，改用系统浏览器打开界面")
		if err := openSystemBrowser(url); err != nil {
			logf("[ERROR] 打开浏览器失败: %v", err)
			return
		}
		<-quit
		return
	}

	procIsWindow := syscall.NewLazyDLL("user32.dll").NewProc("IsWindow")
	iconApplied := false
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-quit:
			w.Dispatch(func() { w.Terminate() })
			select {
			case <-done:
			case <-time.After(2 * time.Second):
			}
			return
		case <-ticker.C:
			hwnd := w.Window()
			if hwnd == nil {
				continue
			}
			h := uintptr(hwnd)
			if ret, _, _ := procIsWindow.Call(h); ret == 0 {
				return
			}
			if !iconApplied {
				if applyWindowIcon(h) {
					iconApplied = true
					logf("[INFO] 已设置应用窗口图标")
				}
			}
		}
	}
}

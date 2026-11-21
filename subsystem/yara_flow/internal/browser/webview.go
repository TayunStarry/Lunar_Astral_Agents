//go:build windows

package browser

import (
	"fmt"
	"net/http"
	"net/url"
	"runtime"
	"time"

	webview "github.com/webview/webview_go"
)

func waitForServer(rawURL string) {
	if _, err := url.Parse(rawURL); err != nil {
		return
	}

	timeout := time.After(10 * time.Second)
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()

	// 等待 HTTP 服务真正就绪：TCP 端口打开不代表 handler 已注册，
	// 直接探测 /health 确保 webview 打开时后端已可正常响应
	client := &http.Client{Timeout: 500 * time.Millisecond}
	for {
		select {
		case <-timeout:
			return
		case <-ticker.C:
			resp, err := client.Get(rawURL + "/health")
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					return
				}
			}
		}
	}
}

// StartWebViewBrowser 在主线程启动 webview（需在已锁定的 OS 线程中调用）
func StartWebViewBrowser(targetURL string) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	webviewMutex.Lock()
	if webviewRunning {
		webviewMutex.Unlock()
		return
	}
	webviewRunning = true
	webviewMutex.Unlock()

	defer func() {
		webviewMutex.Lock()
		webviewRunning = false
		w := webviewInstance
		webviewInstance = nil
		webviewMutex.Unlock()

		if w != nil {
			w.Terminate()
		}
		select {
		case webviewClosedCh <- struct{}{}:
		default:
		}
	}()

	waitForServer(targetURL)

	w := createWebView()
	if w == nil {
		return
	}

	navigateWebView(targetURL)

	w.Run()
}

func createWebView() webview.WebView {
	webviewMutex.Lock()
	defer webviewMutex.Unlock()

	if webviewInstance != nil {
		return webviewInstance
	}

	w := webview.New(DeveloperEnabled)
	if w == nil {
		return nil
	}

	w.SetTitle(*WebViewTitle)
	w.SetSize(*WebViewWidth, *WebViewHeight, webview.HintNone)

	if *WebViewMinWidth > 0 && *WebViewMinHeight > 0 {
		w.SetSize(*WebViewMinWidth, *WebViewMinHeight, webview.HintMin)
	}

	if !*WebViewResizable {
		w.SetSize(*WebViewWidth, *WebViewHeight, webview.HintFixed)
	}

	webviewInstance = w

	setWindowIcon(w.Window())

	return w
}

func navigateWebView(targetURL string) {
	webviewMutex.Lock()
	defer webviewMutex.Unlock()

	if webviewInstance == nil {
		return
	}
	webviewInstance.Navigate(targetURL)
}

// GetLocalURL 构建本地访问 URL
// 使用 localhost 而非局域网 IP：webview 与浏览器同源，避免因局域网 IP
// 连接异常（防火墙/代理/未就绪）导致前端与后端失联
func GetLocalURL(port int) string {
	return fmt.Sprintf("http://localhost:%d", port)
}

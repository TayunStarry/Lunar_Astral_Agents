//go:build windows

package browser

import (
	"sync"

	webview "github.com/webview/webview_go"
)

var (
	webviewMutex    sync.Mutex
	webviewInstance webview.WebView
	webviewRunning  bool
	webviewClosedCh = make(chan struct{}, 1)
)

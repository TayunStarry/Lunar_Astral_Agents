//go:build windows

// browser-view 是"可交互浏览器视图"的阶段1原型：
// 打开一个 WebView2 真浏览器窗口（你能直接看、直接用鼠标键盘点/接管），
// 同时为该浏览器打开一个 CDP 调试端口，让智能体(chromedp)能连进同一台浏览器去操作它。
// 目的是验证"程序里的可交互真浏览器 + 智能体CDP控制 + 用户手动接管"这条技术路。
package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"time"

	"github.com/chromedp/chromedp"
	webview "github.com/webview/webview_go"
)

// findFreePort 找一个空闲的 TCP 端口（本机 CDP 调试端口）
func findFreePort() int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 9333
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// waitCDPReady 轮询等待 WebView2 的 CDP /json/version 就绪
func waitCDPReady(port int) bool {
	client := &http.Client{Timeout: 500 * time.Millisecond}
	for i := 0; i < 60; i++ {
		u := fmt.Sprintf("http://127.0.0.1:%d/json/version", port)
		resp, err := client.Get(u)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return true
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	return false
}

func main() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	cdpPort := findFreePort()
	// 关键：让 WebView2(Edge 内核)打开 CDP 调试端口，
	// 这样智能体能用 chromedp 连接"同一台"浏览器进行控制。
	os.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", "--remote-debugging-port="+strconv.Itoa(cdpPort))

	w := webview.New(true)
	if w == nil {
		fmt.Println("创建可交互浏览器视图失败（需要 WebView2 运行时）")
		return
	}
	defer w.Destroy()
	w.SetTitle("YaraFlow · 可交互浏览器视图（原型）")
	w.SetSize(1100, 760, webview.HintNone)
	w.SetSize(500, 400, webview.HintMin)

	startURL := "https://sr.mihoyo.com"
	w.Navigate(startURL)

	// 智能体侧：通过 CDP 连接这台可交互浏览器，控制它导航（你窗口里会看到变化）。
	go func() {
		fmt.Println("等待浏览器 CDP 就绪（端口", cdpPort, "）...")
		if !waitCDPReady(cdpPort) {
			fmt.Println("CDP 端口未就绪，智能体无法连接这台浏览器")
			return
		}
		allocCtx, allocCancel := chromedp.NewRemoteAllocator(context.Background(),
			"http://127.0.0.1:"+strconv.Itoa(cdpPort))
		defer allocCancel()
		ctx, cancel := chromedp.NewContext(allocCtx)
		defer cancel()
		// 等浏览器稳定几秒再用智能体去导航（模拟智能体接管操作）
		time.Sleep(3 * time.Second)
		fmt.Println("智能体正在通过 CDP 控制这台浏览器（导航到示例页）...")
		if err := chromedp.Run(ctx, chromedp.Navigate("https://example.com")); err != nil {
			fmt.Println("智能体通过 CDP 控制失败:", err)
			return
		}
		fmt.Println("智能体已成功控制这台浏览器。你现在也可以直接在窗口里点击/输入（接管）。")
	}()

	// 消息循环：窗口保持打开，直到用户关闭
	w.Run()
}

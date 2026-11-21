//go:build windows

// native-view 是"真·内嵌浏览器"阶段4的独立原型：一个原生窗口里同时放下
// 控制面板(左) + 真浏览器(右)，左右都是真 WebView2。右面板开启 CDP，
// 智能体和用户操作的是同一个真实浏览器实例。
package main

/*
#cgo windows CXXFLAGS: -DWEBVIEW_STATIC -DWEBVIEW_EDGE -std=c++14 -I${SRCDIR}/vendor/mswebview2
#cgo windows LDFLAGS: -static -ladvapi32 -lole32 -lshell32 -lshlwapi -luser32 -lversion

#include <stdlib.h>
int native_view_host_run(const char* leftURL, const char* rightURL);
*/
import "C"

import (
	"fmt"
	"net"
	"os"
	"runtime"
	"strconv"
	"unsafe"
)

// findFreePort 找一个空闲 TCP 端口（本机 CDP 调试端口）
func findFreePort() int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 9333
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func main() {
	// Win32 + WebView2 必须在主线程跑消息循环
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	cdpPort := findFreePort()
	// 让整颗 Edge 内核打开 CDP 调试端口：智能体可用 chromedp 连"同一台"浏览器，
	// 右面板就是真浏览器，用户能直接打字/滚动/点击，智能体也能操作它。
	os.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", "--remote-debugging-port="+strconv.Itoa(cdpPort))

	// 左面板：控制台占位页。右面板：真浏览器，先打开一个示例页。
	leftURL := C.CString("data:text/html,<style>*{margin:0;font-family:sans-serif}body{display:flex;align-items:center;justify-content:center;height:100vh;background:#0f1115;color:#e6e6e6}</style><div><h1>控制面板</h1><p>真浏览器在右边，可直接操作。</p></div>")
	rightURL := C.CString("https://example.com")
	defer C.free(unsafe.Pointer(leftURL))
	defer C.free(unsafe.Pointer(rightURL))

	fmt.Println("CDP 调试端口:", cdpPort)
	fmt.Println("窗口说明：左边=控制台，右边=真浏览器（可直接点击/输入），智能体通过 CDP 控制右侧同一实例。")

	rc := C.native_view_host_run(leftURL, rightURL)
	fmt.Println("native-view 已退出，返回码:", rc)
}

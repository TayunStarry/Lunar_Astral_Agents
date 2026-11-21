//go:build windows

package browser

/*
#cgo windows CXXFLAGS: -std=c++14 -I${SRCDIR}/webview2hdr
#cgo windows LDFLAGS: -lole32 -luser32 -lshell32 -lshlwapi -lversion -lgdi32

int native_duo_host_run(const char* leftURL, const char* rightURL);
void native_duo_set_browser_visible(int visible);
void native_duo_set_agent_active(int active);
long long native_duo_user_idle_ms(void);

#include <stdlib.h>
*/
import "C"

import (
	"net"
	"os"
	"runtime"
	"strconv"
	"sync/atomic"
	"unsafe"
)

var (
	duoActive  atomic.Bool  // 当前是否处于双面板模式
	duoCdpPort atomic.Int32 // 右面板(真浏览器)的 CDP 调试端口
)

// findFreePort 找一个空闲的 TCP 端口（本机 CDP 调试端口）
func findFreePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// OpenDuoView 打开"控制面板 + 真浏览器"双面板原生窗口：
//   - 左面板 = panelURL（控制台 WebUI，展示所有原有页面）
//   - 右面板 = browserURL（真浏览器），默认隐藏，进浏览器代理页时由
//     SetDuoBrowserVisible(true) 显示。
//   - 整颗 Edge 内核开启 CDP 调试端口（返回端口号），供智能体连接并操作右面板同一实例。
//
// OpenDuoView 在独立 goroutine（锁定 OS 线程）里跑宿主消息循环，立即返回。
func OpenDuoView(panelURL, browserURL string) (int, error) {
	port, err := findFreePort()
	if err != nil {
		return 0, err
	}
	os.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", "--remote-debugging-port="+strconv.Itoa(port))
	duoCdpPort.Store(int32(port))

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		duoActive.Store(true)
		defer duoActive.Store(false)

		lp := C.CString(panelURL)
		rp := C.CString(browserURL)
		defer C.free(unsafe.Pointer(lp))
		defer C.free(unsafe.Pointer(rp))

		C.native_duo_host_run(lp, rp)
		os.Unsetenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS")
	}()

	return port, nil
}

// SetDuoBrowserVisible 显示/隐藏右侧真浏览器面板（跨线程安全）。
// 仅双面板模式生效；单窗口模式下为空操作，不影响原有行为。
func SetDuoBrowserVisible(v bool) {
	if !duoActive.Load() {
		return
	}
	value := 0
	if v {
		value = 1
	}
	C.native_duo_set_browser_visible(C.int(value))
}

// SetDuoAgentActive 通知宿主：智能体正在接入（true）/已结束（false）右面板真浏览器。
// 右面板平时是"懒加载 + 隐藏即挂起"状态：不通知唤醒的话，它可能停在 about:blank
// 或处于挂起态，CDP 找不到可操作的 target。接入期间宿主保持唤醒，
// 结束后若用户没在看则重新挂起，避免后台空转涨内存。
// 仅双面板模式生效；单窗口模式下为空操作。
func SetDuoAgentActive(active bool) {
	if !duoActive.Load() {
		return
	}
	value := 0
	if active {
		value = 1
	}
	C.native_duo_set_agent_active(C.int(value))
}

// BrowserUserIdleMs 返回距用户最后一次操作右侧真浏览器过去了多少毫秒。
// 返回 -1 表示从未检测到用户输入（或不在双面板模式）。
// 只有"真人操作"才走 Win32 消息循环（CDP 注入的输入不经过），因此该值
// 能准确反映"用户此刻是否正在手动接管"，供智能体内循环据此让位暂停。
func BrowserUserIdleMs() int64 {
	if !duoActive.Load() {
		return -1
	}
	return int64(C.native_duo_user_idle_ms())
}

// DuoActive 当前是否处于双面板模式
func DuoActive() bool {
	return duoActive.Load()
}

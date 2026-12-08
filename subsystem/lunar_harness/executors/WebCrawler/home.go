package WebCrawler

// home.go 检索首页窗口（「网页搜索:首页」）的常驻复用。
//
// 以前每次检索都新建一扇首页窗口，并在结果提取完成前把它关掉：既付出一次
// WebView2 创建/销毁的时间，用户刚看到的搜索结果页也随窗口一起消失。
// 现在首页窗口在进程内常驻：存活就直接复用（下一次检索只是换个检索页），
// 只有窗口尚未开启或已被用户关闭时才新建。

import (
	"sync"

	"LunarSubsystem/LunarHarness/engine/browser"
)

const (
	// homeWindowTitle 首页窗口标题
	homeWindowTitle = "网页搜索:首页"
	// homeWindowWidth / homeWindowHeight 首页窗口初始尺寸
	homeWindowWidth  = 1280
	homeWindowHeight = 860
)

// homeWindow 常驻的检索首页窗口句柄
type homeWindow struct {
	mu   sync.Mutex
	sess *browser.WebViewSession
}

// searchHome 进程内唯一的检索首页窗口
var searchHome homeWindow

// acquire 返回可用的首页窗口：存活则复用，未开启或已被用户关闭时才新建。
func (h *homeWindow) acquire() (*browser.WebViewSession, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.sess != nil {
		if h.sess.IsAlive() {
			return h.sess, nil
		}
		h.sess.Close() // 幂等：用户已关窗时为空操作
		h.sess = nil
	}
	sess, err := browser.OpenWebViewSession("", homeWindowTitle, homeWindowWidth, homeWindowHeight)
	if err != nil {
		return nil, err
	}
	h.sess = sess
	return sess, nil
}

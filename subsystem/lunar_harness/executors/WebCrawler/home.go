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
	// searchHomeURL 首页窗口新建时的默认检索首页（与首选搜索引擎一致）
	searchHomeURL = "https://cn.bing.com/"
)

// homeWindow 常驻的检索首页窗口句柄
type homeWindow struct {
	mu   sync.Mutex
	sess *browser.WebViewSession
}

// searchHome 进程内唯一的检索首页窗口
var searchHome homeWindow

// acquireWithURL 返回可用的首页窗口：存活则复用，未开启或已被用户关闭时才新建。
// 新建时直接以 initialURL 作为起始地址（空串表示由检索流程自行导航）。
func (h *homeWindow) acquireWithURL(initialURL string) (*browser.WebViewSession, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.sess != nil {
		if h.sess.IsAlive() {
			return h.sess, nil
		}
		h.sess.Close() // 幂等：用户已关窗时为空操作
		h.sess = nil
	}
	sess, err := browser.OpenWebViewSession(initialURL, homeWindowTitle, homeWindowWidth, homeWindowHeight)
	if err != nil {
		return nil, err
	}
	h.sess = sess
	return sess, nil
}

// acquire 返回可用的首页窗口（供联网检索复用）。
func (h *homeWindow) acquire() (*browser.WebViewSession, error) {
	return h.acquireWithURL("")
}

// OpenHomeWindow 打开（或复用）月华的浏览器首页窗口，供主控端快捷按钮调用。
// 窗口尚未打开时新建并直接在创建时加载默认检索首页；窗口已存活时保留当前页面，
// 避免打断正在进行的检索。不要把导航推迟到 Snapshot / Eval 之后：新建会话的初始
// 空白页上绑定脚本尚未注入，Snapshot 会超时并导致首页窗口停在空白页。
func OpenHomeWindow() error {
	_, err := searchHome.acquireWithURL(searchHomeURL)
	return err
}

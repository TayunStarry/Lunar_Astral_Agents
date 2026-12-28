package browser

// WebView 会话管理器：后端可驱动的多实例 webview 窗口（网络搜索代理的基础设施）。
//
// 与 StartWebViewBrowser 的「单实例、启动即阻塞」模型不同，每个会话在独立 OS 线程上
// 创建并运行自己的 webview 实例，注册表持有引用供 HTTP 端点跨线程驱动：
//   - Navigate / EvalJSON 经 Dispatch 投递到会话的 UI 线程执行
//   - EvalJSON 的返回值经 Bind 注入的 __lunarReport 回调回传（UI 线程 → 缓冲通道 → 调用方）
//   - 用户直接关闭窗口时 Run 返回，会话自动注销并释放资源

import (
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"LunarSubsystem/LunarHarness/engine/logger"

	webview "github.com/webview/webview_go"
)

// WebViewSession 一个后端可驱动的 webview 会话实例
type WebViewSession struct {
	ID    string
	Title string

	wv         webview.WebView
	navigateMu sync.Mutex // 串行化 EvalJSON / Navigate，避免结果通道串扰

	resultMu  sync.Mutex
	resultCh  chan string // 最近一次 Eval 的结果回传通道（__lunarReport 回调写入）
	closedCh  chan struct{}
	closeOnce sync.Once
	aliveFlag atomic.Int32

	// lifeMu 串行化「原生 webview 调用」与「销毁」：Run 返回后先置 dead 再 Destroy，
	// 所有 Dispatch/Navigate/Eval 都必须持锁并检查 dead，避免把消息投递给已释放的
	// 原生对象（这是搜索结束、窗口关闭后偶发进程卡死/崩溃的根因）。
	lifeMu  sync.Mutex
	dead    bool
	closing bool

	// abandoned 创建方已超时放弃：窗口一旦进入事件循环就自动关闭，避免留下无主窗口
	abandoned atomic.Bool

	unregister func()
}

// 会话注册表
var (
	sessionRegistryMu  sync.Mutex
	sessionRegistry    = map[string]*WebViewSession{}
	sessionRegistryNew string // 最近创建的会话 ID（网络搜索代理默认复用）
	// sessionIDSeq 会话 ID 原子序列：并发打开多个窗口时保证进程内严格唯一。
	sessionIDSeq atomic.Uint64
	// webViewCreateSem 串行化原生 webview 的「创建 → 初始化 → Bind」阶段。
	// webview_go/WebView2 在多个线程同时 webview_create/webview_bind 时会在共享窗口类
	// 与 WebView2 环境初始化上竞争，表现为进程 0xc0000005 崩溃或全部创建超时；
	// 窗口进入消息循环后彼此独立，可并行加载和滚动抓取，因此只锁创建阶段。
	webViewCreateSem = make(chan struct{}, 1)
)

// errWebViewSessionAbandoned 创建方已超时放弃，排队中的 goroutine 不再真正创建窗口。
var errWebViewSessionAbandoned = errors.New("webview 会话已放弃")

// nextSessionID 生成进程内唯一的会话 ID。
// 旧实现用 time.Now().UnixNano()%1_000_000，Windows 时钟粒度下并发创建会撞号，
// 导致注册表按 ID 索引时后创建的会话覆盖先创建的会话。
func nextSessionID() string {
	return fmt.Sprintf("wv-%d", sessionIDSeq.Add(1))
}

// createNativeWebView 串行创建并初始化原生 webview 实例。
// webview_go 的 Windows 后端在并发执行 webview_create / webview_bind 时会竞争共享的
// Win32 窗口类与 WebView2 环境初始化，导致 0xc0000005 崩溃或全部创建超时；
// 这里用容量 1 的信号量严格串行「创建 → 设置窗口 → Bind → 首次导航」，
// 返回后窗口立即进入独立消息循环，后续加载、滚动抓取与关闭仍可并行。
func createNativeWebView(s *WebViewSession, url, title string, width, height int) (webview.WebView, error) {
	webViewCreateSem <- struct{}{}
	defer func() { <-webViewCreateSem }()

	if s.abandoned.Load() {
		return nil, errWebViewSessionAbandoned
	}

	// 搜索会话窗口固定不开放开发者工具，避免与调试用的主前端窗口混淆
	w := webview.New(false)
	if w == nil {
		logger.SubError("browser", "OpenWebViewSession", "创建 webview 失败")
		return nil, errors.New("创建 webview 失败")
	}
	w.SetTitle(title)
	w.SetSize(width, height, webview.HintNone)
	// 会话窗口（网络搜索、B 站等）统一使用内嵌默认图标
	applyDefaultWindowIcon(w)

	// 结果回传绑定：Eval 注入的脚本通过 __lunarReport 把结果送回 Go（UI 线程回调，只做非阻塞投递）
	if err := w.Bind("__lunarReport", func(args ...any) any {
		if len(args) > 0 {
			if str, ok := args[0].(string); ok {
				s.resultMu.Lock()
				ch := s.resultCh
				s.resultMu.Unlock()
				if ch != nil {
					select {
					case ch <- str:
					default:
					}
				}
			}
		}
		return nil
	}); err != nil {
		w.Destroy()
		return nil, fmt.Errorf("绑定结果回调失败: %w", err)
	}

	if url != "" {
		w.Navigate(url)
	}
	return w, nil
}

// PageState 页面就绪状态快照
type PageState struct {
	ReadyState string `json:"rs"`
	URL        string `json:"url"`
	Title      string `json:"title"`
}

// OpenWebViewSession 创建并注册一个新的 webview 会话（url 为空则停留在 about:blank）。
// 返回的会话已就绪可被驱动；用户关闭窗口后会话自动注销。
func OpenWebViewSession(url string, title string, width int, height int) (*WebViewSession, error) {
	if width <= 0 {
		width = 1280
	}
	if height <= 0 {
		height = 860
	}
	if title == "" {
		title = "琉璃 · 网络搜索"
	}

	s := &WebViewSession{
		ID:       nextSessionID(),
		Title:    title,
		resultCh: make(chan string, 1),
		closedCh: make(chan struct{}),
	}
	created := make(chan error, 1)

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		w, err := createNativeWebView(s, url, title, width, height)
		if err != nil {
			if !errors.Is(err, errWebViewSessionAbandoned) {
				created <- err
			}
			return
		}
		s.wv = w
		s.aliveFlag.Store(1)
		created <- nil
		// 创建方已超时放弃：进入事件循环后自动关闭，避免留下无主窗口
		if s.abandoned.Load() {
			go func() {
				time.Sleep(300 * time.Millisecond)
				w.Dispatch(func() { w.Terminate() })
			}()
		}
		w.Run()

		// Run 返回：窗口已被关闭（用户或 Close）。先落「已结束」标记再销毁，
		// 任何仍在并发的 Close/Navigate/Eval 都会在 lifeMu 上排队，
		// 并在 dead=true 时直接返回，绝不会触碰已释放的原生对象。
		s.lifeMu.Lock()
		s.dead = true
		s.aliveFlag.Store(0)
		w.Destroy()
		s.lifeMu.Unlock()
		closeOnceDo(s)
	}()

	select {
	case err := <-created:
		if err != nil {
			return nil, err
		}
	case <-time.After(webViewCreateTimeout):
		// webview.New 在 WebView2 初始化异常时可能长时间不返回；
		// 放弃会话并让后台 goroutine 在窗口真正就绪后自行关闭，避免卡死整条搜索链。
		s.abandoned.Store(true)
		logger.SubWarn("browser", "OpenWebViewSession", "创建 webview 会话超时（%s），已放弃 id=%s", webViewCreateTimeout, s.ID)
		return nil, fmt.Errorf("创建 webview 会话超时（%s）", webViewCreateTimeout)
	}

	sessionRegistryMu.Lock()
	sessionRegistry[s.ID] = s
	sessionRegistryNew = s.ID
	sessionRegistryMu.Unlock()

	s.unregister = func() {
		sessionRegistryMu.Lock()
		delete(sessionRegistry, s.ID)
		if sessionRegistryNew == s.ID {
			sessionRegistryNew = ""
		}
		sessionRegistryMu.Unlock()
	}

	logger.SubInfo("browser", "OpenWebViewSession", "会话已创建 id=%s url=%s", s.ID, url)
	return s, nil
}

// closeOnceDo Run 返回后的统一清理（去重：Close 触发与用户关窗可能竞争）
func closeOnceDo(s *WebViewSession) {
	s.closeOnce.Do(func() {
		if s.unregister != nil {
			s.unregister()
		}
		// 唤醒可能仍在等待结果的调用方
		s.resultMu.Lock()
		ch := s.resultCh
		s.resultMu.Unlock()
		if ch != nil {
			select {
			case ch <- "":
			default:
			}
		}
		// closedCh 只关闭一次（Close 与 Run 返回都会尝试）
		s.closeRunCh()
		logger.SubInfo("browser", "OpenWebViewSession", "会话已结束 id=%s", s.ID)
	})
}

func (s *WebViewSession) closeRunCh() {
	defer func() { _ = recover() }() // closedCh 可能已被 Close 关闭
	close(s.closedCh)
}

// Close 请求关闭会话窗口（任意 goroutine 可调用；Terminate 经 Dispatch 投递到 UI 线程）
//
// 生命周期锁保证：Run 已经返回并销毁原生对象后，不会再投递任何消息；
// 同一会话重复调用 Close 只投递一次 Terminate。
func (s *WebViewSession) Close() {
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	if s.dead || s.wv == nil || s.closing {
		return
	}
	s.closing = true
	s.wv.Dispatch(func() {
		// 回调只会在该会话的 UI 线程、且 Run 尚未返回时执行
		s.wv.Terminate()
	})
}

// withLive 在生命周期锁内执行一次原生调用；会话已销毁时返回错误。
func (s *WebViewSession) withLive(call func()) error {
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	if s.dead || s.wv == nil {
		return errors.New("会话已关闭")
	}
	call()
	return nil
}

// IsAlive 会话窗口是否仍在运行
func (s *WebViewSession) IsAlive() bool {
	return s.aliveFlag.Load() == 1
}

// ClosedCh 会话结束时关闭的通道（供外部等待）
func (s *WebViewSession) ClosedCh() <-chan struct{} {
	return s.closedCh
}

// Navigate 导航到指定 URL（经 Dispatch 投递到 UI 线程）
func (s *WebViewSession) Navigate(url string) error {
	if !s.IsAlive() {
		return errors.New("会话已关闭")
	}
	s.navigateMu.Lock()
	defer s.navigateMu.Unlock()
	return s.withLive(func() {
		s.wv.Dispatch(func() {
			// 回调只在该会话的 UI 线程执行；Run 已返回时消息不会再被处理
			if s.IsAlive() {
				s.wv.Navigate(url)
			}
		})
	})
}

// EvalJSON 在页面上下文执行脚本并取回结果。
// script 内使用 return 语句返回值，返回值会被 JSON.stringify 后回传（应为对象）。
func (s *WebViewSession) EvalJSON(script string, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if !s.IsAlive() {
		return "", errors.New("会话已关闭")
	}
	s.navigateMu.Lock()
	defer s.navigateMu.Unlock()
	if !s.IsAlive() {
		return "", errors.New("会话已关闭")
	}

	ch := make(chan string, 1)
	s.resultMu.Lock()
	s.resultCh = ch
	s.resultMu.Unlock()

	wrapped := `(function(){var __r;try{__r=JSON.stringify((function(){` + script + `})());}catch(e){__r=JSON.stringify({__eval_error:String((e&&e.message)||e)});}if(__r===undefined){__r="null";}window.__lunarReport(__r);})()`
	if err := s.withLive(func() {
		s.wv.Dispatch(func() {
			// 回调只在该会话的 UI 线程执行；Run 已返回时消息不会再被处理
			if s.IsAlive() {
				s.wv.Eval(wrapped)
			}
		})
	}); err != nil {
		return "", err
	}

	select {
	case r := <-ch:
		if r == "" {
			return "", errors.New("会话已关闭")
		}
		return r, nil
	case <-time.After(timeout):
		return "", fmt.Errorf("Eval 超时（%s）", timeout)
	case <-s.closedCh:
		return "", errors.New("会话已关闭")
	}
}

// WaitReady 等待页面导航提交并就绪（interactive/complete）。
// prevURL 为导航前页面的 URL（用于识别跨页提交；为空则跳过提交检测只等就绪）。
func (s *WebViewSession) WaitReady(prevURL string, timeout time.Duration) (PageState, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error

	// 阶段一：等待导航提交（URL 变化或出现 loading），同 URL 重复导航时 readyState 也会经过 loading
	if prevURL != "" {
		for time.Now().Before(deadline) {
			st, err := s.snapshot()
			if err == nil && (st.URL != prevURL || st.ReadyState == "loading") {
				break
			}
			if err != nil {
				lastErr = err
			}
			time.Sleep(200 * time.Millisecond)
		}
	}

	// 阶段二：等待就绪
	for {
		st, err := s.snapshot()
		if err == nil && (st.ReadyState == "interactive" || st.ReadyState == "complete") {
			return st, nil
		}
		if err != nil {
			lastErr = err
		}
		if !time.Now().Before(deadline) {
			return st, fmt.Errorf("等待页面就绪超时: %v", lastErr)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// Snapshot 读取当前页面状态
func (s *WebViewSession) Snapshot() (PageState, error) {
	return s.snapshot()
}

func (s *WebViewSession) snapshot() (PageState, error) {
	raw, err := s.EvalJSON(`return {rs: document.readyState, url: location.href, title: document.title};`, 3*time.Second)
	if err != nil {
		return PageState{}, err
	}
	var st PageState
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return PageState{}, fmt.Errorf("解析页面状态失败: %w", err)
	}
	return st, nil
}

// GetWebViewSession 按 ID 查找会话
func GetWebViewSession(id string) (*WebViewSession, bool) {
	sessionRegistryMu.Lock()
	defer sessionRegistryMu.Unlock()
	s, ok := sessionRegistry[id]
	return s, ok
}

// LatestWebViewSession 返回最近创建的存活会话
func LatestWebViewSession() (*WebViewSession, bool) {
	sessionRegistryMu.Lock()
	defer sessionRegistryMu.Unlock()
	s, ok := sessionRegistry[sessionRegistryNew]
	if !ok || !s.IsAlive() {
		return nil, false
	}
	return s, true
}

// CloseWebViewSession 按 ID 关闭会话
func CloseWebViewSession(id string) error {
	sessionRegistryMu.Lock()
	s, ok := sessionRegistry[id]
	sessionRegistryMu.Unlock()
	if !ok {
		return errors.New("会话不存在: " + id)
	}
	s.Close()
	return nil
}

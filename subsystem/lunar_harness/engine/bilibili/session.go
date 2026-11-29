package bilibili

// session.go 常驻 B 站浏览器会话。
//
// 与旧的观影链不同：会话一旦打开就一直保留，不再在每次操作结束后关闭；
// 任何需要浏览器的操作都先 EnsureOpen——存活就复用，未打开就打开，
// 需要具体页面时 Navigate 跳转过去。
//
// 页面内的 fetch 会自动携带 HttpOnly 登录 cookie，因此消息中心、评论发布
// 都走页面上下文请求，不依赖 Go 侧读取 cookie。

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/engine/browser"
	"LunarSubsystem/LunarHarness/engine/console/logger"
)

const (
	// biliHome B 站首页
	biliHome = "https://www.bilibili.com/"
	// biliLoginURL 登录页（二维码由页面自己渲染）
	biliLoginURL = "https://passport.bilibili.com/login"
	// sessionWindowTitle 常驻窗口标题
	sessionWindowTitle = "哔哩哔哩"
	// sessionWindowWidth 常驻窗口宽
	sessionWindowWidth = 1280
	// sessionWindowHeight 常驻窗口高
	sessionWindowHeight = 900
	// loginPollInterval 登录检测间隔
	loginPollInterval = 10 * time.Second
	// loginTimeout 等待扫码登录的总时长
	loginTimeout = 60 * time.Second
	// pageReadyTimeout 页面跳转后的就绪等待
	pageReadyTimeout = 25 * time.Second
	// sessionModule 日志模块名
	sessionModule = "BilibiliSession"
)

// Session 常驻浏览器会话（进程内唯一）。
type Session struct {
	mu   sync.Mutex
	sess *browser.WebViewSession
}

var (
	sessionMu   sync.Mutex
	sharedBili  *Session
	loginWarned bool
)

// Default 返回进程级常驻会话。
func Default() *Session {
	sessionMu.Lock()
	defer sessionMu.Unlock()
	if sharedBili == nil {
		sharedBili = &Session{}
	}
	return sharedBili
}

// EnsureOpen 保证会话存活：已存活直接复用，未打开则打开首页。
// 返回的会话可直接用于请求；打开失败时返回错误，由调用方决定跳过本次操作。
func (s *Session) EnsureOpen() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.aliveLocked() {
		return nil
	}
	sess, err := browser.OpenWebViewSession(biliHome, sessionWindowTitle, sessionWindowWidth, sessionWindowHeight)
	if err != nil {
		return fmt.Errorf("打开 B 站页面失败: %w", err)
	}
	s.sess = sess
	// 首页可能很快加载完；给页面一点渲染时间
	time.Sleep(2500 * time.Millisecond)
	logger.Info(sessionModule, "B 站页面已常驻打开")
	return nil
}

// Alive 报告会话是否存活。
func (s *Session) Alive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.aliveLocked()
}

func (s *Session) aliveLocked() bool {
	return s.sess != nil && s.sess.IsAlive()
}

// Close 关闭常驻会话（仅进程退出或用户显式要求时调用）。
func (s *Session) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sess != nil {
		s.sess.Close()
		s.sess = nil
	}
}

// EnsureLogin 保证账号已登录；未登录时进入登录页并等待扫码。
func (s *Session) EnsureLogin() error {
	if state, err := s.loginState(); err == nil && state.LoggedIn {
		return nil
	}
	if err := s.openLoginPage(); err != nil {
		return err
	}
	deadline := time.Now().Add(loginTimeout)
	for time.Now().Before(deadline) {
		time.Sleep(loginPollInterval)
		if !s.Alive() {
			return fmt.Errorf("登录等待期间页面被关闭")
		}
		state, err := s.loginState()
		if err == nil && state.LoggedIn {
			logger.Info(sessionModule, "B 站登录成功")
			_ = s.Navigate(biliHome, pageReadyTimeout)
			return nil
		}
		logger.Info(sessionModule, "等待扫码登录…（剩余 %s）", time.Until(deadline).Truncate(time.Second))
	}
	return fmt.Errorf("60 秒内未完成 B 站登录")
}

// Navigate 跳转到指定地址并等待页面就绪。
func (s *Session) Navigate(target string, timeout time.Duration) error {
	if err := s.EnsureOpen(); err != nil {
		return err
	}
	s.mu.Lock()
	sess := s.sess
	s.mu.Unlock()
	prev := ""
	if st, err := sess.Snapshot(); err == nil {
		prev = st.URL
	}
	if err := sess.Navigate(target); err != nil {
		return err
	}
	if _, err := sess.WaitReady(prev, timeout); err != nil {
		logger.Warn(sessionModule, "页面就绪等待超时（继续）: %v", err)
	}
	return nil
}

// loginState 读取页面登录状态。
func (s *Session) loginState() (pageLoginState, error) {
	raw, err := s.eval(`return (function(){
		var avatar = document.querySelector('.header-avatar-wrap, .bili-avatar, .header-entry-avatar, .avatar');
		var login = null;
		var all = document.querySelectorAll('a,button,div,span');
		for (var i=0;i<all.length;i++) {
			var e = all[i];
			if (!e || e.offsetParent === null) continue;
			var t = (e.textContent || '').trim();
			if (t === '登录' || t === '立即登录') { login = e; break; }
		}
		return {
			loggedIn: !!avatar && !login,
			hasLogin: !!login,
			url: location.href,
			title: document.title,
			cookieLogin: document.cookie.indexOf('DedeUserID=') >= 0
		};
	})();`, 8*time.Second)
	if err != nil {
		return pageLoginState{}, err
	}
	var state pageLoginState
	_ = json.Unmarshal([]byte(raw), &state)
	if !state.LoggedIn && strings.Contains(raw, `"cookieLogin":true`) {
		state.LoggedIn = true
	}
	return state, nil
}

type pageLoginState struct {
	LoggedIn   bool   `json:"loggedIn"`
	HasLogin   bool   `json:"hasLogin"`
	URL        string `json:"url"`
	Title      string `json:"title"`
	CookieAuth bool   `json:"cookieLogin"`
}

// openLoginPage 打开登录页，保证二维码可见。
func (s *Session) openLoginPage() error {
	if err := s.EnsureOpen(); err != nil {
		return err
	}
	if err := s.Navigate(biliLoginURL, pageReadyTimeout); err != nil {
		return fmt.Errorf("打开 B 站登录页失败: %w", err)
	}
	time.Sleep(2 * time.Second)
	return nil
}

// eval 在页面上下文执行脚本并取回结果。
func (s *Session) eval(script string, timeout time.Duration) (string, error) {
	s.mu.Lock()
	sess := s.sess
	alive := s.aliveLocked()
	s.mu.Unlock()
	if !alive || sess == nil {
		return "", fmt.Errorf("浏览器未打开")
	}
	return sess.EvalJSON(script, timeout)
}

// FetchText 让 Session 满足 Fetcher（页面上下文请求，自动带登录 cookie）。
func (s *Session) FetchText(method, target, contentType, body string, timeout time.Duration) (string, error) {
	if err := s.EnsureOpen(); err != nil {
		return "", err
	}
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	key := fmt.Sprintf("__lunarFetch_%d", time.Now().UnixNano())
	methodJSON, _ := json.Marshal(method)
	targetJSON, _ := json.Marshal(target)
	ctypeJSON, _ := json.Marshal(contentType)
	bodyJSON, _ := json.Marshal(body)
	keyJSON, _ := json.Marshal(key)
	script := fmt.Sprintf(`(function(){
		window[%s] = null;
		var headers = {};
		if (%s) headers['Content-Type'] = %s;
		var opt = {method:%s, credentials:'include', headers:headers};
		if (%s) opt.body = %s;
		fetch(%s, opt)
			.then(function(r){ return r.text(); })
			.then(function(t){ window[%s] = t; })
			.catch(function(e){ window[%s] = JSON.stringify({__error:String(e)}); });
		return true;
	})();`, keyJSON, ctypeJSON, ctypeJSON, methodJSON, bodyJSON, bodyJSON, targetJSON, keyJSON, keyJSON)
	if _, err := s.eval(script, 8*time.Second); err != nil {
		return "", err
	}
	return s.pollWindowValue(string(keyJSON), timeout, "页面请求")
}

// FetchForm 让 Session 满足 Fetcher（表单 POST，B 站动态接口只认表单）。
func (s *Session) FetchForm(target string, fields map[string]string, timeout time.Duration) (string, error) {
	if err := s.EnsureOpen(); err != nil {
		return "", err
	}
	if timeout <= 0 {
		timeout = 25 * time.Second
	}
	key := fmt.Sprintf("__lunarForm_%d", time.Now().UnixNano())
	targetJSON, _ := json.Marshal(target)
	fieldsJSON, _ := json.Marshal(fields)
	keyJSON, _ := json.Marshal(key)
	script := fmt.Sprintf(`(function(){
		window[%s] = null;
		var fd = new FormData();
		var fields = %s;
		Object.keys(fields).forEach(function(k){ if (fields[k] !== '') fd.append(k, fields[k]); });
		fetch(%s, {method:'POST', credentials:'include', body:fd})
			.then(function(r){ return r.text(); })
			.then(function(t){ window[%s] = t; })
			.catch(function(e){ window[%s] = JSON.stringify({__error:String(e)}); });
		return true;
	})();`, keyJSON, fieldsJSON, targetJSON, keyJSON, keyJSON)
	if _, err := s.eval(script, 8*time.Second); err != nil {
		return "", err
	}
	return s.pollWindowValue(string(keyJSON), timeout, "页面表单请求")
}

// pollWindowValue 轮询页面里异步请求写回的结果。
func (s *Session) pollWindowValue(keyJSON string, timeout time.Duration, label string) (string, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		time.Sleep(300 * time.Millisecond)
		raw, err := s.eval(fmt.Sprintf(`return window[%s];`, keyJSON), 5*time.Second)
		if err != nil {
			continue
		}
		if strings.TrimSpace(raw) == "" || strings.TrimSpace(raw) == "null" {
			continue
		}
		var text string
		if err := json.Unmarshal([]byte(raw), &text); err != nil {
			return raw, nil
		}
		return text, nil
	}
	return "", fmt.Errorf("%s超时", label)
}

// CSRFToken 读页面 cookie 里的 bili_jct。
func (s *Session) CSRFToken() string {
	raw, err := s.eval(`return document.cookie;`, 4*time.Second)
	if err != nil {
		return ""
	}
	var cookie string
	if err := json.Unmarshal([]byte(raw), &cookie); err != nil {
		cookie = raw
	}
	return CSRFToken(cookie)
}

// warnLoginOnce 只在首次未登录时提示一次，避免每轮刷日志。
func (s *Session) warnLoginOnce(err error) {
	if loginWarned {
		return
	}
	loginWarned = true
	logger.Warn(sessionModule, "B 站账号未登录，跳过本次操作: %v", err)
}

// EnsureLoggedInOrWarn 组合「打开 + 登录」，失败时只提示一次。
func (s *Session) EnsureLoggedInOrWarn() bool {
	if err := s.EnsureOpen(); err != nil {
		logger.Warn(sessionModule, "B 站页面不可用: %v", err)
		return false
	}
	if err := s.EnsureLogin(); err != nil {
		s.warnLoginOnce(err)
		return false
	}
	return true
}

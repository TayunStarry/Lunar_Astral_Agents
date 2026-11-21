package websearch

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

type BrowserRenderer interface {
	Render(url string, query ...string) (text string, title string, err error)
	// RenderPage 简单渲染页面，仅导航+等待+提取HTML，不进行交互或深度渲染
	// 适用于搜索结果页等不需要复杂交互的页面
	// waitFor: 可选 CSS 选择器列表，等待其中任意一个元素出现后再提取 HTML
	RenderPage(url string, waitFor ...string) (htmlContent string, err error)
	Close()
}

type ChromeRenderer struct {
	browserCtx      context.Context
	browserCancel   context.CancelFunc
	allocatorCancel context.CancelFunc
	timeout         time.Duration
	browserPath     string
	debugLog        func(format string, args ...any)
	browserCmd      *exec.Cmd
	tempDir         string
	persistent      bool
}

// ensureWritable 试探目录是否真的可写。MkdirAll 对“已存在但无写权限”的目录不会报错
// （如 Program Files 下由管理员创建过的目录），只有真正落一个文件才能判断。
func ensureWritable(dir string) error {
	f, err := os.CreateTemp(dir, ".write-test-*")
	if err != nil {
		return err
	}
	name := f.Name()
	f.Close()
	return os.Remove(name)
}

// cleanBrowserCache 清掉用户目录里的缓存子目录，保留 Cookies / Login Data 等会话文件。
func cleanBrowserCache(profileDir string) {
	for _, rel := range []string{
		"Cache", "Code Cache", "GPUCache", "ShaderCache", "GrShaderCache",
		"GraphiteDawnCache", "Service Worker/CacheStorage", "Service Worker/ScriptCache",
	} {
		os.RemoveAll(filepath.Join(profileDir, rel))
	}
}

func NewChromeRenderer(timeout time.Duration, debugLog func(format string, args ...any)) *ChromeRenderer {
	return NewChromeRendererWithProfile(timeout, "", debugLog)
}

// NewChromeRendererWithProfile 使用指定的持久化用户目录启动浏览器；目录为空则用临时目录。
func NewChromeRendererWithProfile(timeout time.Duration, profileDir string, debugLog func(format string, args ...any)) *ChromeRenderer {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}

	browserPath := findChromiumBrowser(debugLog)
	if browserPath == "" {
		if debugLog != nil {
			debugLog("[浏览器渲染] 初始化失败：未找到Chromium浏览器（Chrome/Edge/Chromium/Brave/Vivaldi）")
		}
		return nil
	}

	if debugLog != nil {
		debugLog("[浏览器渲染] 正在启动浏览器 path=%s", browserPath)
	}

	persistent := strings.TrimSpace(profileDir) != ""
	tempDir := strings.TrimSpace(profileDir)
	if persistent {
		// 用户目录不可用（创建失败或不可写）时退回临时目录：只丢 Cookie 会话，
		// 总比整个浏览器渲染直接不可用要好。
		if err := os.MkdirAll(tempDir, 0o755); err != nil {
			if debugLog != nil {
				debugLog("[浏览器渲染] 用户目录创建失败，回退到临时目录 dir=%s err=%v", tempDir, err)
			}
			persistent = false
		} else if err := ensureWritable(tempDir); err != nil {
			if debugLog != nil {
				debugLog("[浏览器渲染] 用户目录不可写，回退到临时目录 dir=%s err=%v", tempDir, err)
			}
			persistent = false
		} else {
			cleanBrowserCache(tempDir)
		}
	}
	if !persistent {
		var err error
		tempDir, err = os.MkdirTemp("", "yaraflow-chrome-*")
		if err != nil {
			if debugLog != nil {
				debugLog("[浏览器渲染] 初始化失败：创建临时目录失败 err=%v", err)
			}
			return nil
		}
	}

	if debugLog != nil {
		debugLog("[浏览器渲染] 使用临时目录 tempDir=%s", tempDir)
	}

	args := []string{
		"--headless=new",
		"--remote-debugging-port=0",
		"--user-data-dir=" + tempDir,
		// 即使有漏网下载，也强制保存到可清理的临时目录，避免落在用户真实下载目录
		"--download-default-directory=" + tempDir,
		// 限制磁盘缓存，避免持久化目录越用越大
		"--disk-cache-size=1048576",
		"--media-cache-size=1048576",
		"--disable-gpu",
		"--disable-extensions",
		"--disable-background-networking",
		"--disable-sync",
		"--mute-audio",
		"--hide-scrollbars",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-features=TranslateUI,AutofillServerCommunication",
		"--disable-blink-features=AutomationControlled",
		"--window-size=1920,1080",
		// 必须显式给一个空白初始页：不给 URL 时浏览器会打开 Edge 默认新标签页
		// （ntp.msn.cn 资讯门户），那是个无限滚动信息流，常驻不关会一直加载内容，
		// 单个渲染进程可涨到 6~8GB 内存并持续吃 CPU。
		"about:blank",
	}

	cmd := exec.Command(browserPath, args...)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		if debugLog != nil {
			debugLog("[浏览器渲染] 初始化失败：创建stderr管道失败 err=%v", err)
		}
		os.RemoveAll(tempDir)
		return nil
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		if debugLog != nil {
			debugLog("[浏览器渲染] 初始化失败：创建stdout管道失败 err=%v", err)
		}
		os.RemoveAll(tempDir)
		return nil
	}

	if err := cmd.Start(); err != nil {
		if debugLog != nil {
			debugLog("[浏览器渲染] 初始化失败：启动浏览器进程失败 err=%v", err)
		}
		os.RemoveAll(tempDir)
		return nil
	}

	wsChan := make(chan string, 1)
	var stderrLines []string

	go func() {
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			line := scanner.Text()
			stderrLines = append(stderrLines, line)
			if debugLog != nil {
				debugLog("[浏览器渲染] 浏览器stderr: %s", line)
			}
			if matches := regexp.MustCompile(`ws://[^\s]+`).FindString(line); matches != "" {
				wsChan <- matches
				return
			}
		}
		if err := scanner.Err(); err != nil && debugLog != nil {
			debugLog("[浏览器渲染] stderr扫描错误: %v", err)
		}
	}()

	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			line := scanner.Text()
			if debugLog != nil {
				debugLog("[浏览器渲染] 浏览器stdout: %s", line)
			}
			if matches := regexp.MustCompile(`ws://[^\s]+`).FindString(line); matches != "" {
				wsChan <- matches
				return
			}
		}
		if err := scanner.Err(); err != nil && debugLog != nil {
			debugLog("[浏览器渲染] stdout扫描错误: %v", err)
		}
	}()

	go func() {
		activePortPath := filepath.Join(tempDir, "DevToolsActivePort")
		for i := 0; i < 30; i++ {
			time.Sleep(300 * time.Millisecond)
			data, err := os.ReadFile(activePortPath)
			if err != nil {
				continue
			}
			content := strings.TrimSpace(string(data))
			if content == "" {
				continue
			}
			lines := strings.Split(content, "\n")
			if len(lines) >= 2 {
				port := strings.TrimSpace(lines[0])
				wsPath := strings.TrimSpace(lines[1])
				wsURL := fmt.Sprintf("ws://127.0.0.1:%s%s", port, wsPath)
				if debugLog != nil {
					debugLog("[浏览器渲染] 从DevToolsActivePort获取WebSocket URL: %s", wsURL)
				}
				wsChan <- wsURL
				return
			}
		}
	}()

	var wsURL string
	select {
	case wsURL = <-wsChan:
	case <-time.After(15 * time.Second):
		if debugLog != nil {
			debugLog("[浏览器渲染] 初始化失败：等待WebSocket URL超时")
			if len(stderrLines) > 0 {
				debugLog("[浏览器渲染] 浏览器stderr输出:")
				for _, line := range stderrLines {
					debugLog("[浏览器渲染]   %s", line)
				}
			}
		}
		cmd.Process.Kill()
		killProcessTree(cmd.Process.Pid)
		os.RemoveAll(tempDir)
		return nil
	}

	if debugLog != nil {
		debugLog("[浏览器渲染] 获取到WebSocket URL: %s", wsURL)
	}

	time.Sleep(1 * time.Second)

	ctx := context.Background()
	allocatorCtx, allocatorCancel := chromedp.NewRemoteAllocator(ctx, wsURL)

	go func() {
		cmd.Wait()
	}()

	browserCtx, browserCancel := chromedp.NewContext(allocatorCtx)

	if debugLog != nil {
		debugLog("[浏览器渲染] 初始化成功 浏览器=%s", browserPath)
	}

	return &ChromeRenderer{
		browserCtx:      browserCtx,
		browserCancel:   browserCancel,
		allocatorCancel: allocatorCancel,
		timeout:         timeout,
		browserPath:     browserPath,
		browserCmd:      cmd,
		tempDir:         tempDir,
		persistent:      persistent,
	}
}

func (c *ChromeRenderer) BrowserPath() string { return c.browserPath }

func (c *ChromeRenderer) SetDebugLog(fn func(format string, args ...any)) {
	c.debugLog = fn
}

// RenderPage 简单渲染页面：导航→等待body→等待指定元素（可选）→提取HTML，不做交互或深度渲染
// 适用于搜索结果页等不需要复杂交互的页面
// waitFor: 可选 CSS 选择器，等待该元素出现后再提取 HTML（如 "li.b_algo"）
func (c *ChromeRenderer) RenderPage(url string, waitFor ...string) (string, error) {
	// RenderPage 超时：页面加载（最多30s）+ 智能等待搜索结果（最多4s）+ 缓冲
	// 如果全局 timeout 大于 40s 则使用全局值，否则用 40s
	renderTimeout := c.timeout
	if renderTimeout < 40*time.Second {
		renderTimeout = 40 * time.Second
	}
	ctx, cancel := context.WithTimeout(c.browserCtx, renderTimeout)
	defer cancel()

	pageCtx, pageCancel := chromedp.NewContext(ctx)
	defer pageCancel()

	if c.debugLog != nil {
		c.debugLog("[浏览器渲染] 新标签页已创建 URL=%s", url)
	}

	pageLoadCtx, pageLoadCancel := context.WithTimeout(pageCtx, 15*time.Second)
	defer pageLoadCancel()

	// 构建导航动作
	navActions := []chromedp.Action{
		// 禁止下载行为（CDP 层拦截所有下载请求，防止误点下载链接）
		chromedp.ActionFunc(func(ctx context.Context) error {
			return browser.SetDownloadBehavior(browser.SetDownloadBehaviorBehaviorDeny).Do(ctx)
		}),
		// 注入反检测脚本：在页面加载前注册，每新建文档都会自动执行，比 Navigation 后注入更可靠
		chromedp.ActionFunc(func(ctx context.Context) error {
			_, err := page.AddScriptToEvaluateOnNewDocument(`
				Object.defineProperty(navigator, 'webdriver', {get: () => undefined});
				Object.defineProperty(navigator, 'plugins', {get: () => [1,2,3,4,5]});
				Object.defineProperty(navigator, 'languages', {get: () => ['zh-CN', 'zh']});
				Object.defineProperty(navigator, 'platform', {get: () => 'Win32'});
				Object.defineProperty(navigator, 'hardwareConcurrency', {get: () => 8});
				Object.defineProperty(navigator, 'deviceMemory', {get: () => 8});
				window.chrome = {runtime: {}};
				const origQuery = navigator.permissions.query.bind(navigator.permissions);
				navigator.permissions.query = (p) => p && p.name === 'notifications'
					? Promise.resolve({state: 'denied'}) : origQuery(p);
			`).Do(ctx)
			return err
		}),
		// 像真人一样稍等再打开页面，避免固定节奏的机器行为
		chromedp.ActionFunc(func(ctx context.Context) error {
			time.Sleep(time.Duration(250+rand.Intn(500)) * time.Millisecond)
			return nil
		}),
		chromedp.Navigate(url),
		chromedp.WaitReady("body"),
		// 打开后轻微滚动，制造浏览行为
		chromedp.ActionFunc(func(ctx context.Context) error {
			_ = chromedp.Evaluate(`window.scrollTo(0, Math.floor(document.body.scrollHeight*0.2))`, nil).Do(ctx)
			time.Sleep(time.Duration(200+rand.Intn(300)) * time.Millisecond)
			return nil
		}),
	}

	// 如果有等待选择器，添加等待动作
	waitSelector := ""
	for _, s := range waitFor {
		if s != "" {
			waitSelector = s
			break
		}
	}
	if waitSelector != "" {
		navActions = append(navActions, chromedp.WaitReady(waitSelector))
		_ = waitSelector
	}

	err := chromedp.Run(pageLoadCtx, navActions...)
	if err != nil {
		if c.debugLog != nil {
			c.debugLog("[浏览器渲染] 页面加载失败 url=%s err=%v", url, err)
		}
		return "", err
	}

	// 智能等待搜索结果渲染完成：Bing 等结果容器出现即走，其它站点短等 1s。
	if strings.Contains(strings.ToLower(url), "bing.com") {
		waitCtx, waitCancel := context.WithTimeout(pageCtx, 4*time.Second)
		_ = chromedp.Run(waitCtx, chromedp.WaitVisible("#b_results", chromedp.ByID))
		waitCancel()
	} else {
		time.Sleep(1 * time.Second)
	}

	var htmlContent string
	err = chromedp.Run(pageCtx,
		chromedp.Evaluate(`document.documentElement.outerHTML`, &htmlContent),
	)
	if err != nil {
		if c.debugLog != nil {
			c.debugLog("[浏览器渲染] 获取内容失败 url=%s err=%v", url, err)
		}
		return "", err
	}

	if c.debugLog != nil {
		htmlLen := len([]rune(htmlContent))
		c.debugLog("[浏览器渲染] 页面渲染完成 url=%s html_len=%d", url, htmlLen)
	}

	return htmlContent, nil
}

func (c *ChromeRenderer) Render(url string, query ...string) (string, string, error) {
	// Render 超时：页面加载（最多30s）+ 1.5s等待 + 交互（5s）
	// 如果全局 timeout 大于 40s 则使用全局值，否则用 40s
	renderTimeout := c.timeout
	if renderTimeout < 40*time.Second {
		renderTimeout = 40 * time.Second
	}
	ctx, cancel := context.WithTimeout(c.browserCtx, renderTimeout)
	defer cancel()

	pageCtx, pageCancel := chromedp.NewContext(ctx)
	defer pageCancel()

	queryKeywords := ""
	if len(query) > 0 && query[0] != "" {
		queryKeywords = query[0]
	}

	if c.debugLog != nil {
		if queryKeywords != "" {
			c.debugLog("[浏览器渲染] 新标签页已创建 URL=%s query=%s", url, queryKeywords)
		} else {
			c.debugLog("[浏览器渲染] 新标签页已创建 URL=%s", url)
		}
	}

	var text string
	var links []string
	var err error
	var htmlContent string

	pageLoadCtx, pageLoadCancel := context.WithTimeout(pageCtx, 15*time.Second)
	defer pageLoadCancel()

	// 优先级A：拦截本页自身的 SPA/接口数据（XHR/network 返回的 JSON），
	// 供 SPA 空壳时优先解析作正文，而不是去深爬随机子页。需在导航前开启监听。
	apiCapture := &apiDataCollector{}
	apiCancel := c.capturePageAPI(pageCtx, apiCapture)
	defer apiCancel()

	err = chromedp.Run(pageLoadCtx,
		// 开启网络事件监听（供 capturePageAPI 收集接口 JSON）
		network.Enable(),
		// 禁止下载行为（CDP 层拦截所有下载请求，防止误点下载链接）
		chromedp.ActionFunc(func(ctx context.Context) error {
			return browser.SetDownloadBehavior(browser.SetDownloadBehaviorBehaviorDeny).Do(ctx)
		}),
		// 注入反检测脚本（在页面加载前执行）
		chromedp.ActionFunc(func(ctx context.Context) error {
			_, err := page.AddScriptToEvaluateOnNewDocument(`
				Object.defineProperty(navigator, 'webdriver', {get: () => undefined});
				Object.defineProperty(navigator, 'plugins', {get: () => [1,2,3,4,5]});
				Object.defineProperty(navigator, 'languages', {get: () => ['zh-CN', 'zh']});
				window.chrome = {runtime: {}};
			`).Do(ctx)
			return err
		}),
		chromedp.Navigate(url),
		chromedp.WaitReady("body"),
	)
	if err != nil {
		if c.debugLog != nil {
			c.debugLog("[浏览器渲染] 页面加载失败 url=%s err=%v", url, err)
		}
		return "", "", err
	}

	err = chromedp.Run(pageCtx,
		waitContentStable(2*time.Second),
		chromedp.Text("body", &text),
		chromedp.Evaluate(`document.documentElement.outerHTML`, &htmlContent),
	)
	if err != nil {
		if c.debugLog != nil {
			c.debugLog("[浏览器渲染] 获取内容失败 url=%s err=%v", url, err)
		}
		return "", "", err
	}

	// 优先级A：SPA/空壳页面自身 DOM 取不到正文时，优先拦截本页自己的渲染数据
	// （内嵌 __NEXT_DATA__/__NUXT__/__APOLLO_STATE__ 等 JSON + XHR/network 接口 JSON），
	// 直接解析其中的文本作为正文，而不是去深爬随机子页。取出的数据必须过 textMatchesQuery 相关门。
	if isSPAShell(text) {
		spaText := c.extractEmbeddedAPIText(pageCtx)
		if netText := flattenJSONConcat(apiCapture.list()); netText != "" {
			if spaText != "" {
				spaText = spaText + "\n" + netText
			} else {
				spaText = netText
			}
		}
		spaText = strings.TrimSpace(spaText)
		if spaText != "" && len([]rune(spaText)) > len([]rune(text)) {
			// 相关门：本页数据需命中查询关键词（无关键词时视为相关）
			if queryKeywords == "" || textMatchesQuery(spaText, queryKeywords) {
				text = spaText
				// title 与 body 取自同一份 DOM：SPA 数据序列化自该 DOM，取 document.title 并写回渲染 HTML
				var pageTitle string
				if err := chromedp.Run(pageCtx, chromedp.Evaluate(`document.title`, &pageTitle)); err == nil && pageTitle != "" {
					htmlContent = spliceTitle(htmlContent, pageTitle)
				}
				if c.debugLog != nil {
					c.debugLog("[浏览器渲染] 采用页面自身API数据作为正文 url=%s text_len=%d", url, len([]rune(text)))
				}
			} else if c.debugLog != nil {
				c.debugLog("[浏览器渲染] 页面自身API数据与查询不相关，不采用 url=%s data_len=%d", url, len([]rune(spaText)))
			}
		}
	}

	// 登录/遮罩层处理：正文极少且页面带登录遮罩/弹窗（如 CSDN 展开、登录墙、营销浮层）时，
	// 移除遮罩节点让底下正文暴露，再重新取正文。遮罩覆盖的正文常被误判为空壳，跳过 render 会丢内容。
	if len([]rune(text)) < 200 {
		c.dismissOverlays(pageCtx)
		var bodyAfter string
		if err := chromedp.Run(pageCtx, chromedp.Text("body", &bodyAfter)); err == nil && len([]rune(bodyAfter)) > len([]rune(text)) {
			text = bodyAfter
			if c.debugLog != nil {
				c.debugLog("[浏览器渲染] 移除登录/遮罩层后正文暴露 text_len=%d", len([]rune(text)))
			}
		}
	}

	// 检测 Canvas 游戏页面：文本极少时检查是否存在 Canvas 元素
	// Canvas 渲染的内容无法通过 chromedp.Text 提取，需回退到页面标题
	if len([]rune(text)) < 200 {
		var hasCanvas bool
		_ = chromedp.Run(pageCtx, chromedp.Evaluate(`document.querySelectorAll('canvas').length > 0`, &hasCanvas))
		if hasCanvas {
			var pageTitle string
			_ = chromedp.Run(pageCtx, chromedp.Evaluate(`document.title`, &pageTitle))
			if pageTitle != "" {
				text = fmt.Sprintf("页面标题：%s（Canvas游戏/交互页面，内容通过Canvas渲染无法提取文本，页面URL：%s）", pageTitle, url)
				if c.debugLog != nil {
					c.debugLog("[浏览器渲染] Canvas页面检测 url=%s title=%q", url, pageTitle)
				}
			}
		}
	}

	// 预加载交互：尝试点击页面中与查询关键词相关的元素
	// 交互后若正文变化，需重新抓取同一份 DOM，确保返回的 title 与 body 同源（避免元数据错位）
	var interactChanged bool
	text, interactChanged = c.interactPage(pageCtx, queryKeywords, text)
	if interactChanged {
		_ = chromedp.Run(pageCtx, chromedp.Evaluate(`document.documentElement.outerHTML`, &htmlContent))
	}

	err = chromedp.Run(pageCtx,
		chromedp.Evaluate(`
			var allLinks = [];
			var seen = new Set();
			
			document.querySelectorAll('[href]').forEach(el => {
				var href = el.getAttribute('href');
				if (!href) return;
				if (href.startsWith('javascript:') || href.startsWith('#')) return;
				if (href.startsWith('//')) href = 'https:' + href;
				if (!href.startsWith('http')) {
					if (href.startsWith('/')) {
						href = window.location.origin + href;
					} else {
						var base = window.location.href.replace(/\/[^/]*$/, '/');
						href = base + href;
					}
				}
				try {
					var urlObj = new URL(href);
					if (urlObj.hostname === window.location.hostname && !seen.has(href)) {
						seen.add(href);
						allLinks.push(href);
					}
				} catch(e) {}
			});
			
			if (allLinks.length === 0) {
				var regex = /https?:\/\/[^\\s\"'<>]+/g;
				var matches = document.documentElement.innerHTML.match(regex);
				if (matches) {
					matches.forEach(m => {
						try {
							var urlObj = new URL(m);
							if (urlObj.hostname === window.location.hostname && !seen.has(m)) {
								seen.add(m);
								allLinks.push(m);
							}
						} catch(e) {}
					});
				}
			}
			
			if (allLinks.length === 0) {
				var scripts = document.querySelectorAll('script');
				scripts.forEach(script => {
					if (script.textContent) {
						var regex = /https?:\/\/[^\\s\"'<>]+/g;
						var matches = script.textContent.match(regex);
						if (matches) {
							matches.forEach(m => {
								try {
									var urlObj = new URL(m);
									if (urlObj.hostname === window.location.hostname && !seen.has(m)) {
										seen.add(m);
										allLinks.push(m);
									}
								} catch(e) {}
							});
						}
					}
				});
			}
			
			if (allLinks.length === 0 && window.__NEXT_DATA__) {
				try {
					var data = JSON.stringify(window.__NEXT_DATA__);
					var regex = /https?:\/\/[^\\s\"'<>]+/g;
					var matches = data.match(regex);
					if (matches) {
						matches.forEach(m => {
							try {
								var urlObj = new URL(m);
								if (urlObj.hostname === window.location.hostname && !seen.has(m)) {
									seen.add(m);
									allLinks.push(m);
								}
							} catch(e) {}
						});
					}
				} catch(e) {}
			}
			
			allLinks;
		`, &links),
	)
	if err != nil {
		if c.debugLog != nil {
			c.debugLog("[浏览器渲染] 提取链接失败 url=%s err=%v", url, err)
		}
	}

	if err != nil {
		if c.debugLog != nil {
			c.debugLog("[浏览器渲染] 渲染失败 url=%s err=%v", url, err)
		}
		return "", "", err
	}

	if c.debugLog != nil {
		c.debugLog("[浏览器渲染] 主页渲染完成 url=%s text_len=%d links_count=%d", url, len([]rune(text)), len(links))
	}

	// 按时效排序：新闻/资讯类链接按数字ID降序排列，最新在前
	links = sortLinksByRecency(links)
	if c.debugLog != nil && len(links) > 0 {
		// 过滤掉静态资源和低价值页面后再显示 top3，避免日志被 CSS/图片/隐私页等误导
		var contentLinks []string
		for _, l := range links {
			if !isStaticResource(l) && !isLowValuePage(l) {
				contentLinks = append(contentLinks, l)
			}
		}
		displayLinks := links
		if len(contentLinks) > 0 {
			displayLinks = contentLinks
		}
		c.debugLog("[浏览器渲染] 链接时效排序后 top3=%v", displayLinks[:min(3, len(displayLinks))])
	}

	textLen := len([]rune(text))
	// 预先计算关键词命中状态，供后续多处使用
	containsQueryKeywords := false
	if queryKeywords != "" {
		textLower := strings.ToLower(text)
		for _, kw := range strings.Split(queryKeywords, ",") {
			if strings.Contains(textLower, strings.ToLower(kw)) {
				containsQueryKeywords = true
				break
			}
		}
	}

	if textLen >= 800 {
		// 如果内容足够丰富且包含查询关键词，直接返回
		if containsQueryKeywords {
			if c.debugLog != nil {
				c.debugLog("[浏览器渲染] 页面内容已足够丰富且包含关键词")
			}
			return text, htmlContent, nil
		}
		// 内容丰富但不含关键词：只做一次页面交互尝试触发内容展开，不爬子页
		if c.debugLog != nil {
			c.debugLog("[浏览器渲染] 页面内容足够但不含查询关键词，做一次交互尝试")
		}
	}

	// links为0但不含关键词时，再次尝试交互（可能预加载时没点到有效元素）
	richButNoKeyword := !containsQueryKeywords && queryKeywords != ""
	if len(links) == 0 && richButNoKeyword {
		if c.debugLog != nil {
			c.debugLog("[浏览器渲染] 无链接但不含关键词，再次尝试交互查找")
		}
		text, interactChanged = c.interactPage(pageCtx, queryKeywords, text)
		if interactChanged {
			_ = chromedp.Run(pageCtx, chromedp.Evaluate(`document.documentElement.outerHTML`, &htmlContent))
		}
	}

	// 注：此处不再做"深度渲染子页面"（抓取页面内导航/列表子链接）。
	// 单页正文提取只需"渲染当前页取正文"，
	// 深挖子页属于整站爬取范畴，既不提升单页质量，又显著拖慢响应（多标签页并行渲染）。
	// 若正文仍薄，做一次页面交互尝试触发 SPA 内容展开，然后返回当前正文。

	return text, htmlContent, nil
}

// dismissOverlays 尝试关闭/移除登录、遮罩、弹窗等遮挡层，让被遮挡的正文暴露。
// 优先点击弹窗关闭按钮（文本/class 匹配），再兜底移除遮罩节点。
// 成功后由调用方重新读取 body 文本判断是否拿到更多内容。
func (c *ChromeRenderer) dismissOverlays(pageCtx context.Context) {
	if pageCtx == nil {
		return
	}
	ctx, cancel := context.WithTimeout(pageCtx, 3*time.Second)
	defer cancel()

	var result string
	// 选择覆盖全文的登录墙/遮罩/弹窗进行关闭或移除
	js := `(function(){
		var removed = 0, clicked = 0;
		var fnCandidates = [
			"去登录","立即登录","登录","打开App","打开APP","打开客户端","手机端继续","下载App",
			"了解更多","免费开通","开通会员","升级会员","解锁全部","阅读全文","展开全文",
			"继续阅读","阅读更多","查看更多","我知道了","知道啦","同意","同意并继续","同意并阅读",
			"接受","确认","确定","关闭","关","跳过","忽略","暂不","取消","✕","×","X","不再提示"
		];
		// 1) 尽力点击弹窗关闭/接受按钮
		var btns = document.querySelectorAll("button, a, [role='button'], .close, .btn-close, [class*='close'], [class*='Close'], .icon-close");
		for (var b of btns) {
			if (clicked >= 3) break;
			var t = (b.getAttribute('aria-label') || '') + ' ' + (b.textContent || '') + ' ' + (b.getAttribute('class') || '');
			var low = t.toLowerCase();
			var hit = false;
			for (var k of fnCandidates) { if (low.indexOf(k.toLowerCase()) >= 0) { hit = true; break; } }
			if (hit) {
				try { b.click(); clicked++; } catch(e){}
			}
		}
		// 2) 兜底：移除明显的遮罩/弹窗容器（选两种典型覆盖层）
		var overlays = document.querySelectorAll(
			'.login-mask, .loginModal, .login-modal, .login-wrap, [class*="login-mask"], [class*="LoginMask"], ' +
			'[class*="modal-mask"], [class*="ModalMask"], [class*="overlay"], [class*="mask"]'
		);
		for (var ov of overlays) {
			if (removed >= 2) break;
			try { if (ov.parentNode) ov.parentNode.removeChild(ov); removed++; } catch(e){}
		}
		return "clicked:" + clicked + ",removed:" + removed;
	})()`

	if err := chromedp.Run(ctx, chromedp.Evaluate(js, &result)); err == nil && c.debugLog != nil {
		if result != "clicked:0,removed:0" {
			c.debugLog("[浏览器渲染] 移除登录/遮罩层 %s", result)
		}
	}
}

// interactPage 点击页面中与查询关键词相关的元素，触发SPA导航或内容展开
func (c *ChromeRenderer) interactPage(pageCtx context.Context, queryKeywords string, text string) (string, bool) {
	kwJS := "''"
	if queryKeywords != "" {
		kwJS = fmt.Sprintf("%q", queryKeywords)
	}

	interactJS := fmt.Sprintf(`(function() {
		var kw = %s;
		var keywords = kw.split(",").filter(Boolean);
		var allElements = document.querySelectorAll("a, button, [role='link'], div[onclick], span[onclick]");

		// 下载触发判断：文本或链接指向下载内容（安装包/下载站/下载动作）
		function isDownload(el) {
			var t = ((el.textContent || "") + " " + (el.getAttribute('title') || "")).toLowerCase();
			var h = (el.getAttribute('href') || "").toLowerCase();
			if (/(下载|立即下载|免费下载|下载地址|下载安装|download|\.exe|\.zip|\.apk|\.msi|\.dmg|\.rar|\.7z|\.torrent|\.scr|\.bat)/.test(t)) return true;
			if (/(download|down\.|\.exe|\.zip|\.apk|\.msi|\.dmg|\.rar|\.7z|\.torrent|\.scr|\.bat|dl[=?/]|get[=?/])/.test(h)) return true;
			return false;
		}
		// 外链判断：<a> 指向其他域名
		function isExternal(el) {
			if (el.tagName === 'A' && el.href) {
				try { return new URL(el.href).hostname !== window.location.hostname; } catch(e) { return true; }
			}
			return false;
		}

		// 1. 优先点击文本包含查询关键词的元素（跳过下载触发元素和外链）
		for (var el of allElements) {
			var elText = (el.textContent || "").trim();
			if (elText.length > 50) continue;
			if (isDownload(el) || isExternal(el)) continue;
			for (var k of keywords) {
				if (k && elText.toLowerCase().includes(k.toLowerCase())) {
					try { el.click(); return "kw:" + elText; } catch(e) {}
				}
			}
		}

		// 2. 点击内容展开/切换元素（仅限不会跳转页面的控件）
		// 注意：不点击 button/[class*="btn"]（可能触发下载/广告），
		//       不点击 a[class*="nav"]（导航链接会跳转页面），
		//       不点击 isDownload 判定的下载触发元素
		var selectors = [
			'[class*="notice"]','[class*="Notice"]','[class*="公告"]',
			'[class*="more"]','[class*="More"]','[class*="expand"]','[class*="展开"]',
			'[class*="tab"]','[class*="Tab"]','[role="tab"]',
		];
		var seen = new Set();
		var clickCount = 0;
		var maxClicks = 8;
		for (var sel of selectors) {
			if (clickCount >= maxClicks) break;
			var els = document.querySelectorAll(sel);
			for (var el of els) {
				if (clickCount >= maxClicks) break;
				// 跳过 <a> 标签中指向外部域名的链接
				if (el.tagName === 'A' && el.href) {
					try {
						if (new URL(el.href).hostname !== window.location.hostname) continue;
					} catch(e) { continue; }
				}
				if (isDownload(el)) continue;
				var key = el.textContent || "";
				if (seen.has(key)) continue;
				seen.add(key);
				try { el.click(); clickCount++; } catch(e) {}
			}
		}
		return "generic";
	})()`, kwJS)

	var clickResult string
	interactCtx, interactCancel := context.WithTimeout(pageCtx, 5*time.Second)
	defer interactCancel()

	if err := chromedp.Run(interactCtx, chromedp.Evaluate(interactJS, &clickResult)); err != nil {
		if c.debugLog != nil {
			c.debugLog("[浏览器渲染] 页面交互执行失败: %v", err)
		}
		return text, false
	}

	// 等待交互后的新内容
	var newText string
	if err := chromedp.Run(interactCtx,
		waitContentStable(2*time.Second),
		chromedp.Text("body", &newText),
	); err != nil {
		return text, false
	}

	if len([]rune(newText)) > len([]rune(text)) {
		if c.debugLog != nil {
			c.debugLog("[浏览器渲染] 页面交互后内容增加 text_len=%d click=%s", len([]rune(newText)), clickResult)
		}
		return newText, true
	}
	// SPA 导航会替换页面内容（而非追加），需检测内容是否真正变化
	if len(newText) > 0 && newText != text {
		if c.debugLog != nil {
			c.debugLog("[浏览器渲染] 页面交互后内容变化 text_len=%d original_len=%d click=%s",
				len([]rune(newText)), len([]rune(text)), clickResult)
		}
		return newText, true
	}
	return text, false
}

// waitContentStable 轮询正文长度直至稳定（正文增长检测），替代固定 Sleep。
// 主流 SPA 渲染实践：等「正文不再增长」而非睡固定时长，既不会过早截断，
// 也不会在慢站点上白等。每 150ms 采样一次，连续 3 次（≈450ms）长度不变即视为渲染完成。
func waitContentStable(timeout time.Duration) chromedp.Action {
	return chromedp.ActionFunc(func(ctx context.Context) error {
		deadline := time.Now().Add(timeout)
		var lastLen, stableCount int
		for {
			if time.Now().After(deadline) {
				return nil
			}
			var curLen int
			if err := chromedp.Evaluate(`(document.body&&document.body.innerText||"").length`, &curLen).Do(ctx); err != nil {
				return err
			}
			if curLen == lastLen {
				stableCount++
			} else {
				stableCount = 0
				lastLen = curLen
			}
			if stableCount >= 3 {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(150 * time.Millisecond):
			}
		}
	})
}

// apiDataCollector 收集页面自身 XHR/network 返回的 JSON 接口体，
// 供「优先级A」SPA 空壳时解析为本页正文。
type apiDataCollector struct {
	mu    sync.Mutex
	items []string
}

func (c *apiDataCollector) add(raw string) {
	if raw == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items = append(c.items, raw)
}

func (c *apiDataCollector) list() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.items) == 0 {
		return nil
	}
	return append([]string(nil), c.items...)
}

// capturePageAPI 在页面加载期间监听网络响应，收集 JSON 结构化接口数据。
// 需在导航前调用（依赖 Render 中的 network.Enable 已开启事件）；
// 返回的取消函数应在渲染结束前 defer 调用。收集为尽力而为，失败不影响主流程。
func (c *ChromeRenderer) capturePageAPI(ctx context.Context, col *apiDataCollector) context.CancelFunc {
	lctx, lcancel := context.WithCancel(ctx)
	chromedp.ListenTarget(lctx, func(ev any) {
		resp, ok := ev.(*network.EventResponseReceived)
		if !ok || resp.Response == nil {
			return
		}
		if resp.Response.Status >= 400 {
			return
		}
		mime := strings.ToLower(resp.Response.MimeType)
		if !strings.Contains(mime, "json") && !strings.Contains(mime, "javascript") {
			return
		}
		rid := resp.RequestID
		go func() {
			body, err := network.GetResponseBody(rid).Do(ctx)
			if err != nil || len(body) == 0 {
				return
			}
			if s := isJSONBody(body); len(s) > 0 {
				col.add(string(s))
			}
		}()
	})
	return lcancel
}

// isJSONBody 判定 body 是否为可解析的 JSON 对象/数组，是则返回去除 BOM/空白后的原样字节。
func isJSONBody(b []byte) []byte {
	s := bytes.TrimPrefix(bytes.TrimSpace(b), []byte{0xef, 0xbb, 0xbf}) // 去 UTF-8 BOM
	if len(s) == 0 {
		return nil
	}
	if s[0] != '{' && s[0] != '[' {
		return nil
	}
	var probe any
	if err := json.Unmarshal(s, &probe); err != nil {
		return nil
	}
	return s
}

// extractEmbeddedAPIText 从当前 DOM 中提取内嵌的 SPA 状态 JSON
// （__NEXT_DATA__ / __NUXT__ / __APOLLO_STATE__ 等全局与 script#id 数据），
// 压平字符串值为文本返回。
func (c *ChromeRenderer) extractEmbeddedAPIText(ctx context.Context) string {
	var raw []string
	if err := chromedp.Evaluate(embeddedStateDataJS, &raw).Do(ctx); err != nil {
		return ""
	}
	seen := make(map[string]bool)
	var parts []string
	for _, r := range raw {
		if r == "" {
			continue
		}
		p := strings.TrimSpace(flattenJSONText([]byte(r)))
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		parts = append(parts, p)
	}
	return strings.Join(parts, "\n")
}

// embeddedStateDataJS 收集嵌入在页面里的 SPA 状态 JSON 字符串（按引号数组返回）。
const embeddedStateDataJS = `(function() {
	var out = [];
	function push(v) {
		if (v === undefined || v === null) return;
		var s;
		try { s = typeof v === 'string' ? v : JSON.stringify(v); } catch(e) { return; }
		if (s && s.length > 4) out.push(s);
	}
	var globals = ['__NEXT_DATA__','__NUXT__','__APOLLO_STATE__','__PRELOADED_STATE__',
		'__INITIAL_STATE__','__INITIAL_DATA__','__DATA__','__STATIC_DATA__',
		'__REMIX_CONTEXT__','__GATSBY_GLOBAL_STORE__'];
	for (var i = 0; i < globals.length; i++) {
		try { push(window[globals[i]]); } catch(e) {}
	}
	var scripts = document.querySelectorAll('script');
	for (var j = 0; j < scripts.length; j++) {
		var meta = (scripts[j].id || '') + ' ' + (scripts[j].getAttribute('type') || '') + ' ' + (scripts[j].getAttribute('class') || '');
		if (/(next|nuxt|apollo|preload|initial|bootstrap|state|payload|__data|hydration)/i.test(meta)) {
			var t = (scripts[j].textContent || '').trim();
			if (t && t.length > 4 && t.charAt(0) !== '<') push(t);
		}
	}
	return out;
})()`

// flattenJSONText 递归遍历 JSON 的所有字符串值并拼成文本（忽略 key、纯数字与嵌套结构）。
func flattenJSONText(data []byte) string {
	var root any
	if err := json.Unmarshal(data, &root); err != nil {
		return ""
	}
	var collect []string
	var walk func(v any)
	walk = func(v any) {
		switch val := v.(type) {
		case string:
			if s := strings.TrimSpace(val); s != "" {
				collect = append(collect, s)
			}
		case []any:
			for _, it := range val {
				walk(it)
			}
		case map[string]any:
			for _, it := range val {
				walk(it)
			}
		}
	}
	walk(root)
	return strings.Join(collect, "\n")
}

// flattenJSONConcat 将多个 JSON 内嵌字面量的文本压平结果顺序拼接（去重）。
func flattenJSONConcat(items []string) string {
	var parts []string
	seen := make(map[string]bool)
	for _, item := range items {
		p := strings.TrimSpace(flattenJSONText([]byte(item)))
		if p != "" && !seen[p] {
			seen[p] = true
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, "\n")
}

// spliceTitle 把 title 写入渲染 HTML 的 <title>（无则插入 <head>），
// 保证返回 HTML 携带的元数据与正文本体同源。
func spliceTitle(html, title string) string {
	if html == "" || strings.TrimSpace(title) == "" {
		return html
	}
	title = strings.TrimSpace(title)
	low := strings.ToLower(html)
	tStart := strings.Index(low, "<title")
	tClose := strings.Index(low, "</title>")
	if tStart >= 0 && tClose >= tStart {
		if gt := strings.IndexByte(html[tStart:], '>'); gt >= 0 {
			pos := tStart + gt + 1
			return html[:pos] + title + html[tClose:]
		}
	}
	if headStart := strings.Index(low, "<head"); headStart >= 0 {
		if gt := strings.IndexByte(html[headStart:], '>'); gt >= 0 {
			pos := headStart + gt + 1
			return html[:pos] + "<title>" + title + "</title>" + html[pos:]
		}
	}
	return html
}

func (c *ChromeRenderer) Close() {
	c.browserCancel()
	c.allocatorCancel()

	if c.browserCmd != nil && c.browserCmd.Process != nil {
		killProcessTree(c.browserCmd.Process.Pid)
		if c.debugLog != nil {
			c.debugLog("[浏览器渲染] 浏览器进程树已终止 pid=%d", c.browserCmd.Process.Pid)
		}
	}

	if c.tempDir != "" && !c.persistent {
		os.RemoveAll(c.tempDir)
		if c.debugLog != nil {
			c.debugLog("[浏览器渲染] 临时目录已清理 dir=%s", c.tempDir)
		}
	}
}

// killProcessTree 终止进程及其所有子进程（Windows 用 taskkill，Unix 用 kill）
func killProcessTree(pid int) {
	switch runtime.GOOS {
	case "windows":
		exec.Command("taskkill", "/F", "/T", "/PID", fmt.Sprintf("%d", pid)).Run()
	default:
		exec.Command("kill", "-TERM", fmt.Sprintf("-%d", pid)).Run()
	}
}

func findChromiumBrowser(debugLog func(format string, args ...any)) string {
	switch runtime.GOOS {
	case "windows":
		return findChromiumWindows(debugLog)
	case "darwin":
		return findChromiumDarwin()
	case "linux":
		return findChromiumLinux()
	default:
		return ""
	}
}

func findChromiumWindows(debugLog func(format string, args ...any)) string {
	possiblePaths := []string{
		// Microsoft Edge（优先，Windows 自带）
		filepath.Join(os.Getenv("PROGRAMFILES(X86)"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("PROGRAMFILES"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "Edge SxS", "Application", "msedge.exe"), // Edge Canary
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "Edge Dev", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "Edge Beta", "Application", "msedge.exe"),
		// Microsoft Edge WebView2（有时可用）
		filepath.Join(os.Getenv("PROGRAMFILES(X86)"), "Microsoft", "EdgeWebView2", "Application", "msedge.exe"),
		// Google Chrome
		filepath.Join(os.Getenv("PROGRAMFILES"), "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(os.Getenv("PROGRAMFILES(X86)"), "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Google", "Chrome SxS", "Application", "chrome.exe"), // Chrome Canary
		// Chromium
		filepath.Join(os.Getenv("PROGRAMFILES"), "Chromium", "Application", "chromium.exe"),
		filepath.Join(os.Getenv("PROGRAMFILES(X86)"), "Chromium", "Application", "chromium.exe"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Chromium", "Application", "chromium.exe"),
		// Brave
		filepath.Join(os.Getenv("PROGRAMFILES"), "BraveSoftware", "Brave-Browser", "Application", "brave.exe"),
		filepath.Join(os.Getenv("PROGRAMFILES(X86)"), "BraveSoftware", "Brave-Browser", "Application", "brave.exe"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "BraveSoftware", "Brave-Browser", "Application", "brave.exe"),
		// Opera
		filepath.Join(os.Getenv("PROGRAMFILES"), "Opera", "launcher.exe"),
		filepath.Join(os.Getenv("PROGRAMFILES(X86)"), "Opera", "launcher.exe"),
		// Vivaldi
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Vivaldi", "Application", "vivaldi.exe"),
		filepath.Join(os.Getenv("PROGRAMFILES"), "Vivaldi", "Application", "vivaldi.exe"),
	}

	for _, path := range possiblePaths {
		if _, err := os.Stat(path); err == nil {
			if debugLog != nil {
				debugLog("[浏览器渲染] 找到可用浏览器 path=%s", path)
			}
			return path
		}
	}

	if debugLog != nil {
		debugLog("[浏览器渲染] 未在预定义路径找到浏览器，尝试 PATH 搜索")
	}

	// 兜底：使用 where.exe 在 PATH 中搜索常见浏览器（处理非标准安装路径）
	cmds := []string{"msedge.exe", "chrome.exe", "brave.exe", "chromium.exe", "vivaldi.exe"}
	for _, cmd := range cmds {
		path, err := exec.LookPath(cmd)
		if err == nil {
			if debugLog != nil {
				debugLog("[浏览器渲染] 在 PATH 中找到浏览器 cmd=%s path=%s", cmd, path)
			}
			return path
		}
	}

	if debugLog != nil {
		// 打印尝试过的路径，方便排查
		debugLog("[浏览器渲染] 所有尝试的路径列表：")
		for i, path := range possiblePaths {
			debugLog("[浏览器渲染] [%d] %s", i+1, path)
		}
	}

	return ""
}

func findChromiumDarwin() string {
	possiblePaths := []string{
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
	}

	for _, path := range possiblePaths {
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}

	return ""
}

func findChromiumLinux() string {
	possiblePaths := []string{
		"/usr/bin/google-chrome",
		"/usr/bin/chromium",
		"/usr/bin/chromium-browser",
		"/usr/local/bin/google-chrome",
		"/usr/local/bin/chromium",
	}

	for _, path := range possiblePaths {
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}

	return ""
}

func CleanupOrphanBrowsers() {
	switch runtime.GOOS {
	case "windows":
		cleanupOrphanBrowsersWindows()
	case "darwin":
		cleanupOrphanBrowsersDarwin()
	case "linux":
		cleanupOrphanBrowsersLinux()
	}
	// 清理残留的临时目录（进程已终止，目录可安全删除）
	cleanupOrphanTempDirs()
}

// cleanupOrphanTempDirs 删除临时目录下残留的 yaraflow-chrome-* 目录
func cleanupOrphanTempDirs() {
	matches, err := filepath.Glob(filepath.Join(os.TempDir(), "yaraflow-chrome-*"))
	if err != nil {
		return
	}
	for _, dir := range matches {
		os.RemoveAll(dir)
	}
}

func cleanupOrphanBrowsersWindows() {
	cmd := exec.Command("powershell", "-Command",
		"Get-CimInstance Win32_Process | Where-Object { $_.Name -match 'chrome|msedge' -and $_.CommandLine -match 'yaraflow-chrome' } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force }")
	cmd.Run()
}

func cleanupOrphanBrowsersDarwin() {
	cmd := exec.Command("pkill", "-f", "yaraflow-chrome")
	cmd.Run()
}

func cleanupOrphanBrowsersLinux() {
	cmd := exec.Command("pkill", "-f", "yaraflow-chrome")
	cmd.Run()
}

func isSPAShell(text string) bool {
	// 文本太短 → SPA空壳
	if len([]rune(text)) < 200 {
		return true
	}
	// 去除常见导航词后剩余有效文本极少 → 主要是导航内容
	navKeywords := []string{
		"首页", "导航", "菜单", "登录", "注册", "帮助", "关于",
		"home", "menu", "login", "register", "help", "about",
		"联系", "公告", "新闻中心", "产品", "服务", "支持",
	}
	lower := strings.ToLower(text)
	effective := text
	for _, kw := range navKeywords {
		effective = strings.ReplaceAll(effective, kw, "")
	}
	// 去掉导航关键词后剩下不到100字符 → SPA空壳
	if len([]rune(strings.TrimSpace(effective))) < 100 {
		return true
	}
	_ = lower
	return false
}

func isStaticResource(url string) bool {
	staticExtensions := []string{".js", ".css", ".png", ".jpg", ".jpeg", ".gif", ".svg", ".woff", ".woff2", ".ttf", ".ico", ".map"}
	for _, ext := range staticExtensions {
		if strings.HasSuffix(strings.ToLower(url), ext) {
			return true
		}
	}
	if strings.Contains(url, "/_static/") || strings.Contains(url, "/static/") {
		return true
	}
	return false
}

// isDownloadURL 判断 URL 是否为下载类链接（安装包/下载站/下载动作），应过滤不渲染
func isDownloadURL(raw string) bool {
	lower := strings.ToLower(raw)
	// 直接指向安装包/压缩包/脚本文件
	dlExts := []string{".exe", ".msi", ".apk", ".dmg", ".zip", ".rar", ".7z", ".torrent", ".scr", ".bat", ".cmd", ".iso", ".jar"}
	for _, ext := range dlExts {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	// URL 路径含下载关键词
	dlPaths := []string{
		"/download", "/downloads", "/down/", "/down-", "/down_",
		"download=", "download?", "/d/", "/get/", "/dl/",
	}
	for _, p := range dlPaths {
		if strings.Contains(lower, p) {
			return true
		}
	}
	return false
}

// filterDownloadResults 过滤掉结果中的下载类链接
func filterDownloadResults(results []SearchResult) []SearchResult {
	filtered := make([]SearchResult, 0, len(results))
	for _, r := range results {
		if isDownloadURL(r.URL) {
			continue
		}
		filtered = append(filtered, r)
	}
	return filtered
}

// textMatchesQuery 判断子页正文是否命中查询中的任一有效关键词（不区分大小写）。
// 作为深渲染采纳子页前的相关性门，避免不相关子页内容覆盖主内容。
// 关键词按逗号+空白切分，任一命中即视为相关（比要求整句匹配更宽松，降低误跳过）。
func textMatchesQuery(text, query string) bool {
	if query == "" {
		return true
	}
	low := strings.ToLower(text)
	for _, part := range strings.FieldsFunc(query, func(r rune) bool {
		return r == ',' || r == '，' || r == ' ' || r == '\t'
	}) {
		if kw := strings.TrimSpace(part); kw != "" && strings.Contains(low, strings.ToLower(kw)) {
			return true
		}
	}
	return false
}

// isLowValuePage 判断URL是否为低价值页面（隐私政策、登录、注册等），应跳过渲染
func isLowValuePage(url string) bool {
	lower := strings.ToLower(url)
	lowValuePatterns := []string{
		"/privacy", "/privacy-policy", "/privacy_policy",
		"/terms", "/terms-of-service", "/terms_of_service", "/tos",
		"/login", "/logout", "/signin", "/signup", "/register",
		"/password", "/forgot-password", "/reset-password", "/retrieve",
		"/new-reg", "/new_register", "/new-registration",
		"/auth/", "/oauth/", "/oauth2/",
		"/verify", "/verification", "/recover", "/recovery",
		"/cookie", "/cookie-policy", "/cookie_policy",
		"/legal", "/disclaimer", "/eula",
		"/favicon", "/favicon.ico",
		"/robots.txt", "/sitemap",
		"/account", "/profile", "/settings",
		"/subscription", "/subscribe", "/unsubscribe",
		"/referral", "/invite", "/invitation",
		"/feedback", "/survey", "/support", "/contact",
		"/about", "/about-us", "/about_us",
		"/help", "/faq", "/guide",
		"/advertise", "/advertising", "/partner",
		"/careers", "/jobs", "/recruit",
		"/press", "/media", "/brand",
		"/developers", "/api", "/docs",
		"/status", "/health", "/maintenance",
	}
	for _, p := range lowValuePatterns {
		if strings.Contains(lower, p) {
			return true
		}
	}
	return false
}

// sortLinksByRecency 新闻/资讯类链接按URL中数字ID降序排列，最新在前
func sortLinksByRecency(links []string) []string {
	if len(links) <= 1 {
		return links
	}

	// 提取每个链接的排序键：数字ID + 是否为新闻/资讯页
	type scoredLink struct {
		url    string
		numID  int // 数字ID，越大越新
		isNews bool
	}
	scored := make([]scoredLink, 0, len(links))
	newsPatterns := []string{"/news/", "/detail/", "/article/", "/post/", "/info/", "/announcement/"}

	for _, link := range links {
		sl := scoredLink{url: link}

		// 检查是否为新闻/资讯类页面
		for _, p := range newsPatterns {
			if strings.Contains(link, p) {
				sl.isNews = true
				break
			}
		}

		// 提取 URL 路径中的最后一个数字段作为ID
		// 如 /news/9335 → 9335, /news/7231 → 7231
		if idx := strings.LastIndex(link, "/"); idx >= 0 {
			numStr := link[idx+1:]
			// 去掉可能的查询参数和尾部斜杠
			if qIdx := strings.Index(numStr, "?"); qIdx >= 0 {
				numStr = numStr[:qIdx]
			}
			if numStr != "" {
				// 提取连续数字
				var digits []byte
				for _, ch := range numStr {
					if ch >= '0' && ch <= '9' {
						digits = append(digits, byte(ch))
					} else {
						break
					}
				}
				if len(digits) > 0 {
					fmt.Sscanf(string(digits), "%d", &sl.numID)
				}
			}
		}

		scored = append(scored, sl)
	}

	// 排序：新闻/资讯页按数字ID降序，非新闻页保持原顺序
	// 新闻页之间：ID大的在前（最新）
	// 非新闻页之间：保持原顺序
	newsIdx := 0
	for i := range scored {
		if scored[i].isNews {
			// 将新闻项移到前面，按ID降序插入
			insert := newsIdx
			for j := newsIdx; j < i; j++ {
				if scored[j].isNews && scored[j].numID < scored[i].numID {
					insert = j
					break
				}
				if !scored[j].isNews {
					insert = j
					break
				}
				insert = j + 1
			}
			if insert < i {
				tmp := scored[i]
				copy(scored[insert+1:], scored[insert:i])
				scored[insert] = tmp
			}
			newsIdx++
		}
	}

	result := make([]string, len(scored))
	for i, sl := range scored {
		result[i] = sl.url
	}
	return result
}

func renderWithBrowser(renderer BrowserRenderer, url string, debugLog func(format string, args ...any), query ...string) (string, string) {
	if renderer == nil {
		return "", ""
	}
	// 安全兜底：过滤字典/百科网站，避免浪费资源渲染无关页面
	if isDictionarySite(url) {
		if debugLog != nil {
			debugLog("[浏览器渲染] 字典网站过滤跳过 URL=%s", url)
		}
		return "", ""
	}
	// 安全兜底：过滤下载类链接（安装包/下载站），避免渲染触发下载
	if isDownloadURL(url) {
		if debugLog != nil {
			debugLog("[浏览器渲染] 下载链接过滤跳过 URL=%s", url)
		}
		return "", ""
	}
	rendered, htmlContent, err := renderer.Render(url, query...)
	if err != nil {
		if debugLog != nil {
			debugLog("[浏览器渲染] 渲染失败 url=%s err=%v", url, err)
		}
		return "", ""
	}
	if len([]rune(rendered)) < 50 {
		if debugLog != nil {
			debugLog("[浏览器渲染] 渲染结果仍为空壳 url=%s rendered_len=%d", url, len([]rune(rendered)))
		}
		return "", ""
	}

	// 从 HTML 中提取页面标题
	title := extractPageTitle(htmlContent)
	return rendered, title
}

// extractPageTitle 从 HTML 中提取 <title> 标签内容
func extractPageTitle(htmlContent string) string {
	start := strings.Index(strings.ToLower(htmlContent), "<title")
	if start < 0 {
		return ""
	}
	// 跳过 <title ...> 找到 >
	closeTag := strings.IndexByte(htmlContent[start:], '>')
	if closeTag < 0 {
		return ""
	}
	contentStart := start + closeTag + 1
	end := strings.Index(htmlContent[contentStart:], "</title")
	if end < 0 {
		return ""
	}
	return strings.TrimSpace(htmlContent[contentStart : contentStart+end])
}

// dictionaryDomains 字典/百科站点域名（深渲染过滤用，避免渲染无关页面浪费资源）
var dictionaryDomains = []string{
	"hanyuguoxue.com",
	"hao86.com/ciyu",
	"cidianwang.com",
	"zdic.net",
	"hgcha.com/zidian",
	"hanyucool.com",
	"hanyuciyuan.com",
	"ufanv.cn/zidian",
	"gushici.net",
	"chagushici.com/zidian",
	"chaoxing.com",
}

// isDictionarySite 判断是否为字典/百科站点
func isDictionarySite(url string) bool {
	for _, domain := range dictionaryDomains {
		if strings.Contains(url, domain) {
			return true
		}
	}
	return false
}

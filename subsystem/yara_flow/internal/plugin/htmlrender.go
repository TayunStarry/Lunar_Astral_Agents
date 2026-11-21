// ==== HTML → 图片渲染（LTP9 engine.render.html 的真实通道） ====
// 复用系统已安装的 Edge/Chrome 起一个常驻无头浏览器，把插件给出的自包含 HTML 截图成图片（JPEG）。
//
// 启动方式与 internal/search 的浏览器完全一致：exec.Command 手动起进程 + 读 DevToolsActivePort
// 拿调试地址，再交给 chromedp 的 RemoteAllocator。两条硬约束：
//  1. 不用 chromedp 的 ExecAllocator —— 它在宿主进程里起不来时只返回一句空的
//     "chrome failed to start:"，浏览器输出全丢，什么都定位不了；
//  2. 启动参数与 internal/search 保持一致，不自作聪明加参数 —— "go test 里能跑"不等于
//     "YaraFlow.exe 里能跑"，之前多加了 --host-resolver-rules，浏览器在宿主里启动即退出。
//
// 网络隔离：能写 HTML 的插件本来就可以申请 allow-network，这里不再做额外隔离
// （加浏览器级屏蔽参数那条路已验证会把浏览器搞得起不来）。
package plugin

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/plugin/ltp9"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

const (
	// htmlRenderTimeout 单次渲染超时。
	htmlRenderTimeout = 25 * time.Second
	// htmlRenderLoadWait 等待页面 load 事件的上限；等不到就继续出图（卡片主资源都是内联的）。
	// 不设上限时，卡片里的外部图片（玩家头像）一挂住，load 永不触发就会卡到整次渲染超时。
	htmlRenderLoadWait = 2 * time.Second
	// htmlRenderStartTimeout 等待浏览器吐出调试地址的上限。
	htmlRenderStartTimeout = 20 * time.Second
	// htmlRenderMaxPixels 渲染尺寸上限，防止插件申请超大画布耗尽内存。
	htmlRenderMaxPixels = 4000 * 4000
	// htmlRenderMaxSide 单边上限。
	htmlRenderMaxSide = 4000
	// htmlRenderStderrLimit 浏览器 stderr 保留上限（诊断用）。
	htmlRenderStderrLimit = 8 * 1024
	// htmlRenderJpegQuality 截图输出 JPEG 质量。
	htmlRenderJpegQuality = int64(88)
)

// devtoolsWSRe 从浏览器输出里提取调试 WebSocket 地址。
var devtoolsWSRe = regexp.MustCompile(`ws://[^\s]+`)

var (
	// htmlRenderMu 串行化渲染：同一浏览器实例同时只跑一次截图，避免多插件并发抢标签页。
	htmlRenderMu sync.Mutex
	// htmlRenderCtx 常驻浏览器上下文（首次渲染时惰性创建，出错后销毁重建）。
	htmlRenderCtx       context.Context
	htmlRenderCtxCancel context.CancelFunc
	htmlRenderAllocStop context.CancelFunc
	htmlRenderCmd       *exec.Cmd
	htmlRenderTempDir   string
	// htmlRenderStderr 常驻浏览器的 stderr 收集（渲染失败时拼进错误信息，便于定位）
	htmlRenderStderr *lockedBuffer
	// htmlRenderDebugPort 常驻浏览器的调试端口。Windows 上被 exec 启动的 msedge.exe
	// 可能只是启动器（自己退出、把活交给另一个进程），这时只能靠端口反查真正的浏览器进程来关闭。
	htmlRenderDebugPort string
)

// InjectLTPHTMLRenderer 把 HTML→图片渲染能力接入 LTP9 engine.render.html（启动时调用一次）。
func InjectLTPHTMLRenderer() {
	// 启动时先清掉上次进程被强杀（没走关闭流程）留下的渲染浏览器与临时目录。
	// 此刻本进程的渲染浏览器还没创建，清理只会命中旧进程的残留，安全。
	killStaleRenderBrowsers()
	cleanStaleRenderDirs()
	ltp9.SetHTMLRenderer(RenderHTML)
	logger.Sugar.Info("[Plugin] 已把 HTML→图片渲染接入 LTP9 engine.render.html")
}

// killStaleRenderBrowsers 结束命令行里带 yaraflow-render 的残留浏览器进程。
// 常驻渲染浏览器只在正常退出时由 CloseHTMLRenderer 关闭，进程被强杀/崩溃时它会变成孤儿；
// 孤儿浏览器会一直跑着它启动时打开的那个页面，持续吃 CPU 和内存（实测单个渲染进程可涨到 6~8GB）。
// 只在启动阶段调用：此时本进程的渲染浏览器尚未创建，不会误杀自己正在用的实例。
func killStaleRenderBrowsers() {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("powershell", "-NoProfile", "-Command",
			"Get-CimInstance Win32_Process | Where-Object { $_.Name -match 'chrome|msedge' -and $_.CommandLine -match 'yaraflow-render' } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force }")
	case "darwin", "linux":
		cmd = exec.Command("pkill", "-f", "yaraflow-render")
	default:
		return
	}
	if err := cmd.Run(); err != nil {
		// 没有残留进程时 pkill 会返回非 0，属正常情况，只记 debug
		logger.Sugar.Debugw("[Plugin] 清理残留渲染浏览器未命中或失败", "error", err)
	}
}

// cleanStaleRenderDirs 清掉上次进程被强杀（没走关闭流程）留下的渲染临时目录。
// 此时还没创建过渲染浏览器，匹配到的目录必然是残留；
// 目录被删掉也会让上次残留的无头浏览器自己退出（它写不了 user-data-dir）。
func cleanStaleRenderDirs() {
	matches, err := filepath.Glob(filepath.Join(os.TempDir(), "yaraflow-render-*"))
	if err != nil {
		return
	}
	for _, dir := range matches {
		_ = os.RemoveAll(dir)
	}
	if len(matches) > 0 {
		logger.Sugar.Infow("[Plugin] 已清理渲染临时目录残留", "count", len(matches))
	}
}

// CloseHTMLRenderer 关闭常驻渲染浏览器并清理临时目录（进程退出前调用）。
func CloseHTMLRenderer() {
	htmlRenderMu.Lock()
	defer htmlRenderMu.Unlock()
	closeHTMLRenderBrowserLocked()
}

// RenderHTML 把自包含 HTML 渲染为图片（JPEG），返回裸 base64（不带 data URL 前缀）。
// width/height 为画布像素尺寸，输出图片与之一致。
func RenderHTML(html string, width, height int) (string, error) {
	if strings.TrimSpace(html) == "" {
		return "", fmt.Errorf("html 为空")
	}
	if width <= 0 || height <= 0 || width > htmlRenderMaxSide || height > htmlRenderMaxSide ||
		width*height > htmlRenderMaxPixels {
		return "", fmt.Errorf("渲染尺寸非法: %dx%d", width, height)
	}

	htmlRenderMu.Lock()
	defer htmlRenderMu.Unlock()

	// 常驻实例被复用后偶发整次卡死，失败即销毁并换新建实例重试一次（新建实例实测稳定）。
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		browserCtx, err := ensureHTMLRenderBrowserLocked()
		if err != nil {
			return "", err
		}
		b64, err := captureHTML(browserCtx, html, width, height)
		if err == nil {
			return b64, nil
		}
		lastErr = err
		// 渲染异常通常意味着浏览器实例已不可用：销毁它，本次重试/下次调用重建
		closeHTMLRenderBrowserLocked()
	}
	return "", lastErr
}

// captureHTML 在常驻浏览器里开一个标签页截图。
// 直接让浏览器出 JPEG（quality 88）：卡片是满幅照片底图，PNG 要 700KB+，JPEG 只有 1/5 左右。
func captureHTML(browserCtx context.Context, html string, width, height int) (string, error) {
	ctx, cancel := context.WithTimeout(browserCtx, htmlRenderTimeout)
	defer cancel()
	tabCtx, tabCancel := chromedp.NewContext(ctx)
	defer tabCancel()

	dataURL := "data:text/html;base64," + base64.StdEncoding.EncodeToString([]byte(html))

	var buf []byte
	err := chromedp.Run(tabCtx,
		chromedp.EmulateViewport(int64(width), int64(height), chromedp.EmulateScale(1.0)),
		// 不用 chromedp.Navigate（它死等 load 事件）；改为有界等待，外部图片挂住也不拖垮渲染。
		navigateAndAwaitLoad(dataURL),
		chromedp.WaitReady("body"),
		// 等内联图片解码完成，避免截到空白
		waitImagesDecoded(),
		chromedp.ActionFunc(func(ctx context.Context) error {
			var cerr error
			buf, cerr = page.CaptureScreenshot().
				WithFormat(page.CaptureScreenshotFormatJpeg).
				WithQuality(htmlRenderJpegQuality).
				Do(ctx)
			return cerr
		}),
	)
	if err != nil {
		return "", fmt.Errorf("渲染失败: %v（浏览器输出：%s）", err, htmlRenderStderrTail())
	}
	if len(buf) == 0 {
		return "", fmt.Errorf("渲染结果为空")
	}
	return base64.StdEncoding.EncodeToString(buf), nil
}

// navigateAndAwaitLoad 发起导航并在有界时间内等 load 事件，等不到就继续（不报错）。
// 卡片 HTML 可能带外部图片（玩家头像），请求挂住时 load 永不触发，死等会卡到渲染超时。
func navigateAndAwaitLoad(dataURL string) chromedp.Action {
	return chromedp.ActionFunc(func(ctx context.Context) error {
		// 先挂监听再导航，避免 load 事件在注册监听之前就触发（那样会白等一整个上限）
		lctx, lcancel := context.WithCancel(ctx)
		defer lcancel()
		loaded := make(chan struct{})
		var once sync.Once
		chromedp.ListenTarget(lctx, func(ev any) {
			if _, ok := ev.(*page.EventLoadEventFired); ok {
				once.Do(func() { close(loaded) })
			}
		})

		if _, _, errorText, _, err := page.Navigate(dataURL).Do(ctx); err != nil {
			return err
		} else if errorText != "" {
			return fmt.Errorf("导航失败: %s", errorText)
		}

		select {
		case <-loaded:
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(htmlRenderLoadWait):
			// 外部资源挂住导致 load 不来：直接继续，交给 WaitReady/waitImagesDecoded 兜底
		}
		return nil
	})
}

// rememberBrowserPID 不再使用 CDP：SystemInfo.getProcessInfo 只允许在浏览器 target 上调用，
// 页面会话会直接被拒（-32000）。真正的浏览器进程改由调试端口反查，见 browserPIDByPort。

// waitImagesDecoded 轮询等待页面内图片全部 complete，最多 2 秒。
func waitImagesDecoded() chromedp.Action {
	return chromedp.ActionFunc(func(ctx context.Context) error {
		deadline := time.Now().Add(2 * time.Second)
		for {
			var pending int
			if err := chromedp.Evaluate(`Array.from(document.images).filter(i => !i.complete).length`, &pending).Do(ctx); err != nil {
				return err
			}
			if pending == 0 || time.Now().After(deadline) {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
		}
	})
}

// ensureHTMLRenderBrowserLocked 返回可用的常驻浏览器上下文，必要时惰性启动。
// 调用方必须持有 htmlRenderMu。
func ensureHTMLRenderBrowserLocked() (context.Context, error) {
	if htmlRenderCtx != nil {
		return htmlRenderCtx, nil
	}

	execPath := findHTMLRenderBrowser()
	if execPath == "" {
		return nil, fmt.Errorf("未找到可用的 Edge/Chrome，无法渲染卡片")
	}

	// 临时目录前缀故意不带 "chrome"：internal/search 的孤儿清理会删除 %TEMP%/yaraflow-chrome-*
	// 并 taskkill 命令行含 "yaraflow-chrome" 的进程，重名会把正在使用的渲染浏览器一起清掉。
	tempDir, err := os.MkdirTemp("", "yaraflow-render-*")
	if err != nil {
		return nil, fmt.Errorf("创建渲染临时目录失败: %v", err)
	}

	wsURL, cmd, browserOut, err := startRenderBrowser(execPath, tempDir)
	if err != nil {
		os.RemoveAll(tempDir)
		return nil, err
	}

	allocCtx, allocStop := chromedp.NewRemoteAllocator(context.Background(), wsURL)
	browserCtx, browserStop := chromedp.NewContext(allocCtx)

	htmlRenderCtx = browserCtx
	htmlRenderCtxCancel = browserStop
	htmlRenderAllocStop = allocStop
	htmlRenderCmd = cmd
	htmlRenderTempDir = tempDir
	htmlRenderStderr = browserOut
	logger.Sugar.Infow("[Plugin] HTML 渲染浏览器已就绪", "path", execPath, "ws", wsURL, "temp_dir", tempDir)
	return browserCtx, nil
}

// startRenderBrowser 手动拉起无头浏览器，读 DevToolsActivePort 得到调试地址。
// 同时收 stdout 与 stderr（DevTools 监听行与启动错误都可能出现在任一路）。
//
// 只按「拿到 ws 地址 / 超时」两条路判定成败，**不监听主进程退出**：
// Windows 上 msedge.exe 会先把活交接给子进程、自己以退出码 0 静默退出，
// 主进程退了不代表浏览器没起来（internal/search 的 browser.go 同样不管主进程退出）。
func startRenderBrowser(execPath, tempDir string) (string, *exec.Cmd, *lockedBuffer, error) {
	args := renderBrowserArgs(tempDir)
	logger.Sugar.Infof("[Plugin] 启动渲染浏览器 path=%s args=%s", execPath, strings.Join(args, " "))

	cmd := exec.Command(execPath, args...)
	stdout, perr := cmd.StdoutPipe()
	if perr != nil {
		return "", nil, nil, fmt.Errorf("接管渲染浏览器输出失败: %v", perr)
	}
	stderr, perr := cmd.StderrPipe()
	if perr != nil {
		return "", nil, nil, fmt.Errorf("接管渲染浏览器输出失败: %v", perr)
	}

	out := &lockedBuffer{limit: htmlRenderStderrLimit}
	wsCh := make(chan string, 2)
	scan := func(rc io.ReadCloser) {
		scanner := bufio.NewScanner(rc)
		scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
		for scanner.Scan() {
			line := scanner.Text()
			out.WriteString(line + "\n")
			if ws := devtoolsWSRe.FindString(line); ws != "" {
				select {
				case wsCh <- ws:
				default:
				}
			}
		}
	}

	if err := cmd.Start(); err != nil {
		return "", nil, out, fmt.Errorf("启动渲染浏览器失败: %v", err)
	}
	go scan(stdout)
	go scan(stderr)
	// 退出状态只用于超时报错时的诊断，不参与成败判定
	exited := make(chan error, 1)
	go func() {
		exited <- cmd.Wait()
	}()

	portFile := filepath.Join(tempDir, "DevToolsActivePort")
	deadline := time.Now().Add(htmlRenderStartTimeout)
	for {
		select {
		case ws := <-wsCh:
			htmlRenderDebugPort = portFromWSURL(ws)
			// 拿到调试地址后再给浏览器一点初始化时间（与 internal/search 的做法一致）
			time.Sleep(1 * time.Second)
			return ws, cmd, out, nil
		default:
		}

		if data, rerr := os.ReadFile(portFile); rerr == nil {
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) >= 2 {
				port := strings.TrimSpace(lines[0])
				path := strings.TrimSpace(lines[1])
				if port != "" && path != "" {
					htmlRenderDebugPort = port
					time.Sleep(1 * time.Second)
					return fmt.Sprintf("ws://127.0.0.1:%s%s", port, path), cmd, out, nil
				}
			}
		}

		if time.Now().After(deadline) {
			killProcessTree(cmd)
			return "", cmd, out, fmt.Errorf("等待渲染浏览器调试端口超时（主进程状态：%s，输出：%s）",
				renderBrowserExitState(exited), out.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// renderBrowserExitState 返回被启动进程当前的退出状态（仅诊断用，会消费 exited 通道）。
func renderBrowserExitState(exited <-chan error) string {
	select {
	case err := <-exited:
		if err == nil {
			return "已退出(exit=0)"
		}
		return "已退出(" + err.Error() + ")"
	default:
		return "仍在运行"
	}
}

// renderBrowserArgs 渲染用到的浏览器启动参数。
// 刻意与 internal/search 的常驻浏览器（已在本程序里验证可用）保持一致：多一个自定义参数
// 就多一个"在宿主里起不来"的风险，"go test 能跑"不等于"YaraFlow.exe 里能跑"。
//
// 末尾的 about:blank 是必须的：不给初始 URL 时浏览器会打开 Edge 默认新标签页
// （ntp.msn.cn 资讯门户），那是个无限滚动 + 自动播放的信息流页面，常驻不关会一直
// 加载内容和跑动画——实测单个渲染进程能堆到约 900 万个 DOM 节点、6~8GB 内存且持续吃 CPU。
func renderBrowserArgs(tempDir string) []string {
	return []string{
		"--headless=new",
		"--remote-debugging-port=0",
		"--user-data-dir=" + tempDir,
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
		"--window-size=1280,800",
		// 显式给一个空白初始页，避免浏览器打开默认新标签页（见上方说明）
		"about:blank",
	}
}

// closeHTMLRenderBrowserLocked 销毁常驻浏览器并清理临时目录。调用方必须持有 htmlRenderMu。
func closeHTMLRenderBrowserLocked() {
	// 先按调试端口反查真正的浏览器进程（被 exec 启动的那个可能只是已退出的启动器）
	if pid := browserPIDByPort(htmlRenderDebugPort); pid > 0 {
		killTreeByPID(pid)
	}
	htmlRenderDebugPort = ""
	if htmlRenderCmd != nil && htmlRenderCmd.Process != nil {
		killTreeByPID(int64(htmlRenderCmd.Process.Pid))
	}
	if htmlRenderCtxCancel != nil {
		htmlRenderCtxCancel()
		htmlRenderCtxCancel = nil
	}
	if htmlRenderAllocStop != nil {
		htmlRenderAllocStop()
		htmlRenderAllocStop = nil
	}
	if htmlRenderTempDir != "" {
		// 进程刚被杀掉时文件句柄还没释放，删目录要等一下；放后台做，别拖住命令/退出流程。
		// 真删不掉也不怕：下次启动 cleanStaleRenderDirs 会扫掉。
		go removeDirWithRetry(htmlRenderTempDir, 10*time.Second)
		htmlRenderTempDir = ""
	}
	htmlRenderCtx = nil
	htmlRenderCmd = nil
	htmlRenderStderr = nil
}

// removeDirWithRetry 重试删除目录，直到删掉或超时。
func removeDirWithRetry(dir string, budget time.Duration) {
	deadline := time.Now().Add(budget)
	for {
		_ = os.RemoveAll(dir)
		if _, err := os.Stat(dir); err != nil {
			return
		}
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// htmlRenderStderrTail 返回当前浏览器 stderr 的尾部内容（诊断用，可能为空）。
func htmlRenderStderrTail() string {
	if htmlRenderStderr == nil {
		return ""
	}
	return htmlRenderStderr.String()
}

// lockedBuffer 并发安全的有界字符串缓冲（浏览器 stderr 收集）。
type lockedBuffer struct {
	mu    sync.Mutex
	buf   strings.Builder
	limit int
}

func (b *lockedBuffer) WriteString(s string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len()+len(s) > b.limit {
		return
	}
	b.buf.WriteString(s)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(b.buf.String())
}

// portFromWSURL 从 ws://127.0.0.1:<port>/devtools/browser/xxx 里取出端口。
func portFromWSURL(ws string) string {
	const marker = "127.0.0.1:"
	i := strings.Index(ws, marker)
	if i < 0 {
		return ""
	}
	rest := ws[i+len(marker):]
	if j := strings.IndexByte(rest, '/'); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

// browserPIDByPort 通过调试端口反查占用它的进程 ID（即真正的浏览器主进程）。
// Windows 上被 exec 启动的 msedge.exe 可能只是启动器：它把活交给另一个进程后自己退出，
// 此时只有调试端口还指向真正在跑的浏览器，用 netstat 反查最可靠。
func browserPIDByPort(port string) int64 {
	if port == "" || runtime.GOOS != "windows" {
		return 0
	}
	out, err := exec.Command("netstat", "-ano", "-p", "TCP").Output()
	if err != nil {
		return 0
	}
	needle := ":" + port
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		if !strings.HasSuffix(fields[1], needle) || !strings.EqualFold(fields[3], "LISTENING") {
			continue
		}
		if pid, perr := strconv.ParseInt(fields[4], 10, 64); perr == nil {
			return pid
		}
	}
	return 0
}

// killTreeByPID 终止进程及其所有子进程（Windows 用 taskkill /T，Unix 用 Kill）。
func killTreeByPID(pid int64) {
	if pid <= 0 || pid == int64(os.Getpid()) {
		return
	}
	switch runtime.GOOS {
	case "windows":
		_ = exec.Command("taskkill", "/F", "/T", "/PID", strconv.FormatInt(pid, 10)).Run()
	default:
		if p, err := os.FindProcess(int(pid)); err == nil {
			_ = p.Kill()
		}
	}
}

// killProcessTree 终止被 exec 启动的进程及其子进程。
func killProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	killTreeByPID(int64(cmd.Process.Pid))
}

// findHTMLRenderBrowser 探测本机可用的 Chromium 内核浏览器（Edge 优先，Windows 自带）。
func findHTMLRenderBrowser() string {
	switch runtime.GOOS {
	case "windows":
		candidates := []string{
			filepath.Join(os.Getenv("PROGRAMFILES(X86)"), "Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join(os.Getenv("PROGRAMFILES"), "Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join(os.Getenv("PROGRAMFILES"), "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(os.Getenv("PROGRAMFILES(X86)"), "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(os.Getenv("LOCALAPPDATA"), "Google", "Chrome", "Application", "chrome.exe"),
		}
		for _, p := range candidates {
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p
			}
		}
		for _, name := range []string{"msedge.exe", "chrome.exe"} {
			if p, err := exec.LookPath(name); err == nil {
				return p
			}
		}
	case "darwin":
		for _, p := range []string{
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		} {
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p
			}
		}
	default:
		for _, name := range []string{"microsoft-edge", "google-chrome", "chromium", "chromium-browser"} {
			if p, err := exec.LookPath(name); err == nil {
				return p
			}
		}
	}
	return ""
}

// Lunar Art Studio：与 Lunar_Harness 平行的独立节点式艺术创作应用。
//
// 本进程只做四件事：
//  1. 托管独立前端（由 assets_embed 的 clients/art_studio 内嵌，零外部 CDN、零旧客户端代码复用）；
//  2. 直接读取项目统一的 local_data/config/models.yaml，动态增删模型选项；
//  3. 检测项目根目录下的 Lunar_Harness 进程是否存活（不主动拉起宿主）；
//  4. 作为本机网关转发模型 HTTP API、跟踪任务进度、扫描真实磁盘资源库。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	assets "LunarSubsystem/AssetsEmbed"
)

var appVersion = "1.0.0"

type App struct {
	Root         string
	DataRoot     string
	Port         int
	HarnessPort  int
	HarnessURL   string
	ModelsConfig string
	NoWindow     bool

	Models   *ModelManager
	Upstream *Upstream
	Jobs     *Jobs
	Library  *Library

	// RequestShutdown 由 main 注入：收到本地关闭请求时优雅关闭后端服务与监听。
	RequestShutdown func(reason string)
}

func main() {
	hideOwnConsole()
	var (
		port        = flag.Int("port", 37890, "艺术工坊独立应用监听端口")
		harnessPort = flag.Int("harness-port", 36789, "Lunar_Harness AI 服务器端口")
		harnessURL  = flag.String("harness-url", "", "已运行 Lunar_Harness 的地址（留空则探测本机 127.0.0.1:<harness-port>）")
		rootFlag    = flag.String("root", "", "项目根目录（默认自动探测）")
		noWindow    = flag.Bool("no-window", false, "不自动打开桌面窗口（调试/自动化测试）")
		showVersion = flag.Bool("version", false, "打印版本后退出")
		shutdown    = flag.Bool("shutdown", false, "请求已运行的实例关闭服务后退出（编译前关闭服务）")
	)
	flag.Parse()
	if *showVersion {
		fmt.Println(appVersion)
		return
	}
	if *shutdown {
		if err := requestRunningShutdown(*port); err != nil {
			fmt.Fprintf(os.Stderr, "[ArtStudio] 关闭已运行实例失败: %v\n", err)
			os.Exit(1)
		}
		return
	}

	root, err := resolveRoot(*rootFlag)
	if err != nil {
		log.Fatalf("[ArtStudio] 无法定位项目根目录: %v", err)
	}
	closeLog := setupLog(root)
	defer closeLog()
	cfgPath := filepath.Join(root, "local_data", "config", "models.yaml")

	app := &App{
		Root:         root,
		DataRoot:     filepath.Join(root, "local_data"),
		Port:         *port,
		HarnessPort:  *harnessPort,
		HarnessURL:   strings.TrimRight(strings.TrimSpace(*harnessURL), "/"),
		ModelsConfig: cfgPath,
		NoWindow:     *noWindow,
	}
	app.Models = NewModelManager(cfgPath)
	app.Upstream = NewUpstream(app)
	app.Jobs = NewJobs()
	app.Library = NewLibrary(app.DataRoot)

	addr := fmt.Sprintf("127.0.0.1:%d", app.Port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		// 同端口已有艺术工坊实例：直接打开窗口指向它，而不是报错退出。
		if existing, ok := probeExistingApp(app.Port); ok {
			if !app.NoWindow {
				_ = openAppWindow(fmt.Sprintf("http://127.0.0.1:%d/", app.Port), root, 1440, 900, nil)
			}
			log.Printf("Lunar Art Studio 已在运行：%s", existing)
			return
		}
		log.Fatalf("[ArtStudio] 端口 %d 被占用且不是本应用: %v", app.Port, err)
	}

	srv := &http.Server{
		Handler:           app.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	// 独立应用窗口关闭时同步优雅关闭后端：关闭监听并等待在途请求（最多 2 秒）后进程退出。
	shutdownDone := make(chan struct{})
	var shutdownOnce sync.Once
	shutdownServer := func(reason string) {
		shutdownOnce.Do(func() {
			log.Printf("[ArtStudio] %s，正在关闭后端服务", reason)
			go func() {
				defer close(shutdownDone)
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = srv.Shutdown(ctx)
			}()
		})
	}
	app.RequestShutdown = shutdownServer

	// 启动即探测一次 Lunar_Harness 是否存活，仅更新状态；不主动拉起宿主进程。
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_, _ = app.Upstream.QuickStatus(ctx)
	}()

	log.Printf("[ArtStudio] 星月艺术工坊启动：http://%s/ （根目录 %s，模型配置 %s）", addr, root, cfgPath)

	// HTTP 服务先在后台启动；前端窗口必须等待本地服务真正可响应后再拉起，避免竞态。
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	go func() {
		url := fmt.Sprintf("http://127.0.0.1:%d/", app.Port)
		if app.NoWindow {
			log.Printf("[ArtStudio] 独立应用已就绪：%s（未自动弹窗）", url)
			return
		}
		if !waitServerReady(app.Port, 10*time.Second) {
			log.Printf("[ArtStudio] 本地服务在等待时间内未就绪，仍尝试打开独立桌面窗口：%s", url)
		}
		if err := openAppWindow(url, root, 1480, 940, func() {
			shutdownServer("独立应用窗口已关闭")
		}); err != nil {
			log.Printf("[ArtStudio] 无法打开独立桌面窗口（可使用浏览器访问 %s）: %v", url, err)
		}
	}()

	err = <-serveErr
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("[ArtStudio] HTTP 服务异常退出: %v", err)
	}
	if errors.Is(err, http.ErrServerClosed) {
		<-shutdownDone
	}
}

// waitServerReady 轮询本地首页，确认 HTTP 服务已开始正常响应后再拉起前端窗口。
func waitServerReady(port int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 500 * time.Millisecond}
	url := fmt.Sprintf("http://127.0.0.1:%d/", port)
	for time.Now().Before(deadline) {
		resp, err := client.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return true
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	return false
}

// setupLog 将运行日志写入扁平日志目录：Windows GUI 子系统没有控制台，
// 标准错误不可见，落盘文件便于排查启动与窗口关闭退出原因。
func setupLog(root string) func() {
	dir := filepath.Join(root, "local_data", "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return func() {}
	}
	path := filepath.Join(dir, "art-studio-"+time.Now().Format("20060102")+".log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return func() {}
	}
	log.SetOutput(f)
	return func() { _ = f.Close() }
}

func resolveRoot(explicit string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		abs, err := filepath.Abs(explicit)
		if err != nil {
			return "", err
		}
		return abs, nil
	}
	candidates := make([]string, 0, 6)
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, dir, filepath.Join(dir, ".."))
	}
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates, cwd, filepath.Join(cwd, ".."), filepath.Join(cwd, "..", ".."))
	}
	for _, c := range candidates {
		abs, err := filepath.Abs(c)
		if err != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(abs, "local_data")); err == nil {
			if _, err := os.Stat(filepath.Join(abs, "subsystem")); err == nil {
				return abs, nil
			}
		}
	}
	if exe, err := os.Executable(); err == nil {
		return filepath.Dir(exe), nil
	}
	return filepath.Abs(".")
}

// requestRunningShutdown 请求指定端口的实例优雅关闭（POST /api/shutdown），并等待监听端口释放。
func requestRunningShutdown(port int) error {
	client := &http.Client{Timeout: 3 * time.Second}
	req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/api/shutdown", port), nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		conn, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 200*time.Millisecond)
		if dialErr != nil {
			return nil
		}
		_ = conn.Close()
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("等待端口 %d 释放超时", port)
}

func probeExistingApp(port int) (string, bool) {
	client := &http.Client{Timeout: 800 * time.Millisecond}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/status", port))
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	var data struct {
		App string `json:"app"`
	}
	if json.NewDecoder(resp.Body).Decode(&data) != nil {
		return "", false
	}
	if data.App == "Lunar Art Studio" {
		return fmt.Sprintf("http://127.0.0.1:%d/", port), true
	}
	return "", false
}

// ==== HTTP 路由 ====

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()

	// 静态前端（由统一资源模块 assets_embed 的 clients/art_studio 提供）
	fileServer := http.FileServer(http.FS(assets.ArtStudioWebFS()))
	// 直接打开作品文件（HTML/图片/视频）时浏览器会自动请求根路径 /favicon.ico，重定向到内嵌品牌图标。
	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/icon.ico", http.StatusMovedPermanently)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		fileServer.ServeHTTP(w, r)
	})

	// 应用与上游状态
	mux.HandleFunc("/api/status", a.handleStatus)
	mux.HandleFunc("/api/upstream/probe", a.handleUpstreamProbe)
	// 本机关闭入口：供编译脚本或命令行在本机优雅关闭已运行的实例（仅本机监听）
	mux.HandleFunc("/api/shutdown", a.handleShutdown)

	// 外部模型配置（动态读取）+ 模型装载
	mux.HandleFunc("/api/models", a.handleModels)
	mux.HandleFunc("/api/models/load", a.handleModelLoad)
	mux.HandleFunc("/api/models/unload", a.handleModelUnload)

	// 统一人设库（代理宿主 Lunar_Harness GET /personas：内置 + 通用基础 + 自定义）
	mux.HandleFunc("/api/personas", a.handlePersonas)

	// 真实磁盘资源库
	mux.HandleFunc("/api/library/tree", a.handleLibraryTree)
	mux.HandleFunc("/api/library/file/", a.Library.HandleFile)
	mux.HandleFunc("/api/library/thumb/", a.handleLibraryThumb)
	mux.HandleFunc("/api/library/text", a.handleLibrarySaveText)
	mux.HandleFunc("/api/library/upload-image", a.handleLibraryUploadImage)
	mux.HandleFunc("/api/library/upload-audio", a.handleLibraryUploadAudio)
	mux.HandleFunc("/api/library/save-image", a.handleLibrarySaveImage)
	mux.HandleFunc("/api/library/delete", a.handleLibraryDelete)

	// 音乐 MV：统一作品文件夹（音乐/歌词/时间轴/mv/配图）与视频合成交付
	mux.HandleFunc("/api/mv/build", a.handleMVBuild)

	// 演出视频 Performance video：星月科普局主持团、逐句配音、联网检索与统一作品文件夹
	mux.HandleFunc("/api/performance/catalog", a.handlePerformanceCatalog)
	mux.HandleFunc("/api/performance/voice/", a.handlePerformanceVoice)
	mux.HandleFunc("/api/performance/asset/", a.handlePerformanceAsset)
	mux.HandleFunc("/api/performance/bgm/", a.handlePerformanceBGM)
	mux.HandleFunc("/api/performance/background/", a.handlePerformanceBackground)
	mux.HandleFunc("/api/performance/build", a.handlePerformanceBuild)
	mux.HandleFunc("/api/web-search", a.handleWebSearch)
	// 项目级资源库：完整目录树、仿 Git 变更记录与历史、重命名 / 移动 / 删除、压缩包浏览、文件原文。
	a.registerProjectLibraryRoutes(mux)

	// 任务注册与进度
	mux.HandleFunc("/api/tasks", a.handleTasks)

	// 通用创作运行端点（全部经 Lunar_Harness 模型 HTTP API）
	mux.HandleFunc("/api/run/image", a.handleRunImage)
	mux.HandleFunc("/api/run/video", a.handleRunVideo)
	mux.HandleFunc("/api/video/compose", a.handleVideoCompose)
	mux.HandleFunc("/api/run/upscale", a.handleRunUpscale)
	mux.HandleFunc("/api/run/music", a.handleRunMusic)
	mux.HandleFunc("/api/run/tts", a.handleRunTTS)
	mux.HandleFunc("/api/run/align", a.handleRunAlign)
	mux.HandleFunc("/api/run/chat", a.handleRunChat)

	return withNoCache(mux)
}

func withNoCache(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 GET")
		return
	}
	configState := a.Models.Describe()
	upstreamReady, upstreamErr := a.Upstream.QuickStatus(r.Context())
	upstream := a.Upstream.Snapshot()
	if upstreamReady {
		upstream["ready"] = true
	} else {
		upstream["ready"] = false
		if upstream["error"] == "" && upstreamErr != nil {
			upstream["error"] = upstreamErr.Error()
		}
	}
	counts := a.Library.Counts()
	writeJSON(w, http.StatusOK, map[string]any{
		"app":           "Lunar Art Studio",
		"version":       appVersion,
		"root":          a.Root,
		"port":          a.Port,
		"modelsConfig":  configState,
		"upstream":      upstream,
		"libraryCounts": counts,
		"os":            runtime.GOOS,
		"time":          time.Now().UnixMilli(),
	})
}

func (a *App) handleShutdown(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	if a.RequestShutdown == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "关闭入口尚未就绪")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	go a.RequestShutdown("收到关闭请求")
}

func (a *App) handleUpstreamProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 GET")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	ready, err := a.Upstream.QuickStatus(ctx)
	upstream := a.Upstream.SnapshotReady(ready)
	if !ready {
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"ok": false, "ready": false, "error": err.Error(), "upstream": upstream,
			})
			return
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"ok": false, "ready": false, "upstream": upstream,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ready": true, "upstream": upstream})
}

func openAppWindow(url, root string, width, height int, onClosed func()) error {
	return openWindow(url, root, width, height, onClosed)
}

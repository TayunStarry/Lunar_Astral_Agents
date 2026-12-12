package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/websocket"
)

// Start 装配路由并启动 HTTP 服务（非阻塞，监听成功后立即返回）。
// 单一监听端口：BasicPort（默认 36789）；allow_lan 时放开回环绑定限制。
func Start(roots StaticRoots) (*http.Server, error) {
	if websocket.Instance == nil {
		return nil, errors.New("WebSocket 集线器未初始化")
	}

	// 默认仅绑定 127.0.0.1 回环地址：/ws 无鉴权且承载调试面，对局域网开放等于开放控制面。
	// 跨机部署时经 config/general.yaml 的 system.allow_lan 显式放开。
	bindHost := "127.0.0.1"
	if config.AllowLAN {
		bindHost = ""
	}
	addr := fmt.Sprintf("%s:%d", bindHost, config.BasicPort)
	// 对外展示用 URL：绑全部网卡时用 localhost，回环绑定时用 127.0.0.1
	urlHost := bindHost
	if urlHost == "" {
		urlHost = "localhost"
	}

	// 优先复用 main 预检时已独占绑定的监听器：既省一次 bind，也消除「预检关闭 →
	// 重新绑定」之间被另一个实例抢占的窗口。未预绑定时在此独占绑定。
	ln := takePreboundListener()
	if ln == nil {
		var err error
		ln, err = ListenInstance(config.BasicPort, config.AllowLAN)
		if err != nil {
			return nil, err
		}
	}

	httpMux = http.NewServeMux()

	// ==== WebSocket：唯一端点，两个前端共用 ====
	httpMux.HandleFunc("/ws", websocket.Instance.HandleWebSocket)

	// ==== 静态前端资源 ====
	registerStatic(httpMux, roots)

	// ==== 统一路由注册表 ====
	if err := registerEndpoints(httpMux); err != nil {
		ln.Close()
		return nil, err
	}

	srv := &http.Server{
		Addr:    addr,
		Handler: corsMiddleware(httpMux),
	}

	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			logger.Error("LunarHarness", "服务运行失败: %v", err)
		}
	}()

	logger.Info("LunarHarness", "月华服务正运行在 http://%s:%d", urlHost, config.BasicPort)
	return srv, nil
}

// registerEndpoints 注册统一路由表，并在注册前做路径唯一性自检
// （http.ServeMux 对重复模式会 panic，此处提前给出可读错误）
func registerEndpoints(mux *http.ServeMux) error {
	seen := make(map[string]string, len(SystemEndpoints))
	for _, ep := range SystemEndpoints {
		if ep.Path == "" || ep.Handler == nil {
			return fmt.Errorf("路由注册表存在空路径或空处理器: %+v", ep)
		}
		if prev, ok := seen[ep.Path]; ok {
			return fmt.Errorf("路由路径重复注册: %s（%s）", ep.Path, prev)
		}
		seen[ep.Path] = ep.Description
		mux.HandleFunc(ep.Path, ep.Handler)
	}
	return nil
}

// Shutdown 优雅关闭 HTTP 服务
func Shutdown(srv *http.Server) {
	if srv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		logger.Error("LunarHarness", "服务关闭失败: %v", err)
	}
}

// corsMiddleware CORS 中间件（跨源预检直接放行）。
//
// 头必须在调用处理器之前写好：/agent/chat/completions 的流式响应一旦开始写
// body，响应头就固定了，事后再 Set 不会出现在客户端（跨源前端会直接拒收 SSE）。
func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeCORSHeaders(w)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusOK)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// writeCORSHeaders 写入统一 CORS 响应头
func writeCORSHeaders(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS, PUT, DELETE")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
}

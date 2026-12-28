// Package httpserve 把推理端点装配成一个 http.Handler。
//
// 监听由宿主承担：主程序在同一端口同时承载人格层与推理端点，宿主通过
// system.developer（开发者模式）运行期热开关决定是否暂停人格调度，推理面始终一致。
package httpserve

import (
	"net/http"

	"LunarSubsystem/SelenodeRuntime/endpoints"
)

// Handler 按端点清单装配路由（宿主与独立引擎共用同一份处理器）。
func Handler() http.Handler {
	mux := http.NewServeMux()
	for _, route := range endpoints.Routes {
		mux.HandleFunc(route.Path, route.Handler)
	}
	return corsMiddleware(mux)
}

// corsMiddleware 补齐跨源头（外部前端直连引擎时需要）。
//
// 头必须在调用处理器之前写好：SSE 之类的长响应一旦开始写 body，响应头就固定了，
// 事后再 Set 不会出现在客户端。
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

// writeCORSHeaders 写入统一 CORS 响应头。
func writeCORSHeaders(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS, PUT, DELETE")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
}

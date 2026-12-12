package httpapi

// kvendpoint.go KV 缓存凭据的观测与释放端点。
//
// 凭据表是进程内资源，客户端主动释放可以让上下文立即让位；
// /agent/kv/caches 只做观测：返回句柄数、覆盖 token 与命中次数，便于外部调用方核对。

import (
	"encoding/json"
	"net/http"
	"strings"
)

// KVCachesHandler 观测 / 释放缓存凭据。
//
//	GET  /agent/kv/caches   → 句柄表概况
//	POST /agent/kv/caches   → body {"id": "..."} 释放单个；body {"all": true} 清空
func KVCachesHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(kvCaches.Stats())
	case http.MethodPost:
		payload, err := readPayload(r)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if parseBool(payload["all"]) {
			kvCaches.Reset()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"released": "all"})
			return
		}
		id := strings.TrimSpace(string(payload["id"]))
		if id == "" {
			writeError(w, http.StatusBadRequest, "id 不能为空（或传 all: true 清空）")
			return
		}
		released := kvCaches.Release(id)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "released": released})
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

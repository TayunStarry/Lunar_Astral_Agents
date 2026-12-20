package httpjson

// httpjson.go 全仓统一的 JSON 响应写出。

import (
	"encoding/json"
	"net/http"
)

// Write 以指定状态码写出 JSON 响应（UTF-8）。
func Write(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

package library

// handlers.go 资源库 HTTP 端点：清单 / 状态 / 详情 / 重命名 / 移动 / 删除。

import (
	"LunarSubsystem/LunarHarness/internal/httpjson"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

// TreeHandler GET /library/api/tree — 递归返回 3 个存储根的完整结构。
func TreeHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "只支持 GET", http.StatusMethodNotAllowed)
		return
	}
	httpjson.Write(w, http.StatusOK, ListAll())
}

// EditsHandler GET /library/api/edits — 返回文件最近操作与视觉状态。
// 支持 since（增量游标）、offset / limit（分页）；数据全部来自变更库。
func EditsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "只支持 GET", http.StatusMethodNotAllowed)
		return
	}
	query := EditQuery{
		Since:  queryUint(r, "since"),
		Offset: queryInt(r, "offset"),
		Limit:  queryInt(r, "limit"),
	}
	snapshot, err := Edits(query)
	if err != nil {
		httpjson.Write(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	httpjson.Write(w, http.StatusOK, snapshot)
}

// HistoryHandler GET /library/api/history?path=&before=&limit= — 单文件完整操作历史分页。
func HistoryHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "只支持 GET", http.StatusMethodNotAllowed)
		return
	}
	page, err := History(HistoryQuery{
		Path:   r.URL.Query().Get("path"),
		Before: queryUint(r, "before"),
		Limit:  queryInt(r, "limit"),
	})
	if err != nil {
		httpjson.Write(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	httpjson.Write(w, http.StatusOK, page)
}

// ChangesHandler GET /library/api/changes?offset=&limit=&path= — 跨文件变更总览分页。
func ChangesHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "只支持 GET", http.StatusMethodNotAllowed)
		return
	}
	page, err := Changes(ChangesQuery{
		Path:   r.URL.Query().Get("path"),
		Offset: queryInt(r, "offset"),
		Limit:  queryInt(r, "limit"),
	})
	if err != nil {
		httpjson.Write(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	httpjson.Write(w, http.StatusOK, page)
}

// MetaHandler GET /library/api/meta?path=documents/x.png — 单文件详情字段。
func MetaHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "只支持 GET", http.StatusMethodNotAllowed)
		return
	}
	rel := strings.TrimSpace(r.URL.Query().Get("path"))
	meta, err := MetaOf(rel)
	if err != nil {
		httpjson.Write(w, http.StatusBadRequest, MetaResponse{OK: false, Error: err.Error()})
		return
	}
	httpjson.Write(w, http.StatusOK, MetaResponse{OK: true, Meta: meta})
}

// RenameHandler POST /library/api/rename — 同目录内重命名。
func RenameHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "只支持 POST", http.StatusMethodNotAllowed)
		return
	}
	req, ok := decodeOp(w, r)
	if !ok {
		return
	}
	target, err := Rename(req.Path, req.Name)
	if err != nil {
		httpjson.Write(w, http.StatusBadRequest, OpResponse{OK: false, Error: err.Error()})
		return
	}
	httpjson.Write(w, http.StatusOK, OpResponse{OK: true, Path: target})
}

// MoveHandler POST /library/api/move — 移动到指定目录。
func MoveHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "只支持 POST", http.StatusMethodNotAllowed)
		return
	}
	req, ok := decodeOp(w, r)
	if !ok {
		return
	}
	target, err := Move(req.Path, req.Target)
	if err != nil {
		httpjson.Write(w, http.StatusBadRequest, OpResponse{OK: false, Error: err.Error()})
		return
	}
	httpjson.Write(w, http.StatusOK, OpResponse{OK: true, Path: target})
}

// DeleteHandler POST /library/api/delete — 删除文件。
func DeleteHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "只支持 POST", http.StatusMethodNotAllowed)
		return
	}
	req, ok := decodeOp(w, r)
	if !ok {
		return
	}
	target, err := Delete(req.Path)
	if err != nil {
		httpjson.Write(w, http.StatusBadRequest, OpResponse{OK: false, Error: err.Error()})
		return
	}
	httpjson.Write(w, http.StatusOK, OpResponse{OK: true, Path: target})
}

// decodeOp 解析管理操作请求体。
func decodeOp(w http.ResponseWriter, r *http.Request) (OpRequest, bool) {
	var req OpRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpjson.Write(w, http.StatusBadRequest, OpResponse{OK: false, Error: "无效的请求体"})
		return OpRequest{}, false
	}
	if strings.TrimSpace(req.Path) == "" {
		httpjson.Write(w, http.StatusBadRequest, OpResponse{OK: false, Error: "缺少 path"})
		return OpRequest{}, false
	}
	return req, true
}

// queryUint 读取非负整数查询参数（无效值按 0 处理）。
func queryUint(r *http.Request, key string) uint64 {
	value, err := strconv.ParseUint(strings.TrimSpace(r.URL.Query().Get(key)), 10, 64)
	if err != nil {
		return 0
	}
	return value
}

// queryInt 读取整数查询参数（无效值按 0 处理）。
func queryInt(r *http.Request, key string) int {
	value, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get(key)))
	if err != nil {
		return 0
	}
	return value
}

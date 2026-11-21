package dbadmin

// handlers.go 独立数据库管理页的 HTTP 端点。
//
// 所有路径都先经过 resolveDBPath：只允许 database/ 子树内的数据库文件。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// ListHandler GET /database/api/list — 数据库文件列表。
func ListHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	files, err := listDatabaseFiles()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, DatabaseListResponse{OK: false, Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, DatabaseListResponse{OK: true, Files: files})
}

// TablesHandler GET /database/api/tables?path=... — 表与视图清单。
func TablesHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	path, full, ok := resolveRequestPath(w, r)
	if !ok {
		return
	}
	conn, err := openDBReadOnly(full)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, TablesResponse{OK: false, Path: path, Error: err.Error()})
		return
	}
	defer conn.Close()
	tables, err := readTables(conn)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, TablesResponse{OK: false, Path: path, Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, TablesResponse{OK: true, Path: path, Tables: tables})
}

// SchemaHandler GET /database/api/schema?path=...&table=... — 单表结构。
func SchemaHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	path, full, ok := resolveRequestPath(w, r)
	if !ok {
		return
	}
	table := strings.TrimSpace(r.URL.Query().Get("table"))
	if table == "" {
		writeJSON(w, http.StatusBadRequest, SchemaResponse{OK: false, Path: path, Error: "缺少 table"})
		return
	}
	conn, err := openDBReadOnly(full)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, SchemaResponse{OK: false, Path: path, Error: err.Error()})
		return
	}
	defer conn.Close()
	schema, err := loadTableSchema(conn, table)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, SchemaResponse{OK: false, Path: path, Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, SchemaResponse{OK: true, Path: path, Schema: schema})
}

// SchemasHandler GET /database/api/schemas?path=... — 全库表结构（自然语言生成 SQL 使用）。
func SchemasHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	path, full, ok := resolveRequestPath(w, r)
	if !ok {
		return
	}
	conn, err := openDBReadOnly(full)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, SchemasResponse{OK: false, Path: path, Error: err.Error()})
		return
	}
	defer conn.Close()
	schemas, err := readAllSchemas(conn)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, SchemasResponse{OK: false, Path: path, Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, SchemasResponse{OK: true, Path: path, Schemas: schemas})
}

// RowsHandler 行数据读取与行级增删改。
func RowsHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		handleRowsRead(w, r)
	case http.MethodPost, http.MethodPut, http.MethodDelete:
		handleRowsWrite(w, r)
	default:
		methodNotAllowed(w)
	}
}

// handleRowsRead GET /database/api/rows?path=...&table=...
func handleRowsRead(w http.ResponseWriter, r *http.Request) {
	path, full, ok := resolveRequestPath(w, r)
	if !ok {
		return
	}
	table := strings.TrimSpace(r.URL.Query().Get("table"))
	if table == "" {
		writeJSON(w, http.StatusBadRequest, RowsResponse{OK: false, Path: path, Error: "缺少 table"})
		return
	}
	result, err := ReadRows(r.Context(), full, table, queryInt(r, "offset"), queryInt(r, "limit"),
		r.URL.Query().Get("sort"), r.URL.Query().Get("order"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, RowsResponse{OK: false, Path: path, Table: table, Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, RowsResponse{OK: true, Path: path, Table: table, Result: result})
}

// handleRowsWrite POST / PUT / DELETE /database/api/rows
func handleRowsWrite(w http.ResponseWriter, r *http.Request) {
	var req RowRequest
	if err := decodeBody(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, MutationResponse{OK: false, Error: err.Error()})
		return
	}
	path, full, ok := resolveBodyPath(w, req.Path)
	if !ok {
		return
	}
	table := strings.TrimSpace(req.Table)
	if table == "" {
		writeJSON(w, http.StatusBadRequest, MutationResponse{OK: false, Path: path, Error: "缺少 table"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()

	var (
		affected int64
		lastID   int64
		err      error
	)
	switch r.Method {
	case http.MethodPost:
		affected, lastID, err = InsertRow(ctx, full, table, req.Values)
	case http.MethodPut:
		affected, err = UpdateRow(ctx, full, table, req.Keys, req.Values)
	case http.MethodDelete:
		affected, err = DeleteRow(ctx, full, table, req.Keys)
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, MutationResponse{OK: false, Path: path, Table: table, Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, MutationResponse{
		OK:           true,
		Path:         path,
		Table:        table,
		Affected:     affected,
		LastInsertID: lastID,
	})
}

// QueryHandler POST /database/api/query — 执行一条 SQL。
func QueryHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var req QueryRequest
	if err := decodeBody(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, QueryAPIResponse{OK: false, Error: err.Error()})
		return
	}
	path, full, ok := resolveBodyPath(w, req.Path)
	if !ok {
		return
	}
	sqlText := strings.TrimSpace(req.SQL)
	if sqlText == "" {
		writeJSON(w, http.StatusBadRequest, QueryAPIResponse{OK: false, Path: path, Error: "SQL 不能为空"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	result, err := ExecuteQuery(ctx, full, sqlText)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, QueryAPIResponse{OK: false, Path: path, Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, QueryAPIResponse{OK: true, Path: path, Result: result})
}

// resolveRequestPath 读取 query 参数 path 并解析为数据库文件。
func resolveRequestPath(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	return resolveBodyPath(w, r.URL.Query().Get("path"))
}

// resolveBodyPath 解析路径并写入统一错误响应。
func resolveBodyPath(w http.ResponseWriter, rawPath string) (string, string, bool) {
	path := normalizeRel(rawPath)
	full, err := resolveDBPath(path)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "path": path, "error": err.Error()})
		return "", "", false
	}
	return path, full, true
}

// decodeBody 限制请求体大小并解析 JSON。
func decodeBody(w http.ResponseWriter, r *http.Request, target any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(target); err != nil {
		return fmt.Errorf("请求解析失败: %v", err)
	}
	return nil
}

// queryInt 读取整数 query 参数。
func queryInt(r *http.Request, name string) int {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return 0
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0
	}
	return value
}

// writeJSON 输出 JSON 响应。
func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// methodNotAllowed 统一 405 响应。
func methodNotAllowed(w http.ResponseWriter) {
	writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "不支持的请求方法"})
}

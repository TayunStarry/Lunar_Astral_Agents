package dbadmin

// handlers_test.go HTTP 端点契约：请求体字段、路径解析与响应结构。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRowsAndListHandlers(t *testing.T) {
	rel := newTestDatabase(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/database/api/list", ListHandler)
	mux.HandleFunc("/database/api/rows", RowsHandler)
	mux.HandleFunc("/database/api/query", QueryHandler)
	server := httptest.NewServer(mux)
	defer server.Close()

	// 列表端点
	resp, err := http.Get(server.URL + "/database/api/list")
	if err != nil {
		t.Fatalf("请求列表失败: %v", err)
	}
	var list DatabaseListResponse
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatalf("解析列表失败: %v", err)
	}
	resp.Body.Close()
	if !list.OK || len(list.Files) != 1 || list.Files[0].Path != rel {
		t.Fatalf("列表响应不符: %+v", list)
	}

	// 新增行
	body := `{"path":"database/db/test.db","table":"users","values":{"name":"月华","age":"18"}}`
	resp, err = http.Post(server.URL+"/database/api/rows", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("请求新增行失败: %v", err)
	}
	var created MutationResponse
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatalf("解析新增响应失败: %v", err)
	}
	resp.Body.Close()
	if !created.OK || created.Affected != 1 {
		t.Fatalf("新增响应不符: %+v", created)
	}

	// 分页读取
	resp, err = http.Get(server.URL + "/database/api/rows?path=database/db/test.db&table=users&offset=0&limit=10")
	if err != nil {
		t.Fatalf("请求行数据失败: %v", err)
	}
	var rows RowsResponse
	if err := json.NewDecoder(resp.Body).Decode(&rows); err != nil {
		t.Fatalf("解析行数据失败: %v", err)
	}
	resp.Body.Close()
	if !rows.OK || rows.Result.Total != 1 || len(rows.Result.Keys) != 1 {
		t.Fatalf("行数据响应不符: %+v", rows)
	}

	// 写 SQL
	queryBody := `{"path":"database/db/test.db","sql":"UPDATE users SET name = '琉璃' WHERE id = 1"}`
	resp, err = http.Post(server.URL+"/database/api/query", "application/json", strings.NewReader(queryBody))
	if err != nil {
		t.Fatalf("请求写 SQL 失败: %v", err)
	}
	var query QueryAPIResponse
	if err := json.NewDecoder(resp.Body).Decode(&query); err != nil {
		t.Fatalf("解析写 SQL 响应失败: %v", err)
	}
	resp.Body.Close()
	if !query.OK || query.Result.Kind != queryKindWrite || query.Result.Affected != 1 {
		t.Fatalf("写 SQL 响应不符: %+v", query)
	}
}

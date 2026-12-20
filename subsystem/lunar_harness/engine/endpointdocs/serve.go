// Package endpointdocs 为 LunarHarness 提供「自述文档端点」实现。
//
// 编译时由 build.ps1 调用本模块 cmd/endpointdocs，基于源码中的
// SystemEndpoints 注册表生成 OpenAPI 结构的 endpoint_docs.gen.json
// （paths：路径 → 方法 → 操作），再通过 go:embed 嵌入可执行文件并经
// /api-docs 端点对外提供（默认 JSON，?format=html 可视化），
// 保证自述文档始终与服务器实际端点一致（端点增删后重新编译即自动更新）。
package endpointdocs

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
)

// Handler 返回自述文档端点处理函数：
// GET 默认返回编译时生成的 JSON 文档，?format=html 返回可视化页面
func Handler(docsJSON []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Query().Get("format") == "html" {
			renderHTML(w, docsJSON)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(docsJSON)
	}
}

// pathRow HTML 页面中一行的展示数据（每个路径一行）
type pathRow struct {
	Path    string
	Labels  []string // 方法标签（保留原始方法串，如 ANY / GET/POST/DELETE / WS）
	Summary string
	Handler string
}

// docsPageData 可视化页面模板数据
type docsPageData struct {
	Doc  *Document
	Rows []pathRow
}

// methodClass 把方法标签映射为 CSS 类名（组合方法如 GET/POST/DELETE 取首段归入对应色系）
func methodClass(label string) string {
	name := strings.SplitN(label, "/", 2)[0]
	switch name {
	case "GET", "POST", "DELETE", "PUT", "ANY", "WS", "HEAD", "PATCH":
		return "m-" + name
	default:
		return "m-OTHER"
	}
}

// renderHTML 解析编译时生成的 OpenAPI 文档并渲染可视化页面
func renderHTML(w http.ResponseWriter, docsJSON []byte) {
	var doc Document
	if err := json.Unmarshal(docsJSON, &doc); err != nil {
		http.Error(w, "自述文档数据损坏（编译时生成失败或被篡改）: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// 响应头已写出，模板执行失败无法再改变状态码，忽略错误
	_ = docsPageTemplate.Execute(w, docsPageData{Doc: &doc, Rows: buildPathRows(&doc)})
}

// buildPathRows 把 paths 映射整理为按路径排序、每路径一行的展示数据；
// 同一路径的多个操作折叠为一行，方法标签去重（如 ANY 展开的 7 个操作共享一个 ANY 标签）
func buildPathRows(doc *Document) []pathRow {
	paths := make([]string, 0, len(doc.Paths))
	for path := range doc.Paths {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	rows := make([]pathRow, 0, len(paths))
	for _, path := range paths {
		item := doc.Paths[path]
		row := pathRow{Path: path}
		seen := map[string]bool{}
		for _, key := range displayMethodOrder {
			operation, ok := item[key]
			if !ok {
				continue
			}
			if row.Summary == "" {
				row.Summary = operation.Summary
				row.Handler = operation.XHandler
			}
			label := operation.XMethod
			if label == "" {
				label = strings.ToUpper(key)
			}
			if !seen[label] {
				seen[label] = true
				row.Labels = append(row.Labels, label)
			}
		}
		rows = append(rows, row)
	}
	return rows
}

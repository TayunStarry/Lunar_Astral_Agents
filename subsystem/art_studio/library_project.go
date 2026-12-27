package main

// library_project.go：项目级资源库能力网关。
//
// 创作画廊（multimedia 分类）由本应用直接扫描磁盘；项目级资源树、仿 Git 变更记录、
// 文件操作、压缩包只读浏览与运行脚本读取复用 Lunar_Harness 的资源库接口，统一经
// 本应用 /api/library/project/* 暴露，前端仍然只访问本应用同源 API。

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

func (a *App) registerProjectLibraryRoutes(mux *http.ServeMux) {
	read := map[string]string{
		"/api/library/project/tree":    "/library/api/tree",
		"/api/library/project/edits":   "/library/api/edits",
		"/api/library/project/history": "/library/api/history",
		"/api/library/project/changes": "/library/api/changes",
		"/api/library/project/meta":    "/library/api/meta",
		"/api/library/project/archive": "/library/api/archive",
	}
	for local, target := range read {
		target := target
		mux.HandleFunc(local, func(w http.ResponseWriter, r *http.Request) {
			a.proxyProjectJSON(w, r, http.MethodGet, target)
		})
	}
	write := map[string]string{
		"/api/library/project/rename": "/library/api/rename",
		"/api/library/project/move":   "/library/api/move",
		"/api/library/project/delete": "/library/api/delete",
	}
	for local, target := range write {
		target := target
		mux.HandleFunc(local, func(w http.ResponseWriter, r *http.Request) {
			a.proxyProjectJSON(w, r, http.MethodPost, target)
		})
	}
	mux.HandleFunc("/api/library/project/file/", a.handleProjectFile)
}

// ensureProjectUpstream 确认 Lunar_Harness 资源库接口在线；宿主未运行时直接返回明确提示，不拉起进程。
func (a *App) ensureProjectUpstream(ctx context.Context) error {
	return a.Upstream.Ensure(ctx)
}

func (a *App) proxyProjectJSON(w http.ResponseWriter, r *http.Request, method, upstreamPath string) {
	if r.Method != method {
		writeJSONError(w, http.StatusMethodNotAllowed, fmt.Sprintf("只支持 %s", method))
		return
	}
	if err := a.ensureProjectUpstream(r.Context()); err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Lunar_Harness 资源库服务尚未就绪："+err.Error())
		return
	}
	var body io.Reader
	if method == http.MethodPost {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "读取请求体失败")
			return
		}
		body = bytes.NewReader(raw)
	}
	target := a.Upstream.BaseURL() + upstreamPath
	if method == http.MethodGet && r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	req, err := http.NewRequestWithContext(r.Context(), method, target, body)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "构造资源库请求失败："+err.Error())
		return
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{Timeout: 45 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "Lunar_Harness 资源库接口不可用："+err.Error())
		return
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "读取 Lunar_Harness 资源库响应失败："+err.Error())
		return
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/json; charset=utf-8"
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(payload)
}

// handleProjectFile 代理读取资源库任意文件（支持 Range，供图片 / 音频 / 视频 / 脚本沙箱使用）。
func (a *App) handleProjectFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 GET")
		return
	}
	const prefix = "/api/library/project/file/"
	escaped := strings.TrimPrefix(r.URL.EscapedPath(), prefix)
	if escaped == "" || escaped == r.URL.EscapedPath() {
		writeJSONError(w, http.StatusBadRequest, "缺少文件路径")
		return
	}
	if hasParentPathSegment(escaped) {
		writeJSONError(w, http.StatusForbidden, "访问被拒绝")
		return
	}
	if err := a.ensureProjectUpstream(r.Context()); err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Lunar_Harness 资源库服务尚未就绪："+err.Error())
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, a.Upstream.BaseURL()+"/file/read/"+escaped, nil)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "构造文件请求失败："+err.Error())
		return
	}
	if rangeHeader := r.Header.Get("Range"); rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "读取资源文件失败："+err.Error())
		return
	}
	defer resp.Body.Close()
	for _, name := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified"} {
		if v := resp.Header.Get(name); v != "" {
			w.Header().Set(name, v)
		}
	}
	if resp.Header.Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	w.WriteHeader(resp.StatusCode)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.Copy(w, resp.Body)
}

func hasParentPathSegment(escaped string) bool {
	for _, seg := range strings.FieldsFunc(escaped, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." || seg == "%2e%2e" || seg == "%2E%2E" {
			return true
		}
	}
	return false
}

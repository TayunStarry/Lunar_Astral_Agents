package main

// ==== 本地界面服务 ====
//
// 只监听 127.0.0.1 随机端口；每次启动生成一次性令牌：
//   - 打开首页必须带 ?t=<token>，成功后写入 SameSite=Strict 的会话 Cookie
//   - 所有 /api/ 请求额外要求 X-Lunar-Token 头（防跨站伪造）
//   - 静态资源与背景图要求 Cookie

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"LunarSubsystem/AssetsEmbed"
)

var (
	webFS     fs.FS
	indexHTML string
)

func initWeb() error {
	webFS = assets_embed.VersionManagerWebFS()
	data, err := fs.ReadFile(webFS, "index.html")
	if err != nil {
		return err
	}
	indexHTML = string(data)
	return nil
}

func startServer(app *App) (string, *http.Server, error) {
	if webFS == nil {
		if err := initWeb(); err != nil {
			return "", nil, err
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	app.mu.Lock()
	app.port = port
	app.mu.Unlock()

	mux := http.NewServeMux()
	app.routes(mux)
	srv := &http.Server{
		Handler:           app.security(mux),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			logf("[ERROR] 界面服务退出: %v", err)
		}
	}()
	url := fmt.Sprintf("http://127.0.0.1:%d/?t=%s", port, app.sessionToken())
	return url, srv, nil
}

func (a *App) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /", a.handleIndex)
	mux.Handle("GET /assets/", a.staticHandler())
	mux.Handle("GET /licenses/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
		http.StripPrefix("/licenses/", http.FileServer(http.FS(assets_embed.LicensesFS()))).ServeHTTP(w, r)
	}))
	mux.HandleFunc("GET /backgrounds/preset/{name}", a.handlePresetBackground)
	mux.HandleFunc("GET /backgrounds/custom/{name}", a.handleCustomBackground)

	mux.HandleFunc("GET /api/bootstrap", a.handleBootstrap)
	mux.HandleFunc("GET /api/job", a.handleJob)

	mux.HandleFunc("POST /api/update/check", a.handleUpdateCheck)
	mux.HandleFunc("POST /api/update/install", a.handleUpdateInstall)

	mux.HandleFunc("GET /api/build/meta", a.handleBuildMeta)
	mux.HandleFunc("GET /api/tree", a.handleTree)
	mux.HandleFunc("POST /api/build/preview", a.handleBuildPreview)
	mux.HandleFunc("POST /api/build", a.handleBuild)
	mux.HandleFunc("GET /api/build/history", a.handleBuildHistory)
	mux.HandleFunc("POST /api/publish", a.handlePublish)

	mux.HandleFunc("GET /api/models", a.handleModels)
	mux.HandleFunc("POST /api/models/download", a.handleModelDownload)
	mux.HandleFunc("POST /api/models/reveal", a.handleModelReveal)

	mux.HandleFunc("GET /api/licenses", a.handleLicenses)
	mux.HandleFunc("GET /api/licenses/{name}", a.handleLicenseContent)

	mux.HandleFunc("GET /api/settings", a.handleSettingsGet)
	mux.HandleFunc("POST /api/settings", a.handleSettingsSave)
	mux.HandleFunc("POST /api/settings/verify", a.handleSettingsVerify)

	mux.HandleFunc("GET /api/appearance", a.handleAppearanceGet)
	mux.HandleFunc("POST /api/appearance", a.handleAppearanceSave)
	mux.HandleFunc("POST /api/appearance/background", a.handleBackgroundUpload)

	mux.HandleFunc("POST /api/app/reveal", a.handleReveal)
	mux.HandleFunc("POST /api/app/quit", a.handleQuit)
}

func (a *App) origin() string {
	a.mu.Lock()
	port := a.port
	a.mu.Unlock()
	return fmt.Sprintf("http://127.0.0.1:%d", port)
}

func (a *App) hostOK(host string) bool {
	a.mu.Lock()
	port := a.port
	a.mu.Unlock()
	return host == fmt.Sprintf("127.0.0.1:%d", port)
}

func (a *App) cookieOK(r *http.Request) bool {
	c, err := r.Cookie("lunar_lvm")
	return err == nil && c.Value == a.sessionToken()
}

func (a *App) security(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		if !a.hostOK(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != a.origin() {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if r.Header.Get("X-Lunar-Token") != a.sessionToken() {
				writeError(w, http.StatusUnauthorized, "会话已失效，请重新打开版本管理器")
				return
			}
		} else if r.URL.Path != "/" && !a.cookieOK(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	token := r.URL.Query().Get("t")
	if token != a.sessionToken() && !a.cookieOK(r) {
		http.Error(w, "请从版本管理器窗口打开界面", http.StatusForbidden)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "lunar_lvm",
		Value:    a.sessionToken(),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'")
	_, _ = w.Write([]byte(strings.ReplaceAll(indexHTML, "{{TOKEN}}", a.sessionToken())))
}

func (a *App) staticHandler() http.Handler {
	fileServer := http.FileServer(http.FS(webFS))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		fileServer.ServeHTTP(w, r)
	})
}

func (a *App) handlePresetBackground(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	for _, p := range backgroundPresets {
		if p.File == name {
			data, err := assets_embed.VersionManagerBackground(name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			contentType := "application/octet-stream"
			switch strings.ToLower(filepath.Ext(name)) {
			case ".svg":
				contentType = "image/svg+xml"
			case ".webp":
				contentType = "image/webp"
			case ".png":
				contentType = "image/png"
			case ".jpg", ".jpeg":
				contentType = "image/jpeg"
			case ".gif":
				contentType = "image/gif"
			}
			w.Header().Set("Content-Type", contentType)
			w.Header().Set("Cache-Control", "public, max-age=86400")
			_, _ = w.Write(data)
			return
		}
	}
	http.NotFound(w, r)
}

func (a *App) handleCustomBackground(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !safeBackgroundName(name) {
		http.NotFound(w, r)
		return
	}
	f, err := http.Dir(backgroundsDir(a.root)).Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeContent(w, r, name, info.ModTime(), f)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func decodeJSON(r *http.Request, v any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 2<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

package main

// ==== 应用状态 ====

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"path/filepath"
	"sync"
	"time"
)

type App struct {
	root       string
	cfg        *ManagerConfig
	wasRunning bool

	catalog *ModelCatalog
	jobs    *JobManager

	mu       sync.Mutex
	cfgMu    sync.Mutex
	token    string
	port     int
	server   *http.Server
	quitCh   chan struct{}
	quitOnce sync.Once
	relaunch bool
}

func newApp(root string, cfg *ManagerConfig, wasRunning bool) (*App, error) {
	cat, err := loadModelCatalog()
	if err != nil {
		return nil, err
	}
	app := &App{
		root:       root,
		cfg:        cfg,
		wasRunning: wasRunning,
		catalog:    cat,
		jobs:       NewJobManager(),
		token:      randomToken(),
		quitCh:     make(chan struct{}),
		relaunch:   false,
	}
	return app, nil
}

func randomToken() string {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return time.Now().Format("20060102150405.000000000")
	}
	return hex.EncodeToString(buf)
}

func (a *App) sessionToken() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.token
}

func (a *App) pathOf(rel string) string {
	if rel == "" {
		return a.root
	}
	return filepath.Join(a.root, filepath.FromSlash(rel))
}

func (a *App) quit(relaunch bool) {
	a.mu.Lock()
	a.relaunch = relaunch
	a.mu.Unlock()
	a.quitOnce.Do(func() { close(a.quitCh) })
}

func (a *App) relaunchRequested() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.relaunch
}

func (a *App) getAppearance() Appearance {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	return a.cfg.Appearance
}

func (a *App) setAppearance(next Appearance) error {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	normalized := normalizeAppearance(a.root, next)
	old := a.cfg.Appearance
	a.cfg.Appearance = normalized
	if err := saveManagerConfig(a.root, a.cfg); err != nil {
		a.cfg.Appearance = old
		return err
	}
	return nil
}

func (a *App) shutdown() {
	a.mu.Lock()
	srv := a.server
	a.mu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
}

// reveal 在系统文件管理器中打开目录或选中文件。
func (a *App) reveal(rel string) error {
	return revealPath(a.pathOf(rel))
}

func (a *App) revealAbsolute(path string) error {
	return revealPath(path)
}

package main

// ==== 基础接口：启动数据 / 任务 / 外观 / 退出 ====

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
)

func (a *App) channelsDTO() []channelDTO {
	out := make([]channelDTO, 0, len(a.cfg.Channels))
	for _, ch := range a.cfg.Channels {
		out = append(out, channelDTO{ID: ch.ID, Name: ch.Name})
	}
	return out
}

func (a *App) appearanceDTO() appearanceDTO {
	ap := a.getAppearance()
	return appearanceDTO{
		Theme: ap.Theme, Background: ap.Background,
		BackgroundURL: backgroundURL(a.root, ap), Presets: backgroundPresets,
		OnboardingDone: ap.OnboardingDone,
	}
}

func (a *App) pathsDTO() pathsDTO {
	p := a.cfg.Paths
	return pathsDTO{
		Root: a.root, Program: p.Exe, Manager: p.Manager, Engine: p.EngineDir,
		Docs: p.DocsDir, Models: p.ModelsDir, Output: p.OutputDir,
		Download: relativeTo(a.root, downloadRoot(a.root)),
	}
}

func (a *App) handleBootstrap(w http.ResponseWriter, r *http.Request) {
	ch := a.cfg.effectiveChannel()
	cur := currentAppVersion(a.root)
	var builds, fulls, installed int
	if led, err := loadLedger(a.root); err == nil {
		builds = len(led.Builds)
		fulls = len(fullBuilds(led))
	}
	if st, _ := readState(a.root); st != nil {
		installed = len(st.Components)
	}
	ready, total := a.modelsReadyCount()
	writeJSON(w, http.StatusOK, bootstrapDTO{
		App: appInfoDTO{
			Version: cur, Display: displayVersion(cur), Channel: ch.ID, ChannelName: ch.Name,
			Root: a.root, WasRunning: a.wasRunning,
		},
		Channels:   a.channelsDTO(),
		Appearance: a.appearanceDTO(),
		Counts: countsDTO{
			Builds: builds, ModelsReady: ready, ModelsTotal: total,
			FullBuilds: fulls, InstalledPkg: installed,
		},
		Paths: a.pathsDTO(),
		Job:   a.jobs.Snapshot(),
	})
}

func (a *App) handleJob(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"job": a.jobs.Snapshot()})
}

func (a *App) handleAppearanceGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, a.appearanceDTO())
}

type appearanceRequest struct {
	Theme          string `json:"theme"`
	Background     string `json:"background"`
	OnboardingDone *bool  `json:"onboardingDone,omitempty"`
}

func (a *App) handleAppearanceSave(w http.ResponseWriter, r *http.Request) {
	var req appearanceRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "外观参数无效: "+err.Error())
		return
	}
	ap := a.getAppearance()
	if req.Theme != "" {
		if req.Theme != "system" && req.Theme != "light" && req.Theme != "dark" {
			writeError(w, http.StatusBadRequest, "未知主题")
			return
		}
		ap.Theme = req.Theme
	}
	if req.Background != "" {
		if !validBackground(a.root, req.Background) {
			writeError(w, http.StatusBadRequest, "背景不存在或已被移除")
			return
		}
		ap.Background = req.Background
	}
	if req.OnboardingDone != nil {
		ap.OnboardingDone = *req.OnboardingDone
	}
	if err := a.setAppearance(ap); err != nil {
		writeError(w, http.StatusInternalServerError, "保存外观失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, a.appearanceDTO())
}

func (a *App) handleBackgroundUpload(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(26 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "读取图片失败: "+err.Error())
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "没有收到图片文件")
		return
	}
	defer file.Close()
	value, err := saveUploadedBackground(a.root, header)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ap := a.getAppearance()
	ap.Background = value
	if err := a.setAppearance(ap); err != nil {
		writeError(w, http.StatusInternalServerError, "保存背景失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, a.appearanceDTO())
}

type revealRequest struct {
	Target string `json:"target"`
}

func (a *App) handleReveal(w http.ResponseWriter, r *http.Request) {
	var req revealRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "参数无效")
		return
	}
	var rel string
	switch req.Target {
	case "root":
		rel = "."
	case "output":
		rel = a.cfg.Paths.OutputDir
	case "models":
		rel = a.cfg.Paths.ModelsDir
	case "engine":
		rel = a.cfg.Paths.EngineDir
	case "docs":
		rel = a.cfg.Paths.DocsDir
	case "download":
		rel = relativeTo(a.root, downloadRoot(a.root))
	default:
		writeError(w, http.StatusBadRequest, "未知的目录")
		return
	}
	path := filepath.Join(a.root, filepath.FromSlash(rel))
	if err := ensureDir(path); err != nil {
		writeError(w, http.StatusBadRequest, "目录不可用: "+err.Error())
		return
	}
	if err := a.revealAbsolute(path); err != nil {
		writeError(w, http.StatusInternalServerError, "打开目录失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type quitRequest struct {
	Relaunch *bool `json:"relaunch,omitempty"`
}

func (a *App) handleQuit(w http.ResponseWriter, r *http.Request) {
	relaunch := false
	if r.ContentLength > 0 {
		var req quitRequest
		if err := decodeJSON(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "参数无效")
			return
		}
		if req.Relaunch != nil {
			relaunch = *req.Relaunch
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	a.quit(relaunch)
}

func (a *App) mainProgramPath() string {
	return filepath.Join(a.root, filepath.FromSlash(a.cfg.Paths.Exe))
}

func (a *App) mainProgramExists() bool {
	info, err := os.Stat(a.mainProgramPath())
	return err == nil && !info.IsDir()
}

func (a *App) humanPath(rel string) string {
	if rel == "" {
		return a.root
	}
	return fmt.Sprintf("%s (%s)", filepath.Base(filepath.FromSlash(rel)), rel)
}

package main

// ==== 设置接口 ====

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"time"
)

func (a *App) settingsDTO() settingsDTO {
	repo := repoDTO{}
	if a.cfg.Repo != nil {
		repo.Owner = a.cfg.Repo.Owner
		repo.Repo = a.cfg.Repo.Repo
		repo.Branch = a.cfg.Repo.Branch
	}
	return settingsDTO{
		Channel: a.cfg.Channel, Channels: a.channelsDTO(), Repo: repo,
		Storage: storageDTO{
			VolumeMB: a.cfg.Storage.VolumeMB, QuotaMB: a.cfg.Storage.QuotaMB,
			KeepVersions: a.cfg.Storage.KeepVersions,
		},
		Paths:                     a.pathsDTO(),
		TokenConfigured:           a.cfg.token() != "",
		ModelScopeTokenConfigured: a.cfg.modelscopeToken() != "",
	}
}

func (a *App) handleSettingsGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, a.settingsDTO())
}

type settingsRequest struct {
	Channel string `json:"channel"`
	Repo    *struct {
		Owner  string `json:"owner"`
		Repo   string `json:"repo"`
		Branch string `json:"branch"`
	} `json:"repo"`
	Storage *struct {
		VolumeMB     int `json:"volumeMB"`
		QuotaMB      int `json:"quotaMB"`
		KeepVersions int `json:"keepVersions"`
	} `json:"storage"`
	Token           *string `json:"token,omitempty"`
	ModelScopeToken *string `json:"modelscopeToken,omitempty"`
}

var repoNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func (a *App) handleSettingsSave(w http.ResponseWriter, r *http.Request) {
	var req settingsRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "参数无效: "+err.Error())
		return
	}
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	if req.Channel != "" {
		if a.cfg.channelByID(req.Channel) == nil {
			writeError(w, http.StatusBadRequest, "未知通道")
			return
		}
		a.cfg.Channel = req.Channel
	}
	if req.Repo != nil {
		owner := strings.TrimSpace(req.Repo.Owner)
		repo := strings.TrimSpace(req.Repo.Repo)
		branch := strings.TrimSpace(req.Repo.Branch)
		if !repoNamePattern.MatchString(owner) || !repoNamePattern.MatchString(repo) {
			writeError(w, http.StatusBadRequest, "仓库 owner / repo 只能包含字母、数字、下划线、点和短横线")
			return
		}
		if branch == "" || strings.ContainsAny(branch, " \t\r\n") {
			writeError(w, http.StatusBadRequest, "分支名不能为空且不能包含空白")
			return
		}
		a.cfg.Repo.Owner = owner
		a.cfg.Repo.Repo = repo
		a.cfg.Repo.Branch = branch
	}
	if req.Storage != nil {
		if req.Storage.VolumeMB < 8 || req.Storage.VolumeMB > 95 {
			writeError(w, http.StatusBadRequest, "分卷大小需在 8–95 MB 之间（Gitee 单附件上限 100 MB）")
			return
		}
		if req.Storage.QuotaMB < 0 || req.Storage.QuotaMB > 102400 {
			writeError(w, http.StatusBadRequest, "配额需在 0–102400 MB 之间")
			return
		}
		if req.Storage.KeepVersions < 1 || req.Storage.KeepVersions > 100 {
			writeError(w, http.StatusBadRequest, "保留版本数需在 1–100 之间")
			return
		}
		a.cfg.Storage.VolumeMB = req.Storage.VolumeMB
		a.cfg.Storage.QuotaMB = req.Storage.QuotaMB
		a.cfg.Storage.KeepVersions = req.Storage.KeepVersions
	}
	if req.Token != nil {
		a.cfg.Repo.Token = strings.TrimSpace(*req.Token)
	}
	if req.ModelScopeToken != nil {
		if a.cfg.ModelScope == nil {
			a.cfg.ModelScope = &ModelScopeConfig{}
		}
		a.cfg.ModelScope.Token = strings.TrimSpace(*req.ModelScopeToken)
	}
	if err := saveManagerConfig(a.root, a.cfg); err != nil {
		writeError(w, http.StatusInternalServerError, "保存配置失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, a.settingsDTO())
}

func (a *App) handleSettingsVerify(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	info, err := preflightToken(ctx, a.cfg)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "message": err.Error()})
		return
	}
	used, qerr := giteeQuotaUsedBytes(ctx, a.cfg)
	quota := int64(a.cfg.Storage.QuotaMB) * 1024 * 1024
	message := "仓库连接正常，令牌有推送权限"
	if qerr != nil {
		message += "；暂未读到仓库配额"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "message": message, "repo": info.FullName,
		"usedBytes": used, "quotaBytes": quota,
	})
}

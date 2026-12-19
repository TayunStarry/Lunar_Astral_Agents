package main

// ==== 模型库接口 ====

import (
	"context"
	"net/http"
	"path/filepath"
	"time"
)

func (a *App) handleModels(w http.ResponseWriter, r *http.Request) {
	resolved := a.resolveModels()
	list := make([]ModelDTO, 0, len(resolved))
	for i := range resolved {
		list = append(list, resolved[i].toDTO())
	}
	writeJSON(w, http.StatusOK, modelListDTO{
		Source: a.catalog.Source, Homepage: a.catalog.Homepage,
		Slots: modelSlotsFrom(list), Models: list,
	})
}

type modelRequest struct {
	ID string `json:"id"`
}

func (a *App) resolvedModelByID(id string) *resolvedModel {
	resolved := a.resolveModels()
	for i := range resolved {
		if resolved[i].dto.ID == id {
			return &resolved[i]
		}
	}
	return nil
}

func (a *App) handleModelDownload(w http.ResponseWriter, r *http.Request) {
	var req modelRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "参数无效")
		return
	}
	rm := a.resolvedModelByID(req.ID)
	if rm == nil {
		writeError(w, http.StatusNotFound, "模型不存在")
		return
	}
	if rm.dto.Installed {
		writeError(w, http.StatusBadRequest, "该模型已经全部就绪")
		return
	}
	entry := rm.downloadEntry()
	if entry == nil || len(entry.Files) == 0 {
		if rm.dto.External {
			writeError(w, http.StatusBadRequest, "这是外部位置模型，请按配置路径自行放置文件")
		} else {
			writeError(w, http.StatusBadRequest, "该模型缺少在线下载来源，请将本地文件放到配置指定的位置")
		}
		return
	}
	name := rm.dto.Name
	job, err := a.jobs.Start("model", "下载 "+name, func(rep *Reporter) (any, error) {
		rep.Detail(entry.ID)
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Hour)
		defer cancel()
		if err := downloadModelEntry(ctx, a.cfg, a.root, entry, func(p Progress) { rep.Progress(p) }); err != nil {
			return nil, err
		}
		return map[string]any{"id": entry.ID, "name": name, "dir": rm.dto.TargetDir}, nil
	})
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
}

func (a *App) handleModelReveal(w http.ResponseWriter, r *http.Request) {
	var req modelRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "参数无效")
		return
	}
	rm := a.resolvedModelByID(req.ID)
	if rm == nil {
		writeError(w, http.StatusNotFound, "模型不存在")
		return
	}
	dir := ""
	if rm.dto.External && len(rm.files) > 0 {
		dir = filepath.Dir(rm.files[0].abs)
	} else if rm.dto.TargetDir != "" {
		dir = filepath.Join(a.root, filepath.FromSlash(rm.dto.TargetDir))
	}
	if dir == "" {
		dir = a.pathOf(a.cfg.Paths.ModelsDir)
	}
	if err := ensureDir(dir); err != nil {
		writeError(w, http.StatusInternalServerError, "目录不可用: "+err.Error())
		return
	}
	if err := a.revealAbsolute(dir); err != nil {
		writeError(w, http.StatusInternalServerError, "打开目录失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

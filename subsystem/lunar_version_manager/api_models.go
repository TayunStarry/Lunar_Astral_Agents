package main

// ==== 模型库接口 ====

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"time"
)

func (a *App) handleModels(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	a.refreshCloudMeta(ctx, false)
	cancel()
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
	// 下载前刷新云端哈希，避免内嵌链接表过期导致误判或校验失败。
	cloudCtx, cancelCloud := context.WithTimeout(r.Context(), 10*time.Second)
	a.refreshCloudMeta(cloudCtx, true)
	cancelCloud()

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
	title := "下载 " + name
	if rm.dto.Updatable {
		title = "更新 " + name
	}
	needMainProgram := rm.dto.Slot == "runtime" && !a.mainProgramExists()
	job, err := a.jobs.Start("model", title, func(rep *Reporter) (any, error) {
		rep.Detail(entry.ID)
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Hour)
		defer cancel()
		percentBase := 0
		if needMainProgram {
			rep.Progress(Progress{Phase: "main", Percent: 0, Message: "未检测到主程序，先下载主程序安装包"})
			if err := a.downloadLatestInstallPackage(ctx, rep, 0, 25); err != nil {
				return nil, fmt.Errorf("自动先下载主程序安装包失败: %w", err)
			}
			percentBase = 25
		}
		span := 100 - percentBase
		report := func(p Progress) {
			rep.Progress(Progress{Phase: p.Phase, Percent: percentBase + p.Percent*span/100, Message: p.Message})
		}
		if err := downloadModelEntry(ctx, a.cfg, a.root, entry, report); err != nil {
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

// downloadLatestInstallPackage 自动下载仓库中最新发布的主程序安装包到本地下载目录。
func (a *App) downloadLatestInstallPackage(ctx context.Context, rep *Reporter, percentBase, percentSpan int) error {
	releases, _, problem := a.releaseList(ctx)
	if problem != "" && len(releases) == 0 {
		return fmt.Errorf("%s", problem)
	}
	rows := buildUpdateRows(releases)
	var target *UpdateRow
	for i := range rows {
		if rows[i].Package.Kind == "install" {
			target = &rows[i]
			break
		}
	}
	if target == nil {
		return fmt.Errorf("仓库中没有可用的主程序安装包")
	}
	version := target.Package.VersionOf(target.Release)
	if rep != nil {
		rep.Progress(Progress{Phase: "main", Percent: percentBase, Message: "正在下载主程序安装包 " + version})
	}
	_, err := downloadPackage(ctx, a.cfg, a.root, target.Release, target.Package, func(tp TransferProgress) {
		if rep == nil {
			return
		}
		pct := percentBase
		if percentSpan > 0 {
			pct = percentBase + tp.Percent*percentSpan/100
		}
		msg := tp.Message
		if msg == "" {
			msg = "正在下载主程序安装包 " + version
		} else {
			msg = "主程序安装包 " + version + " · " + msg
		}
		rep.Progress(Progress{Phase: "main", Percent: pct, Message: msg})
	})
	return err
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

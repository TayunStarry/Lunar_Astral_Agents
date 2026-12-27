package main

// ==== 在线更新接口 ====

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

func (a *App) releaseList(ctx context.Context) ([]*UpdateRelease, bool, string) {
	ch := a.cfg.effectiveChannel()
	releases, err := fetchReleases(ctx, a.cfg, ch)
	if err == nil {
		saveReleaseCache(a.root, ch.ID, releases)
		return releases, false, ""
	}
	logf("[WARN] 在线读取发布失败，尝试本地缓存: %v", err)
	cached, at, cerr := loadReleaseCache(a.root, ch.ID)
	if cerr != nil {
		return nil, false, fmt.Sprintf("无法连接更新仓库：%v", err)
	}
	problem := fmt.Sprintf("当前无法连接更新仓库，显示的是 %s 的缓存结果", at.Local().Format("2006-01-02 15:04"))
	return cached, true, problem
}

func (a *App) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Refresh bool `json:"refresh"`
	}
	if r.ContentLength > 0 {
		_ = decodeJSON(r, &req)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 75*time.Second)
	defer cancel()
	releases, cached, problem := a.releaseList(ctx)
	ch := a.cfg.effectiveChannel()
	cur := currentAppVersion(a.root)
	rows := buildUpdateRows(releases)
	pkgs := make([]updatePackageDTO, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		p := row.Package
		version := p.VersionOf(row.Release)
		pkgs = append(pkgs, updatePackageDTO{
			Version: version, Kind: p.Kind, KindLabel: kindLabel(p.Kind), Channel: ch.ID,
			Files: p.Files, Bytes: p.Bytes, Volumes: len(p.Volumes),
			PublishedAt: row.Release.PublishedAtText(),
			Relation:    VersionRelation(cur, version), RelationLabel: relationLabel(VersionRelation(cur, version)),
			Downloaded:         a.packageDownloaded(row.Release, p),
			RequiresAppVersion: p.RequiresAppVersion,
			LocalOnly:          a.cfg.isLocalOnly(p.Kind),
		})
	}
	fetchedAt := time.Now().Format(time.RFC3339)
	if cached {
		if _, at, err := loadReleaseCache(a.root, ch.ID); err == nil && !at.IsZero() {
			fetchedAt = at.Format(time.RFC3339)
		}
	}
	writeJSON(w, http.StatusOK, updateListDTO{
		Channel: ch.ID, ChannelName: ch.Name, Current: cur,
		FetchedAt: fetchedAt, Cached: cached, Problem: problem, Packages: pkgs,
	})
}

func (a *App) packageDownloaded(rel *UpdateRelease, p *PackageInfo) bool {
	if rel == nil || p == nil {
		return false
	}
	dir := filepath.Join(downloadRoot(a.root), p.VersionOf(rel), p.Kind)
	for _, v := range p.Volumes {
		path := filepath.Join(dir, v.Name)
		if fileSize(path) != v.Size {
			return false
		}
	}
	if len(p.Volumes) == 0 {
		return false
	}
	// 清单与分卷同目录分发；缺少清单时不能算作「已下载」，否则「仅下载」后安装会失败。
	if p.ManifestAsset != "" {
		mp := filepath.Join(dir, filepath.Base(p.ManifestAsset))
		if info, err := os.Stat(mp); err != nil || info.IsDir() || info.Size() == 0 {
			return false
		}
	}
	return true
}

type installRequest struct {
	Version      string `json:"version"`
	Kind         string `json:"kind"`
	DownloadOnly bool   `json:"downloadOnly"`
}

func (a *App) handleUpdateInstall(w http.ResponseWriter, r *http.Request) {
	var req installRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "参数无效: "+err.Error())
		return
	}
	if req.Version == "" || req.Kind == "" {
		writeError(w, http.StatusBadRequest, "缺少版本或包类型")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Hour)
	releases, _, problem := a.releaseList(ctx)
	if problem != "" && len(releases) == 0 {
		cancel()
		writeError(w, http.StatusBadGateway, problem)
		return
	}
	rows := buildUpdateRows(releases)
	var target *UpdateRow
	for i := range rows {
		row := &rows[i]
		if row.Package.VersionOf(row.Release) == req.Version && row.Package.Kind == req.Kind {
			target = row
			break
		}
	}
	if target == nil {
		cancel()
		writeError(w, http.StatusNotFound, "该版本包已不在仓库中，请重新检查更新")
		return
	}
	title := "安装" + kindLabel(req.Kind) + " " + req.Version
	if req.DownloadOnly {
		title = "下载" + kindLabel(req.Kind) + " " + req.Version
	}
	job, err := a.jobs.Start("update", title, func(rep *Reporter) (any, error) {
		defer cancel()
		if req.DownloadOnly {
			dir, err := downloadPackage(ctx, a.cfg, a.root, target.Release, target.Package, func(tp TransferProgress) {
				rep.Progress(Progress{Phase: "download", Percent: tp.Percent * 50 / 100, Message: tp.Message})
			})
			if err != nil {
				return nil, err
			}
			// 先下载主程序安装包，再按清单补齐尚未安装的推理引擎运行库；
			// 引擎已就绪（本地哈希与云端一致）时不会重复下载。
			if manifest, merr := readManifestFromDir(dir, target.Package.ManifestAsset); merr == nil && manifest.Install.RequiresRuntime {
				rlCtx, cancelRuntime := context.WithTimeout(context.Background(), time.Duration(a.cfg.DownloadTimeoutSecs)*time.Second)
				rep.Progress(Progress{Phase: "runtime", Percent: 50, Message: "主程序安装包已下载，检查推理引擎运行库"})
				err = ensureRuntimeEngine(rlCtx, a.cfg, a.root, func(p Progress) {
					rep.Progress(Progress{Phase: p.Phase, Percent: 50 + p.Percent*50/100, Message: p.Message})
				})
				cancelRuntime()
				if err != nil {
					return nil, err
				}
			}
			return map[string]any{"dir": relativeTo(a.root, dir)}, nil
		}
		err := installFromRelease(ctx, a.cfg, a.root, target.Release, target.Package, func(p Progress) {
			percent := 80 + p.Percent*20/100
			rep.Progress(Progress{Phase: p.Phase, Percent: percent, Message: p.Message})
		}, func(tp TransferProgress) {
			rep.Progress(Progress{Phase: "download", Percent: tp.Percent * 80 / 100, Message: tp.Message})
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"version": req.Version,
			"kind":    req.Kind,
			"current": currentAppVersion(a.root),
		}, nil
	})
	if err != nil {
		cancel()
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
}

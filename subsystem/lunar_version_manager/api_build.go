package main

// ==== 打包发布接口 ====

import (
	"context"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func presetPublishPolicy(id string) string {
	switch id {
	case "install", "update", "patch":
		return "gitee"
	case "diff":
		return "conditional"
	case "full":
		return "local"
	default:
		return "conditional"
	}
}

func (a *App) presetList() []presetDTO {
	out := make([]presetDTO, 0, len(presetOrder))
	for _, id := range presetOrder {
		recipe := a.cfg.recipeForPreset(id)
		normalizeRecipe(recipe)
		if recipe.Items == nil {
			recipe.Items = []RecipeItem{}
		}
		out = append(out, presetDTO{
			ID: id, Label: presetLabel(id), Description: presetDescription(id),
			Mode: presetMode(id), Publish: presetPublishPolicy(id),
			Items: recipe.Items,
		})
	}
	return out
}

func (a *App) groupList() []groupDTO {
	out := make([]groupDTO, 0, len(groupOrder))
	for _, id := range groupOrder {
		out = append(out, groupDTO{ID: id, Label: groupLabel(id)})
	}
	return out
}

func (a *App) ledgerDTO(b *BuildResult) ledgerItemDTO {
	d := ledgerItemDTO{
		BuildID: b.BuildID, Kind: b.Kind, KindLabel: kindLabel(b.Kind), Version: b.Version,
		BaseVersion: b.BaseVersion, Bytes: b.Bytes, Files: b.Files, Volumes: len(b.Volumes),
		BuiltAt: b.BuiltAt, OutputDir: b.OutputDir, Storage: b.Storage,
	}
	if reason := a.cfg.uploadBlockReason(b); reason != "" {
		d.Uploadable = false
		d.UploadBlock = reason
	} else {
		d.Uploadable = true
	}
	return d
}

func (a *App) historyDTO(limit int) []ledgerItemDTO {
	led, err := loadLedger(a.root)
	if err != nil {
		return []ledgerItemDTO{}
	}
	builds := sortedBuilds(led)
	if limit > 0 && len(builds) > limit {
		builds = builds[:limit]
	}
	out := make([]ledgerItemDTO, 0, len(builds))
	for _, b := range builds {
		out = append(out, a.ledgerDTO(b))
	}
	return out
}

func (a *App) handleBuildMeta(w http.ResponseWriter, r *http.Request) {
	ch := a.cfg.effectiveChannel()
	led, _ := loadLedger(a.root)
	bases := make([]ledgerItemDTO, 0)
	updateBases := make([]ledgerItemDTO, 0)
	if led != nil {
		for _, b := range fullBuilds(led) {
			bases = append(bases, a.ledgerDTO(b))
		}
		for _, b := range appSnapshotBuilds(led) {
			updateBases = append(updateBases, a.ledgerDTO(b))
		}
	}
	hist := a.historyDTO(20)
	var last *ledgerItemDTO
	if len(hist) > 0 {
		v := hist[0]
		last = &v
	}
	writeJSON(w, http.StatusOK, buildMetaDTO{
		Presets: a.presetList(), Groups: a.groupList(), Bases: bases, UpdateBases: updateBases,
		SuggestedVersion: suggestVersion(a.root, ch), Channel: ch.ID, ChannelName: ch.Name,
		OutputDir: a.cfg.Paths.OutputDir, LastBuild: last,
		Policy:  buildPolicyDTO{LocalOnlyKinds: a.cfg.Online.LocalOnlyKinds, LocalOnlyOverMB: a.cfg.Online.LocalOnlyOverMB},
		History: hist,
	})
}

func (a *App) handleTree(w http.ResponseWriter, r *http.Request) {
	rel := strings.TrimSpace(r.URL.Query().Get("path"))
	if rel == "" {
		rel = "."
	}
	rel = filepath.ToSlash(filepath.Clean(rel))
	if rel == ".." || strings.HasPrefix(rel, "../") {
		writeError(w, http.StatusBadRequest, "路径无效")
		return
	}
	abs := a.root
	if rel != "." {
		var err error
		abs, err = safeJoin(a.root, rel)
		if err != nil {
			writeError(w, http.StatusBadRequest, "路径无效")
			return
		}
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		writeError(w, http.StatusBadRequest, "目录不存在")
		return
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取目录失败: "+err.Error())
		return
	}
	out := make([]treeEntryDTO, 0, len(entries))
	for _, e := range entries {
		child := filepath.ToSlash(filepath.Join(rel, e.Name()))
		child = strings.TrimPrefix(child, "./")
		if !visibleInPicker(child) {
			continue
		}
		kind := "file"
		var size int64
		if e.IsDir() {
			kind = "dir"
		} else if info, err := e.Info(); err == nil {
			size = info.Size()
		}
		out = append(out, treeEntryDTO{
			Name: e.Name(), Path: child, Kind: kind, Size: size,
			Group: a.groupForPath(child), Selectable: true,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind == "dir"
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	parent := ""
	if rel != "." {
		parent = filepath.ToSlash(filepath.Dir(rel))
		if parent == "." {
			parent = ""
		}
	}
	writeJSON(w, http.StatusOK, treeDTO{Path: rel, Parent: parent, Entries: out})
}

func (a *App) groupForPath(rel string) string {
	p := a.cfg.Paths
	lower := strings.ToLower(filepath.ToSlash(rel))
	switch {
	case lower == strings.ToLower(p.Exe):
		return "exe"
	case lower == strings.ToLower(p.Manager):
		return "manager"
	case lower == strings.ToLower(p.Apk):
		return "apk"
	case lower == strings.ToLower(p.EngineDir) || strings.HasPrefix(lower, strings.ToLower(p.EngineDir)+"/"):
		return "engine"
	case lower == strings.ToLower(p.DocsDir) || strings.HasPrefix(lower, strings.ToLower(p.DocsDir)+"/"):
		return "docs"
	case lower == strings.ToLower(p.ExtensionsDir) || strings.HasPrefix(lower, strings.ToLower(p.ExtensionsDir)+"/"):
		return "extensions"
	}
	switch strings.ToLower(filepath.Ext(lower)) {
	case ".exe":
		return "exe"
	case ".dll":
		return "engine"
	case ".apk":
		return "apk"
	case ".md":
		return "docs"
	}
	return "custom"
}

type itemsRequest struct {
	Items []RecipeItem `json:"items"`
}

func (a *App) handleBuildPreview(w http.ResponseWriter, r *http.Request) {
	var req itemsRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "参数无效: "+err.Error())
		return
	}
	recipe := &Recipe{Preset: "custom", Items: req.Items}
	cands, missing, err := collectRecipeFiles(a.root, recipe)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(cands) == 0 {
		writeError(w, http.StatusBadRequest, "请至少选择一个文件或文件夹")
		return
	}
	type agg struct {
		files int
		bytes int64
	}
	groups := map[string]*agg{}
	order := []string{}
	var total int64
	for _, c := range cands {
		abs, err := safeJoin(a.root, c.Path)
		if err != nil {
			continue
		}
		size := fileSize(abs)
		total += size
		g := c.Group
		if groups[g] == nil {
			groups[g] = &agg{}
			order = append(order, g)
		}
		groups[g].files++
		groups[g].bytes += size
	}
	out := make([]buildPreviewGroup, 0, len(order))
	for _, g := range order {
		out = append(out, buildPreviewGroup{Group: g, Label: groupLabel(g), Files: groups[g].files, Bytes: groups[g].bytes})
	}
	resp := buildPreviewDTO{Files: len(cands), Bytes: total, Groups: out, Warnings: []string{}}
	if len(missing) > 0 {
		resp.Groups = append(resp.Groups, buildPreviewGroup{Group: "missing", Label: "缺失: " + strings.Join(missing, "、")})
	}
	for _, it := range req.Items {
		if it.Kind == "dir" {
			if info, err := os.Stat(a.pathOf(it.Path)); err == nil && info.IsDir() && !dirHasPackableFile(a.root, it.Path) {
				resp.Warnings = append(resp.Warnings, "「"+it.Path+"」里没有可打包的文件，已跳过")
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// dirHasPackableFile 判断目录内是否存在至少一个可打包文件（跳过硬排除目录）。
func dirHasPackableFile(root, rel string) bool {
	abs, err := safeJoin(root, rel)
	if err != nil {
		return false
	}
	found := false
	_ = filepath.WalkDir(abs, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		child, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return nil
		}
		child = filepath.ToSlash(child)
		if d.IsDir() {
			if child != "." && !visibleInPicker(child) {
				return fs.SkipDir
			}
			return nil
		}
		if visibleInPicker(child) {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}

func (a *App) handleBuild(w http.ResponseWriter, r *http.Request) {
	var req buildRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "参数无效: "+err.Error())
		return
	}
	ch := a.cfg.effectiveChannel()
	version := strings.TrimSpace(req.Version)
	if version == "" {
		version = suggestVersion(a.root, ch)
	}
	kind := strings.TrimSpace(req.Kind)
	if kind == "" {
		kind = "custom"
	}
	if !containsPreset(kind) {
		writeError(w, http.StatusBadRequest, "未知的包类型")
		return
	}
	mode := req.Mode
	if kind == "diff" || mode == "diff" {
		kind = "diff"
		mode = "diff"
	} else {
		mode = "full"
	}
	custom := &Recipe{Preset: "custom", Items: req.Items}
	if mode == "full" && kind != "update" {
		if kind == "custom" {
			if len(custom.Items) == 0 {
				writeError(w, http.StatusBadRequest, "自定义组合至少要包含一个文件或文件夹")
				return
			}
		} else {
			custom = a.cfg.recipeForPreset(kind)
		}
	}

	var base *BuildResult
	if kind == "diff" || kind == "update" {
		led, err := loadLedger(a.root)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "读取构建记录失败: "+err.Error())
			return
		}
		if kind == "diff" {
			bases := fullBuilds(led)
			if len(bases) == 0 {
				writeError(w, http.StatusBadRequest, "还没有完整包构建记录，无法制作差分包。请先生成一次完整包作为基准。")
				return
			}
			for _, b := range bases {
				if b.Version == req.BaseVersion || b.BuildID == req.BaseVersion {
					base = b
					break
				}
			}
			if base == nil {
				base = bases[0]
			}
		} else {
			bases := appSnapshotBuilds(led)
			if len(bases) == 0 {
				writeError(w, http.StatusBadRequest, "还没有安装包或完整包构建记录，无法制作更新包。请先生成一次安装包或完整包作为上一版本基准。")
				return
			}
			for _, b := range bases {
				if (b.Version == req.BaseVersion || b.BuildID == req.BaseVersion) && CompareTagNatural(b.Version, version) < 0 {
					base = b
					break
				}
			}
			if base == nil {
				for _, b := range bases {
					if b.Channel == ch.ID && CompareTagNatural(b.Version, version) < 0 {
						base = b
						break
					}
				}
			}
			if base == nil {
				for _, b := range bases {
					if CompareTagNatural(b.Version, version) < 0 {
						base = b
						break
					}
				}
			}
			if base == nil {
				writeError(w, http.StatusBadRequest, "找不到早于 "+version+" 的安装包或完整包基准，无法生成更新包。")
				return
			}
		}
	}

	title := "生成" + kindLabel(kind) + " " + version
	job, err := a.jobs.Start("build", title, func(rep *Reporter) (any, error) {
		switch kind {
		case "diff":
			scopeAll := req.ScopeAll
			summary, err := buildDiffPackage(a.root, a.cfg, version, base, scopeAll, custom, func(p Progress) {
				rep.Progress(p)
			})
			if err != nil {
				return nil, err
			}
			d := diffDTO{
				BaseVersion: summary.BaseVersion, Added: summary.Added, Changed: summary.Changed,
				Unchanged: summary.Unchanged, Removed: summary.Removed, ChangedPaths: summary.ChangedPaths,
			}
			if summary.Result == nil {
				return map[string]any{"diff": d, "result": nil}, nil
			}
			return map[string]any{"diff": d, "result": a.ledgerDTO(summary.Result)}, nil
		case "update":
			summary, err := buildUpdatePackage(a.root, a.cfg, version, base, func(p Progress) {
				rep.Progress(p)
			})
			if err != nil {
				return nil, err
			}
			d := diffDTO{
				BaseVersion: summary.BaseVersion, Added: summary.Added, Changed: summary.Changed,
				Unchanged: summary.Unchanged, Removed: summary.Removed, ChangedPaths: summary.ChangedPaths,
			}
			if summary.Result == nil {
				return map[string]any{"diff": d, "result": nil}, nil
			}
			return map[string]any{"diff": d, "result": a.ledgerDTO(summary.Result)}, nil
		default:
			res, err := buildRegular(a.root, a.cfg, kind, version, custom, func(p Progress) {
				rep.Progress(p)
			})
			if err != nil {
				return nil, err
			}
			return map[string]any{"result": a.ledgerDTO(res)}, nil
		}
	})
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
}

func (a *App) handleBuildHistory(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"builds": a.historyDTO(50)})
}

type publishRequest struct {
	BuildID string `json:"buildId"`
}

func (a *App) handlePublish(w http.ResponseWriter, r *http.Request) {
	var req publishRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "参数无效")
		return
	}
	led, err := loadLedger(a.root)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取构建记录失败")
		return
	}
	var build *BuildResult
	for _, b := range sortedBuilds(led) {
		if b.BuildID == req.BuildID {
			build = b
			break
		}
	}
	if build == nil {
		writeError(w, http.StatusNotFound, "找不到该构建产物，请重新生成")
		return
	}
	if reason := a.cfg.uploadBlockReason(build); reason != "" {
		writeError(w, http.StatusBadRequest, reason)
		return
	}
	job, err := a.jobs.Start("publish", "发布"+kindLabel(build.Kind)+" "+build.Version, func(rep *Reporter) (any, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		res, err := uploadBuild(ctx, a.cfg, a.root, build, func(p Progress) { rep.Progress(p) })
		if err != nil {
			return nil, err
		}
		if res.Uploaded {
			updateBuildStorage(a.root, build, "gitee")
		}
		return map[string]any{"url": res.ReleaseURL, "uploaded": res.Uploaded, "reason": res.Reason, "bytes": res.Bytes, "cleanup": res.Cleanup}, nil
	})
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
}

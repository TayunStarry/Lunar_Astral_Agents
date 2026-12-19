package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// buildRegular 按自由组合配方构建一个包（预设或自定义），写入账本并返回结果。
func buildRegular(root string, cfg *ManagerConfig, kind, version string, recipe *Recipe, report func(Progress)) (*BuildResult, error) {
	if report == nil {
		report = func(Progress) {}
	}
	ch := cfg.effectiveChannel()
	if err := validateVersion(version, ch); err != nil {
		return nil, err
	}
	if kind == "" {
		if recipe != nil && recipe.Preset != "" {
			kind = recipe.Preset
		} else {
			kind = "custom"
		}
	}
	if recipe == nil {
		return nil, fmt.Errorf("缺少组合配方")
	}
	if err := ensureMainStopped(root, cfg); err != nil {
		return nil, err
	}
	recipe.Preset = kind
	report(Progress{Phase: "scan", Percent: 2, Message: "枚举组合项"})
	entries, err := enumerateRecipe(root, recipe, func(p Progress) {
		report(Progress{Phase: p.Phase, Done: p.Done, Total: p.Total, Percent: 5 + p.Percent*45/100, Message: p.Message})
	})
	if err != nil {
		return nil, err
	}
	return packPackage(root, cfg, kind, version, "", recipe, entries, report)
}

// buildDiffPackage 相对基准整合包构建差分包：只收录新增或内容变化的文件。
func buildDiffPackage(root string, cfg *ManagerConfig, version string, baseBuild *BuildResult, scopeAll bool, custom *Recipe, report func(Progress)) (*DiffSummary, error) {
	if report == nil {
		report = func(Progress) {}
	}
	ch := cfg.effectiveChannel()
	if err := validateVersion(version, ch); err != nil {
		return nil, err
	}
	if baseBuild == nil {
		return nil, fmt.Errorf("未选择差分基准")
	}
	if err := ensureMainStopped(root, cfg); err != nil {
		return nil, err
	}
	base, err := loadManifestForBuild(root, baseBuild)
	if err != nil {
		return nil, err
	}

	old := map[string]string{}
	for _, f := range base.Files {
		if scopeAll && !diffScopeGroups[f.Group] {
			continue
		}
		old[f.Path] = f.SHA256
	}

	recipe := diffRecipeForScope(cfg, scopeAll, custom)
	if scopeAll {
		// 全量差分只比较完整包里会出现的分组（主程序 / 安卓 / 版本管理器 / 引擎 / 文档 / 扩展）
		filtered := &Recipe{Preset: "diff"}
		for _, it := range recipe.Items {
			if diffScopeGroups[it.Group] {
				filtered.Items = append(filtered.Items, it)
			}
		}
		recipe = filtered
	}
	report(Progress{Phase: "scan", Percent: 2, Message: "枚举当前文件并计算哈希"})
	current, err := enumerateRecipe(root, recipe, func(p Progress) {
		report(Progress{Phase: p.Phase, Done: p.Done, Total: p.Total, Percent: 5 + p.Percent*35/100, Message: p.PathOr(p.Message)})
	})
	if err != nil {
		return nil, err
	}

	summary := &DiffSummary{BaseVersion: base.Version}
	curSet := map[string]bool{}
	var changed []FileEntry
	for _, e := range current {
		curSet[e.Path] = true
		oldSum, existed := old[e.Path]
		switch {
		case !existed:
			summary.Added++
			changed = append(changed, e)
		case oldSum != e.SHA256:
			summary.Changed++
			changed = append(changed, e)
		default:
			summary.Unchanged++
		}
	}
	for p := range old {
		if !curSet[p] {
			summary.Removed++
		}
	}
	summary.ChangedPaths = make([]string, 0, len(changed))
	for _, e := range changed {
		summary.ChangedPaths = append(summary.ChangedPaths, e.Path)
	}
	if len(changed) == 0 {
		return summary, nil
	}

	report(Progress{Phase: "diff", Percent: 45, Message: fmt.Sprintf("新增 %d · 变更 %d · 未变 %d", summary.Added, summary.Changed, summary.Unchanged)})
	result, err := packPackage(root, cfg, "diff", version, base.Version, recipe, changed, func(p Progress) {
		// 把 45→100 映射回完整进度
		if p.Percent > 0 {
			p.Percent = 45 + p.Percent*55/100
		}
		report(p)
	})
	if err != nil {
		return summary, err
	}
	summary.Result = result
	return summary, nil
}

// buildUpdatePackage 基于上一版本的安装包或完整包构建更新包：
// 只在可执行层（主程序 / 版本管理器 / APK / 文档）逐文件比较，
// 收录新增或内容变化的文件；安装时必须已处于基准版本，从而形成顺序更新序列。
func buildUpdatePackage(root string, cfg *ManagerConfig, version string, baseBuild *BuildResult, report func(Progress)) (*DiffSummary, error) {
	if report == nil {
		report = func(Progress) {}
	}
	ch := cfg.effectiveChannel()
	if err := validateVersion(version, ch); err != nil {
		return nil, err
	}
	if baseBuild == nil {
		return nil, fmt.Errorf("未选择更新基准")
	}
	if err := ensureMainStopped(root, cfg); err != nil {
		return nil, err
	}
	base, err := loadUpdateBaselineManifest(root, baseBuild)
	if err != nil {
		return nil, err
	}
	if CompareTagNatural(base.Version, version) >= 0 {
		return nil, fmt.Errorf("更新包目标版本 %s 必须晚于基准版本 %s", version, base.Version)
	}

	old := map[string]string{}
	for _, f := range base.Files {
		if isExecutableGroup(f.Group) {
			old[f.Path] = f.SHA256
		}
	}
	recipe := cfg.recipeForPreset("install")
	report(Progress{Phase: "scan", Percent: 2, Message: "枚举可执行层并计算哈希"})
	current, err := enumerateRecipe(root, recipe, func(p Progress) {
		report(Progress{Phase: p.Phase, Done: p.Done, Total: p.Total, Percent: 5 + p.Percent*35/100, Message: p.PathOr(p.Message)})
	})
	if err != nil {
		return nil, err
	}

	summary := &DiffSummary{BaseVersion: base.Version}
	curSet := map[string]bool{}
	var changed []FileEntry
	for _, e := range current {
		curSet[e.Path] = true
		oldSum, existed := old[e.Path]
		switch {
		case !existed:
			summary.Added++
			changed = append(changed, e)
		case oldSum != e.SHA256:
			summary.Changed++
			changed = append(changed, e)
		default:
			summary.Unchanged++
		}
	}
	for p := range old {
		if !curSet[p] {
			summary.Removed++
		}
	}
	summary.ChangedPaths = make([]string, 0, len(changed))
	for _, e := range changed {
		summary.ChangedPaths = append(summary.ChangedPaths, e.Path)
	}
	if len(changed) == 0 {
		return summary, nil
	}

	report(Progress{Phase: "diff", Percent: 45, Message: fmt.Sprintf("新增 %d · 变更 %d · 未变 %d", summary.Added, summary.Changed, summary.Unchanged)})
	result, err := packPackage(root, cfg, "update", version, base.Version, recipe, changed, func(p Progress) {
		if p.Percent > 0 {
			p.Percent = 45 + p.Percent*55/100
		}
		report(p)
	})
	if err != nil {
		return summary, err
	}
	summary.Result = result
	return summary, nil
}

// PathOr 空字符串回退。
func (p Progress) PathOr(fallback string) string {
	if p.Message != "" {
		return p.Message
	}
	return fallback
}

// packPackage 写清单、7z 分卷、分卷哈希并记账。
func packPackage(root string, cfg *ManagerConfig, kind, version, baseVersion string, recipe *Recipe, entries []FileEntry, report func(Progress)) (*BuildResult, error) {
	sevenZip, err := findSevenZip(root, cfg.Paths.SevenZip)
	if err != nil {
		return nil, err
	}
	var total int64
	for _, f := range entries {
		total += f.Size
	}
	ch := cfg.effectiveChannel()
	buildID := time.Now().Format("20060102-150405")
	outDir := filepath.Join(packagesRoot(root), version, kind)
	_ = os.RemoveAll(outDir)
	if err := ensureDir(outDir); err != nil {
		return nil, err
	}

	appVersion := manifestAppVersion(root, kind, version, entries)
	manifest := &Manifest{
		Schema:      updateSchema,
		Kind:        kind,
		Channel:     ch.ID,
		Version:     version,
		AppVersion:  appVersion,
		BaseVersion: baseVersion,
		BuiltAt:     time.Now().Format(time.RFC3339),
		BuildID:     buildID,
		Files:       entries,
		Recipe:      recipe,
		Runtime:     defaultRuntimeRef(),
		Install: InstallInfo{
			Restart:            needsRestart(entries, kind),
			RequiresAppVersion: baseVersion,
			RequiresRuntime:    kind != "full",
		},
	}
	manifest.Totals.Files = len(entries)
	manifest.Totals.Bytes = total

	// 把清单放进程序根供 7z 一并归档，打包后恢复同名文件
	manifestAtRoot := filepath.Join(root, manifestFileName)
	restore, err := stashManifest(manifestAtRoot)
	if err != nil {
		return nil, err
	}
	defer restore()
	if err := writeJSONAtomic(manifestAtRoot, manifest); err != nil {
		return nil, fmt.Errorf("写入包清单失败: %w", err)
	}

	listPath := filepath.Join(outDir, "files.txt")
	list := make([]string, 0, len(entries)+1)
	list = append(list, manifestFileName)
	for _, f := range entries {
		list = append(list, filepath.FromSlash(f.Path))
	}
	if err := os.WriteFile(listPath, []byte(joinLines(list)), 0o644); err != nil {
		return nil, err
	}
	defer os.Remove(listPath)

	prefix := assetPrefix(kind, version)
	outBase := filepath.Join(outDir, prefix)
	report(Progress{Phase: "pack", Percent: 50, Message: fmt.Sprintf("压缩 %d 个文件（%s）", len(entries), humanBytes(total))})
	volumePaths, err := packVolumes(sevenZip, root, outBase, listPath, cfg.Storage.VolumeMB, cfg.PackLevel)
	if err != nil {
		return nil, err
	}

	var vs []Volume
	for i, p := range volumePaths {
		sum, err := hashFileSHA256(p)
		if err != nil {
			return nil, err
		}
		vs = append(vs, Volume{Name: filepath.Base(p), Size: fileSize(p), SHA256: sum})
		report(Progress{Phase: "hash", Done: i + 1, Total: len(volumePaths), Percent: 90 + percent(i+1, len(volumePaths))*10/100, Message: filepath.Base(p)})
	}
	manifest.Volumes = vs
	if err := writeJSONAtomic(filepath.Join(outDir, prefix+".manifest.json"), manifest); err != nil {
		return nil, err
	}

	result := &BuildResult{
		Kind:         kind,
		Version:      version,
		Channel:      ch.ID,
		AppVersion:   manifest.AppVersion,
		BaseVersion:  baseVersion,
		BuildID:      buildID,
		ManifestPath: relativeTo(root, filepath.Join(outDir, prefix+".manifest.json")),
		Volumes:      vs,
		Bytes:        total,
		Files:        len(entries),
		OutputDir:    relativeTo(root, outDir),
		BuiltAt:      manifest.BuiltAt,
		Scope:        scopeOfEntries(entries),
		Recipe:       recipe,
		Restart:      manifest.Install.Restart,
		Storage:      "local",
	}
	if err := recordBuild(root, result); err != nil {
		logf("[WARN] 记录构建账本失败: %v", err)
	}
	report(Progress{Phase: "done", Percent: 100, Message: "构建完成"})
	logf("[INFO] 构建完成：%s %s · %d 文件 · %s · %d 卷 · 输出 %s", kind, version, result.Files, humanBytes(total), len(vs), result.OutputDir)
	return result, nil
}

// manifestAppVersion 决定清单里的 app_version（安装后状态里的当前版本）：
//   - 应用级包（install / update / full / patch / diff，或含主程序/管理器分组的自由组合）：目标版本
//   - 纯资源自定义组合：当前已安装的主程序版本（无则回退目标版本）
func manifestAppVersion(root, kind, version string, entries []FileEntry) string {
	switch kind {
	case "install", "update", "full", "patch", "diff":
		return version
	}
	for _, e := range entries {
		if e.Group == "exe" || e.Group == "manager" {
			return version
		}
	}
	if cur := currentAppVersion(root); cur != "" {
		return cur
	}
	return version
}

// joinLines 用换行拼接 7z 文件列表。
func joinLines(lines []string) string {
	out := ""
	for i, l := range lines {
		if i > 0 {
			out += "\n"
		}
		out += l
	}
	return out
}

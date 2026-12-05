package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var buildKinds = []string{"update", "engine", "patch", "model", "full", "diff"}

// buildPackage 生成指定类型的包，返回清单与分卷信息（不联网）。
func buildPackage(root string, cfg *PublisherConfig, kind, version, diffBase string, report func(Progress)) (*BuildResult, error) {
	if report == nil {
		report = func(Progress) {}
	}
	if version == "" {
		version = currentAppVersion(root)
	}
	if version == "" {
		return nil, fmt.Errorf("版本号不能为空")
	}
	if strings.ContainsAny(version, `/\:`) || strings.Contains(version, "..") {
		return nil, fmt.Errorf("版本号包含非法字符: %s", version)
	}
	ch := cfg.channel()
	if ch.TagRegex != "" {
		// 只做提示，不阻断历史 tag 复用
	}
	if !strings.HasPrefix(version, ch.TagPrefix) {
		return nil, fmt.Errorf("版本 %s 不属于通道 %s（应以 %s 开头）", version, ch.ID, ch.TagPrefix)
	}

	sevenZip, err := findSevenZip(root, cfg.Paths.SevenZip)
	if err != nil {
		return nil, err
	}
	report(Progress{Phase: "scan", Message: "枚举 " + kind + " 文件"})
	files, err := enumerateSources(root, cfg, kind, diffBase, report)
	if err != nil {
		return nil, err
	}
	var total int64
	for _, f := range files {
		total += f.Size
	}

	buildID := time.Now().Format("20060102-150405")
	outDir := filepath.Join(packagesRoot(root), version, kind)
	_ = os.RemoveAll(outDir)
	if err := ensureDir(outDir); err != nil {
		return nil, err
	}

	manifest := &Manifest{
		Schema:     2,
		Kind:       kind,
		Channel:    ch.ID,
		Version:    version,
		AppVersion: currentAppVersion(root),
		BuiltAt:    time.Now().Format(time.RFC3339),
		BuildID:    buildID,
		Files:      files,
		Install:    InstallInfo{Restart: kind == "update" || kind == "patch" || kind == "engine"},
	}
	manifest.Totals.Files = len(files)
	manifest.Totals.Bytes = total
	if kind == "diff" {
		base, err := loadBaseManifest(root, diffBase)
		if err != nil {
			return nil, err
		}
		manifest.BaseVersion = base.Version
	}
	if manifest.AppVersion == "" {
		manifest.AppVersion = version
	}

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
	var list []string
	list = append(list, manifestFileName)
	for _, f := range files {
		list = append(list, filepath.FromSlash(f.Path))
	}
	if err := os.WriteFile(listPath, []byte(strings.Join(list, "\n")), 0o644); err != nil {
		return nil, err
	}
	defer os.Remove(listPath)

	prefix := assetPrefix(kind, version)
	outBase := filepath.Join(outDir, prefix)
	matches, _ := filepath.Glob(outBase + ".7z*")
	for _, m := range matches {
		_ = os.Remove(m)
	}

	volumeMB := cfg.Storage.VolumeMB
	if volumeMB <= 0 || volumeMB > 95 {
		volumeMB = 95
	}
	report(Progress{Phase: "pack", Message: fmt.Sprintf("压缩 %d 个文件（%s）", len(files), humanBytes(total))})
	args := []string{
		"a", "-t7z",
		fmt.Sprintf("-v%dm", volumeMB),
		fmt.Sprintf("-mx=%d", cfg.PackLevel),
		"-mmt",
		"-bso0", "-bsp0",
		outBase + ".7z",
		"@" + listPath,
	}
	cmd := exec.Command(sevenZip, args...)
	cmd.Dir = root
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("7z 打包失败: %v: %s", err, truncateText(string(output), 1000))
	}

	volumes, err := filepath.Glob(outBase + ".7z*")
	if err != nil || len(volumes) == 0 {
		return nil, fmt.Errorf("未找到 7z 分卷产物")
	}
	sort.Slice(volumes, func(i, j int) bool { return volumeIndex(volumes[i]) < volumeIndex(volumes[j]) })
	var vs []Volume
	for i, p := range volumes {
		sum, err := hashFileSHA256(p)
		if err != nil {
			return nil, err
		}
		vs = append(vs, Volume{Name: filepath.Base(p), Size: fileSize(p), SHA256: sum})
		report(Progress{Phase: "hash", Done: i + 1, Total: len(volumes), Percent: percent(i+1, len(volumes)), Message: filepath.Base(p)})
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
		BaseVersion:  manifest.BaseVersion,
		BuildID:      buildID,
		ManifestPath: relativeTo(root, filepath.Join(outDir, prefix+".manifest.json")),
		Volumes:      vs,
		Bytes:        total,
		Files:        len(files),
		OutputDir:    relativeTo(root, outDir),
		BuiltAt:      manifest.BuiltAt,
		Scope:        scopeOf(kind),
	}
	logf("[INFO] 构建完成：%s %s · %d 文件 · %s · %d 卷", kind, version, result.Files, humanBytes(total), len(vs))
	return result, nil
}

func scopeOf(kind string) []string {
	switch kind {
	case "update":
		return []string{"exe", "apk", "updater", "publisher", "engine", "docs", "licenses"}
	case "engine":
		return []string{"engine", "licenses"}
	case "patch":
		return []string{"exe"}
	case "model":
		return []string{"model"}
	case "full":
		return []string{"exe", "apk", "updater", "publisher", "engine", "model", "docs", "licenses", "extensions"}
	case "diff":
		return []string{"exe", "apk", "updater", "publisher", "engine", "model"}
	}
	return nil
}

func relativeTo(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
}

func stashManifest(path string) (func(), error) {
	if !fileExists(path) {
		return func() { _ = os.Remove(path) }, nil
	}
	backup := path + ".bak"
	if err := os.Rename(path, backup); err != nil {
		return nil, fmt.Errorf("暂存同名清单失败: %w", err)
	}
	return func() {
		_ = os.Remove(path)
		_ = os.Rename(backup, path)
	}, nil
}

func volumeIndex(path string) int {
	base := filepath.Base(path)
	idx := strings.LastIndex(base, ".7z.")
	if idx < 0 {
		return 0
	}
	n := 0
	fmt.Sscanf(base[idx+4:], "%d", &n)
	return n
}

func findSevenZip(root, configured string) (string, error) {
	var candidates []string
	if configured != "" {
		if filepath.IsAbs(configured) {
			candidates = append(candidates, configured)
		} else {
			candidates = append(candidates, filepath.Join(root, configured))
		}
	}
	candidates = append(candidates,
		filepath.Join(root, "local_data", "package", "archive", "7z.exe"),
		`C:\Program Files\7-Zip\7z.exe`,
		`C:\Program Files (x86)\7-Zip\7z.exe`,
	)
	if p, err := exec.LookPath("7z"); err == nil {
		candidates = append(candidates, p)
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf("未找到 7z（安装 7-Zip 或配置 paths.seven_zip）")
}

func currentAppVersion(root string) string {
	var b struct {
		Version string `json:"version"`
	}
	_ = readJSONFile(filepath.Join(root, "local_data", "config", "version.json"), &b)
	return strings.TrimSpace(b.Version)
}

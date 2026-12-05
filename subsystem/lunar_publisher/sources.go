package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

var cudaRuntime = []string{"cublas64_13.dll", "cublasLt64_13.dll", "cudart64_13.dll"}

// 第三方许可证登记与全文（源仓库内），随 update / full 包分发到 licenses/。
const thirdPartyLicensesDir = "subsystem/lunar_harness/engine/selenode/cpp/licenses"

// enumerateSources 根据包类型枚举相对程序根的文件（已应用硬排除）。
func enumerateSources(root string, cfg *PublisherConfig, kind, diffBase string, report func(Progress)) ([]FileEntry, error) {
	if report == nil {
		report = func(Progress) {}
	}
	var paths []string
	add := func(rel, group string) error {
		rel = filepath.ToSlash(filepath.Clean(rel))
		if rel == "." || strings.HasPrefix(rel, "../") {
			return nil
		}
		full, err := safeJoin(root, rel)
		if err != nil {
			return err
		}
		info, err := os.Stat(full)
		if err != nil {
			return nil // 可选素材缺失不阻断，由包类型要求另行校验
		}
		if info.IsDir() {
			return nil
		}
		if hardExcluded(root, full) {
			return nil
		}
		paths = append(paths, group+"\x00"+rel)
		return nil
	}
	addTree := func(dir, group string, filter func(string) bool) error {
		if dir == "" {
			return nil
		}
		abs, err := safeJoin(root, dir)
		if err != nil {
			return err
		}
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			return nil
		}
		return filepath.WalkDir(abs, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if hardExcluded(root, path) {
					return filepath.SkipDir
				}
				return nil
			}
			if hardExcluded(root, path) {
				return nil
			}
			if filter != nil && !filter(d.Name()) {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			paths = append(paths, group+"\x00"+filepath.ToSlash(rel))
			return nil
		})
	}
	required := func(rel, label string) error {
		if rel == "" {
			return fmt.Errorf("%s 未配置", label)
		}
		abs, err := safeJoin(root, rel)
		if err != nil {
			return err
		}
		info, err := os.Stat(abs)
		if err != nil || info.IsDir() {
			return fmt.Errorf("%s 不存在: %s", label, rel)
		}
		return nil
	}
	dllOnly := func(name string) bool { return strings.EqualFold(filepath.Ext(name), ".dll") }
	// 引擎目录除 DLL 外还随包分发独立子进程 FFmpeg（LGPL）及其许可证/源码说明。
	engineExtra := map[string]bool{
		"ffmpeg.exe": true, "ffprobe.exe": true,
		"copying.lgplv2.1": true, "copying.lgplv3": true, "license.md": true, "source.txt": true,
	}
	engineFilter := func(name string) bool {
		if !dllOnly(name) && !engineExtra[strings.ToLower(name)] {
			return false
		}
		if kind == "update" {
			for _, n := range cudaRuntime {
				if strings.EqualFold(name, n) {
					return false
				}
			}
		}
		return true
	}

	switch kind {
	case "update":
		if err := required(cfg.Paths.Exe, "主程序"); err != nil {
			return nil, err
		}
		if err := required(cfg.Paths.Apk, "APK"); err != nil {
			return nil, err
		}
		if err := required(cfg.Paths.Updater, "更新器"); err != nil {
			return nil, err
		}
		if err := required(cfg.Paths.Publisher, "发布器"); err != nil {
			return nil, err
		}
		_ = add(cfg.Paths.Exe, "exe")
		_ = add(cfg.Paths.Apk, "apk")
		_ = add(cfg.Paths.Updater, "updater")
		_ = add(cfg.Paths.Publisher, "publisher")
		_ = addTree(cfg.Paths.EngineDir, "engine", engineFilter)
		_ = addTree(cfg.Paths.DocsDir, "docs", nil)
		_ = addTree(thirdPartyLicensesDir, "licenses", nil)
		_ = add("LICENSE", "docs")
	case "engine":
		_ = addTree(cfg.Paths.EngineDir, "engine", engineFilter)
		_ = addTree(thirdPartyLicensesDir, "licenses", nil)
		if len(paths) == 0 {
			return nil, fmt.Errorf("引擎目录没有 DLL: %s", cfg.Paths.EngineDir)
		}
	case "patch":
		if err := required(cfg.Paths.Exe, "主程序"); err != nil {
			return nil, err
		}
		_ = add(cfg.Paths.Exe, "exe")
	case "model":
		_ = addTree(cfg.Paths.ModelsDir, "model", nil)
		if len(paths) == 0 {
			return nil, fmt.Errorf("模型目录为空: %s", cfg.Paths.ModelsDir)
		}
	case "full":
		if err := required(cfg.Paths.Exe, "主程序"); err != nil {
			return nil, err
		}
		if err := required(cfg.Paths.Apk, "APK"); err != nil {
			return nil, err
		}
		if err := required(cfg.Paths.Updater, "更新器"); err != nil {
			return nil, err
		}
		if err := required(cfg.Paths.Publisher, "发布器"); err != nil {
			return nil, err
		}
		_ = add(cfg.Paths.Exe, "exe")
		_ = add(cfg.Paths.Apk, "apk")
		_ = add(cfg.Paths.Updater, "updater")
		_ = add(cfg.Paths.Publisher, "publisher")
		_ = addTree(cfg.Paths.ModelsDir, "model", nil)
		_ = addTree(cfg.Paths.EngineDir, "engine", engineFilter)
		_ = addTree(cfg.Paths.DocsDir, "docs", nil)
		_ = addTree(thirdPartyLicensesDir, "licenses", nil)
		_ = addTree(cfg.Paths.ExtensionsDir, "extensions", nil)
		_ = add("LICENSE", "docs")
	case "diff":
		base, err := loadBaseManifest(root, diffBase)
		if err != nil {
			return nil, err
		}
		entries, err := enumerateSources(root, cfg, "full", "", nil)
		if err != nil {
			return nil, err
		}
		old := map[string]string{}
		for _, f := range base.Files {
			old[f.Path] = f.SHA256
		}
		for _, e := range entries {
			switch e.Group {
			case "exe", "engine", "model", "apk", "updater", "publisher":
			default:
				continue
			}
			abs, err := safeJoin(root, e.Path)
			if err != nil {
				return nil, err
			}
			sum, err := hashFileSHA256(abs)
			if err != nil {
				return nil, err
			}
			if old[e.Path] == sum {
				continue
			}
			paths = append(paths, e.Group+"\x00"+e.Path)
		}
	default:
		return nil, fmt.Errorf("未知包类型: %s", kind)
	}

	sort.Slice(paths, func(i, j int) bool { return paths[i] < paths[j] })
	seen := map[string]bool{}
	var out []FileEntry
	for i, item := range paths {
		groupPath := strings.SplitN(item, "\x00", 2)
		if len(groupPath) != 2 || seen[groupPath[1]] {
			continue
		}
		seen[groupPath[1]] = true
		abs, err := safeJoin(root, groupPath[1])
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(abs)
		if err != nil {
			return nil, fmt.Errorf("打包文件缺失: %s", groupPath[1])
		}
		if info.IsDir() {
			continue
		}
		sum, err := hashFileSHA256(abs)
		if err != nil {
			return nil, err
		}
		out = append(out, FileEntry{Path: groupPath[1], Group: groupPath[0], Size: info.Size(), SHA256: sum})
		report(Progress{Phase: "manifest", Done: i + 1, Total: len(paths), Percent: percent(i+1, len(paths)), Message: groupPath[1]})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("包 %s 没有可打包文件", kind)
	}
	return out, nil
}

// hardExcluded 任何包、任何上传都不允许出现的路径。
func hardExcluded(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return true
	}
	rel = filepath.ToSlash(rel)
	if rel == "." || strings.HasPrefix(rel, "../") {
		return true
	}
	lower := strings.ToLower(rel)
	prefixes := []string{
		"local_data/config/", "local_data/logs/", ".update/", ".publish/",
		".backup/", ".git/", "local_data/package/archive/",
	}
	for _, p := range prefixes {
		if lower == strings.TrimSuffix(p, "/") || strings.HasPrefix(lower, p) {
			return true
		}
	}
	if strings.HasPrefix(lower, "local_data/release-notes/") {
		return false // 发行说明素材可随文档包分发
	}
	base := strings.ToLower(filepath.Base(rel))
	if strings.HasSuffix(base, ".log") || strings.HasSuffix(base, ".tmp") || strings.HasSuffix(base, ".part") ||
		strings.HasSuffix(base, ".bak") || strings.HasPrefix(base, ".lunar_package_manifest") {
		return true
	}
	switch base {
	case "version.json", "publisher.yaml", "updater.yaml", "release.yaml",
		"lunar_update_applier.exe":
		return true
	}
	return false
}

// manifestFileName 包内清单名。
const manifestFileName = ".lunar_package_manifest.json"

func assetPrefix(kind, version string) string {
	return kind + "-" + version
}

// latestLedgerBuild 返回指定类型最近一次成功构建。
func latestLedgerBuild(root, kind string) *BuildResult {
	led, err := loadLedger(root)
	if err != nil {
		return nil
	}
	var best *BuildResult
	for i := range led.Builds {
		b := &led.Builds[i]
		if b.Kind != kind {
			continue
		}
		if best == nil || b.BuiltAt > best.BuiltAt {
			best = b
		}
	}
	return best
}

func loadBaseManifest(root, explicit string) (*Manifest, error) {
	path := explicit
	if path == "" {
		b := latestLedgerBuild(root, "full")
		if b == nil {
			return nil, fmt.Errorf("没有本地整合包构建记录；请先构建整合包，或用 -base 指定基准清单")
		}
		path = b.ManifestPath
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	var m Manifest
	if err := readJSONFile(path, &m); err != nil {
		return nil, fmt.Errorf("读取差分包基准清单失败: %w", err)
	}
	if m.Kind != "full" {
		return nil, fmt.Errorf("差分包基准必须是整合包清单，实际 %s", m.Kind)
	}
	return &m, nil
}

func loadLedger(root string) (*Ledger, error) {
	var led Ledger
	if err := readJSONFile(ledgerPath(root), &led); err != nil {
		if os.IsNotExist(err) {
			return &Ledger{Schema: 1}, nil
		}
		return nil, err
	}
	if led.Schema == 0 {
		led.Schema = 1
	}
	return &led, nil
}

func saveLedger(root string, led *Ledger) error {
	if len(led.Builds) > 200 {
		led.Builds = led.Builds[len(led.Builds)-200:]
	}
	return writeJSONAtomic(ledgerPath(root), led)
}

func recordBuild(root string, result *BuildResult) error {
	led, err := loadLedger(root)
	if err != nil {
		return err
	}
	led.Builds = append(led.Builds, *result)
	return saveLedger(root, led)
}

func updateBuildStorage(root string, result *BuildResult, storage string) {
	led, err := loadLedger(root)
	if err != nil {
		return
	}
	for i := range led.Builds {
		if led.Builds[i].BuildID == result.BuildID && led.Builds[i].Kind == result.Kind {
			led.Builds[i].Storage = storage
		}
	}
	_ = saveLedger(root, led)
}

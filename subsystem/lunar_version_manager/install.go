package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ==== 包安装：在线发布 / 本地构建产物 ====

// volumeRef 一个本地/下载得到的分卷引用。
type volumeRef struct {
	Name   string
	Path   string
	SHA256 string
	Size   int64
}

// resolveDownloads 把发布中的分卷解析为可下载资产（支持 gitee 资产与外链直链）。
func resolveDownloads(rel *UpdateRelease, pkg *PackageInfo) ([]ReleaseAsset, error) {
	out := make([]ReleaseAsset, 0, len(pkg.Volumes))
	for _, v := range pkg.Volumes {
		if a := findAsset(rel.Assets, v.Name); a != nil {
			out = append(out, ReleaseAsset{Name: v.Name, Size: a.Size, URL: a.URL, SHA256: v.SHA256})
			continue
		}
		if strings.TrimSpace(pkg.DownloadBase) != "" {
			out = append(out, ReleaseAsset{
				Name: v.Name, Size: v.Size, SHA256: v.SHA256,
				URL: strings.TrimRight(pkg.DownloadBase, "/") + "/" + v.Name,
			})
			continue
		}
		return nil, fmt.Errorf("发布缺少分卷 %s", v.Name)
	}
	return out, nil
}

// resolveManifestAsset 解析发布清单（manifest_asset）的下载来源。
// 清单与分卷同目录分发：优先取 Gitee 发布附件，缺失时回落到 download_base。
func resolveManifestAsset(rel *UpdateRelease, pkg *PackageInfo) (ReleaseAsset, error) {
	name := filepath.Base(strings.TrimSpace(pkg.ManifestAsset))
	if name == "" || name == "." || name == string(filepath.Separator) {
		return ReleaseAsset{}, fmt.Errorf("发布索引缺少 manifest_asset")
	}
	if a := findAsset(rel.Assets, name); a != nil {
		return ReleaseAsset{Name: name, Size: a.Size, URL: a.URL}, nil
	}
	if base := strings.TrimSpace(pkg.DownloadBase); base != "" {
		return ReleaseAsset{Name: name, URL: strings.TrimRight(base, "/") + "/" + name}, nil
	}
	return ReleaseAsset{}, fmt.Errorf("发布缺少清单 %s", name)
}

// resolveInstallAssets 解析安装/下载所需的全部附件：分卷 + 清单。
// 清单必须与分卷一起下载，否则解压校验阶段会因缺少清单而失败。
func resolveInstallAssets(rel *UpdateRelease, pkg *PackageInfo) ([]ReleaseAsset, error) {
	assets, err := resolveDownloads(rel, pkg)
	if err != nil {
		return nil, err
	}
	manifest, err := resolveManifestAsset(rel, pkg)
	if err != nil {
		return nil, err
	}
	return append(assets, manifest), nil
}

// downloadPackage 仅下载并校验分卷与清单到 .update/download/<version>/<kind>（不安装）。
func downloadPackage(ctx context.Context, cfg *ReleaseConfig, root string, rel *UpdateRelease, pkg *PackageInfo, report func(TransferProgress)) (string, error) {
	assets, err := resolveInstallAssets(rel, pkg)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(downloadRoot(root), pkg.VersionOf(rel), pkg.Kind)
	dl := *rel
	dl.Assets = assets
	dl.Valid = true
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.DownloadTimeoutSecs)*time.Second)
	defer cancel()
	if err := downloadReleaseAssets(ctx, cfg, &dl, dir, report); err != nil {
		return "", err
	}
	return dir, nil
}

// VersionOf 包的所属版本：来自 ReleaseIndex（release.json 的 version 字段）。
func (p *PackageInfo) VersionOf(rel *UpdateRelease) string {
	if rel != nil && rel.Index != nil && rel.Index.Version != "" {
		return rel.Index.Version
	}
	if rel != nil {
		return rel.Tag
	}
	return ""
}

// installFromRelease 在线安装：下载 → 校验分卷 → 解压 → 校验清单 → 事务覆盖。
func installFromRelease(ctx context.Context, cfg *ReleaseConfig, root string, rel *UpdateRelease, pkg *PackageInfo, report func(Progress), transfer func(TransferProgress)) error {
	if report == nil {
		report = func(Progress) {}
	}
	if transfer == nil {
		transfer = func(TransferProgress) {}
	}
	if !rel.Valid || rel.Index == nil {
		return fmt.Errorf("发布不可安装: %s", rel.Problem)
	}
	version := pkg.VersionOf(rel)
	report(Progress{Phase: "download", Message: "下载分卷"})
	assets, err := resolveInstallAssets(rel, pkg)
	if err != nil {
		return err
	}
	dl := *rel
	dl.Assets = assets
	dl.Valid = true
	dir := filepath.Join(downloadRoot(root), version, pkg.Kind)
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.DownloadTimeoutSecs)*time.Second)
	defer cancel()
	if err := downloadReleaseAssets(ctx, cfg, &dl, dir, func(tp TransferProgress) {
		transfer(tp)
		report(Progress{Phase: "download", Percent: tp.Percent, Message: tp.Message})
	}); err != nil {
		return err
	}

	manifest, err := readManifestFromDir(dir, pkg.ManifestAsset)
	if err != nil {
		return err
	}
	if manifest.Version != version || manifest.Kind != pkg.Kind {
		return fmt.Errorf("清单与发布索引不一致（清单 %s %s ≠ 索引 %s %s）", manifest.Kind, manifest.Version, pkg.Kind, version)
	}
	if manifest.Channel != "" && manifest.Channel != cfg.effectiveChannel().ID {
		return fmt.Errorf("包通道 %s 与当前通道 %s 不一致，已拒绝安装", manifest.Channel, cfg.effectiveChannel().ID)
	}
	sevenZip, err := findSevenZip(root, cfg.Paths.SevenZip)
	if err != nil {
		return err
	}
	volumes := make([]volumeRef, 0, len(pkg.Volumes))
	for _, v := range pkg.Volumes {
		volumes = append(volumes, volumeRef{Name: v.Name, Path: filepath.Join(dir, v.Name), SHA256: v.SHA256, Size: v.Size})
	}
	return extractVerifyApply(root, cfg, manifest, sevenZip, volumes, report, true)
}

// ensureRuntimeEngine 在线安装前按清单约束从 ModelScope 补齐推理引擎运行库：
// 先刷新云端哈希，再以「本地哈希 vs 云端哈希」判断是否已就绪；
// 已就绪文件直接跳过，只下载缺失或哈希不同的文件；失败时不修改已安装程序。
func ensureRuntimeEngine(ctx context.Context, cfg *ReleaseConfig, root string, report func(Progress)) error {
	if report == nil {
		report = func(Progress) {}
	}
	cat, err := loadModelCatalog()
	if err != nil {
		return fmt.Errorf("读取运行库清单失败: %w", err)
	}
	entry := cat.entry(runtimeCatalogID)
	if entry == nil {
		return nil
	}
	urls := make([]string, 0, len(entry.Files))
	for _, f := range entry.Files {
		urls = append(urls, f.URL)
	}
	applyCloudMetaToEntry(entry, fetchCloudMetaForURLs(ctx, urls))
	if entry.installed(root) {
		report(Progress{Phase: "runtime", Percent: 0, Message: "推理引擎运行库已就绪（本地哈希与云端一致）"})
		return nil
	}
	report(Progress{Phase: "runtime", Percent: 0, Message: "从 ModelScope 补齐或更新推理引擎运行库"})
	if err := downloadModelEntry(ctx, cfg, root, entry, func(p Progress) {
		report(Progress{Phase: "runtime", Percent: p.Percent, Message: p.Message})
	}); err != nil {
		return fmt.Errorf("补齐推理引擎运行库失败（%s）: %w", runtimeModelHomepage, err)
	}
	return nil
}

// readManifestFromDir 读取已下载的清单资产。
func readManifestFromDir(dir, manifestAsset string) (*Manifest, error) {
	if manifestAsset == "" {
		return nil, fmt.Errorf("发布索引缺少 manifest_asset")
	}
	var m Manifest
	path := filepath.Join(dir, filepath.Base(manifestAsset))
	if err := readJSONFile(path, &m); err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("缺少清单 %s（离线分发时请确认已将清单与分卷放在同一目录）", manifestAsset)
		}
		return nil, fmt.Errorf("读取清单失败: %w", err)
	}
	return &m, nil
}

// installLocalBuild 安装本地账本中的构建产物（不经过网络）。
func installLocalBuild(root string, cfg *ReleaseConfig, b *BuildResult, report func(Progress)) error {
	if report == nil {
		report = func(Progress) {}
	}
	if b == nil {
		return fmt.Errorf("缺少构建记录")
	}
	outDir := b.OutputDir
	if !filepath.IsAbs(outDir) {
		outDir = filepath.Join(root, filepath.FromSlash(outDir))
	}
	if !withinRoot(root, outDir) {
		return fmt.Errorf("构建产物目录越界: %s", b.OutputDir)
	}
	prefix := assetPrefix(b.Kind, b.Version)
	manifestPath := filepath.Join(outDir, prefix+".manifest.json")
	var manifest Manifest
	if err := readJSONFile(manifestPath, &manifest); err != nil {
		return fmt.Errorf("读取本地清单失败: %w", err)
	}
	sevenZip, err := findSevenZip(root, cfg.Paths.SevenZip)
	if err != nil {
		return err
	}
	var volumes []volumeRef
	for _, v := range manifest.Volumes {
		volumes = append(volumes, volumeRef{Name: v.Name, Path: filepath.Join(outDir, v.Name), SHA256: v.SHA256, Size: v.Size})
	}
	return extractVerifyApply(root, cfg, &manifest, sevenZip, volumes, report, false)
}

// extractVerifyApply 公共后半段：校验包 → 解压 → 校验清单 → 事务安装。
func extractVerifyApply(root string, cfg *ReleaseConfig, manifest *Manifest, sevenZip string, volumes []volumeRef, report func(Progress), syncRuntime bool) error {
	if manifest == nil {
		return fmt.Errorf("缺少包清单")
	}
	if manifest.Schema != updateSchema {
		return fmt.Errorf("不支持的清单 schema: %d", manifest.Schema)
	}
	if len(volumes) == 0 {
		return fmt.Errorf("包清单未列分卷")
	}
	for _, v := range volumes {
		if !fileExists(v.Path) {
			return fmt.Errorf("分卷缺失: %s", v.Name)
		}
		if v.SHA256 != "" {
			report(Progress{Phase: "verify", Message: "校验分卷 " + v.Name})
			sum, err := hashFileSHA256(v.Path)
			if err != nil {
				return err
			}
			if !strings.EqualFold(sum, v.SHA256) {
				return fmt.Errorf("分卷 %s 校验失败（文件被篡改或损坏）", v.Name)
			}
		}
	}

	if manifest.Kind == "diff" || manifest.Kind == "update" {
		cur := currentAppVersion(root)
		if manifest.BaseVersion == "" || cur != manifest.BaseVersion {
			return fmt.Errorf("该包要求已安装基准版本 %s，当前为 %s，已拒绝安装", displayVersion(manifest.BaseVersion), displayVersion(cur))
		}
	}
	if syncRuntime && manifest.Install.RequiresRuntime {
		rlCtx, cancelRuntime := context.WithTimeout(context.Background(), time.Duration(cfg.DownloadTimeoutSecs)*time.Second)
		err := ensureRuntimeEngine(rlCtx, cfg, root, report)
		cancelRuntime()
		if err != nil {
			return err
		}
	}

	staging := filepath.Join(stagingRoot(root), manifest.Version+"_"+manifest.Kind+"_"+newNonce())
	if err := ensureDir(staging); err != nil {
		return err
	}

	report(Progress{Phase: "extract", Percent: 1, Message: "完整性测试"})
	if err := testArchive(sevenZip, volumes[0].Path); err != nil {
		_ = os.RemoveAll(staging)
		return err
	}
	report(Progress{Phase: "extract", Percent: 2, Message: "解压分卷"})
	if err := extractVolumes(sevenZip, volumes[0].Path, staging); err != nil {
		_ = os.RemoveAll(staging)
		return err
	}
	report(Progress{Phase: "verify", Percent: 5, Message: "校验清单与文件哈希"})
	if err := verifyExtracted(staging, manifest, report); err != nil {
		_ = os.RemoveAll(staging)
		return err
	}

	plan := InstallPlan{
		Target:      root,
		Staging:     staging,
		FromVersion: currentAppVersion(root),
		ToVersion:   manifest.Version,
		Kind:        manifest.Kind,
		BaseVersion: manifest.BaseVersion,
		Files:       manifest.Files,
	}
	if touchesApp(manifest) {
		plan.AppVersion = manifest.AppVersion
	}
	if err := ApplyPlan(plan, report); err != nil {
		markLastFailure(root, err)
		return err
	}
	return nil
}

func touchesApp(m *Manifest) bool {
	if m.Kind == "install" || m.Kind == "backup" || m.Kind == "update" || m.Kind == "diff" || m.Kind == "patch" {
		return true
	}
	for _, f := range m.Files {
		if f.Group == "exe" {
			return true
		}
	}
	return false
}

func markLastFailure(root string, cause error) {
	st, err := readState(root)
	if err != nil || st == nil {
		return
	}
	st.LastResult = "fail"
	st.LastError = cause.Error()
	_ = writeState(root, st)
}

func displayVersion(v string) string {
	if v == "" {
		return "（未知）"
	}
	return v
}

// verifyExtracted 校验解压后的包：顶层清单存在、版本/类型/通道一致、文件大小与哈希全部吻合。
func verifyExtracted(stagingDir string, manifest *Manifest, report func(Progress)) error {
	raw, err := os.ReadFile(filepath.Join(stagingDir, manifestFileName))
	if err != nil {
		return fmt.Errorf("包内缺少清单 %s: %w", manifestFileName, err)
	}
	var staged Manifest
	if err := json.Unmarshal(raw, &staged); err != nil {
		return fmt.Errorf("包内清单解析失败: %w", err)
	}
	if staged.Schema != updateSchema {
		return fmt.Errorf("包内清单 schema 不支持: %d", staged.Schema)
	}
	if staged.Version != manifest.Version || staged.Kind != manifest.Kind {
		return fmt.Errorf("包内清单与发布索引不一致（%s %s ≠ %s %s）", staged.Kind, staged.Version, manifest.Kind, manifest.Version)
	}
	if staged.Channel != manifest.Channel {
		return fmt.Errorf("包内通道 %s 与当前发布通道 %s 不一致", staged.Channel, manifest.Channel)
	}
	if len(staged.Files) == 0 {
		return fmt.Errorf("包内清单没有文件")
	}
	for i, f := range staged.Files {
		path, err := safeJoin(stagingDir, f.Path)
		if err != nil {
			return fmt.Errorf("清单含非法路径: %w", err)
		}
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("解压后缺少文件: %s", f.Path)
		}
		if info.IsDir() {
			return fmt.Errorf("清单条目不指向普通文件: %s", f.Path)
		}
		if f.Size > 0 && info.Size() != f.Size {
			return fmt.Errorf("文件大小不符: %s（期望 %d，实际 %d）", f.Path, f.Size, info.Size())
		}
		sum, err := hashFileSHA256(path)
		if err != nil {
			return err
		}
		if !strings.EqualFold(sum, f.SHA256) {
			return fmt.Errorf("文件哈希不符: %s", f.Path)
		}
		report(Progress{Phase: "verify", Done: i + 1, Total: len(staged.Files), Percent: 5 + percent(i+1, len(staged.Files))*25/100, Message: f.Path})
	}
	// 包内清单为权威来源：回填到 manifest 避免安装阶段被外部替换
	manifest.Files = staged.Files
	manifest.Recipe = staged.Recipe
	manifest.Install = staged.Install
	manifest.AppVersion = staged.AppVersion
	manifest.BaseVersion = staged.BaseVersion
	return nil
}

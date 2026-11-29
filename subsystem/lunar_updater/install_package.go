package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// installPackage 下载 → 解压 → 校验 → 事务安装一个更新包。
func installPackage(ctx context.Context, cfg *ReleaseConfig, root string, rel *UpdateRelease, pkg *PackageInfo,
	report func(Progress), transfer func(TransferProgress)) (*State, error) {
	if report == nil {
		report = func(Progress) {}
	}
	if rel == nil || pkg == nil || rel.Index == nil {
		return nil, fmt.Errorf("发布或包信息缺失")
	}
	if pkg.Kind != "update" {
		return nil, fmt.Errorf("更新器只安装 update 包，收到 %s", pkg.Kind)
	}
	if len(pkg.Volumes) == 0 {
		return nil, fmt.Errorf("包 %s 没有分卷清单", pkg.Kind)
	}
	sevenZip, err := findSevenZipFor(root, cfg.SevenZip)
	if err != nil {
		return nil, err
	}

	versionDir := strings.NewReplacer(":", "-", "/", "-").Replace(rel.Index.Version)
	downloadDir := filepath.Join(downloadRoot(root), versionDir, pkg.Kind)
	staging := filepath.Join(stagingRoot(root), versionDir)

	assets := make([]ReleaseAsset, 0, len(pkg.Volumes))
	for _, v := range pkg.Volumes {
		a := findAsset(rel.Assets, v.Name)
		if a == nil {
			return nil, fmt.Errorf("发布中缺少分卷附件: %s", v.Name)
		}
		assets = append(assets, ReleaseAsset{Name: v.Name, Size: v.Size, URL: a.URL, SHA256: v.SHA256})
	}
	downloadRelease := &UpdateRelease{Valid: true, Assets: assets}

	report(Progress{Phase: "download", Message: "开始下载更新包"})
	if err := downloadReleaseAssets(ctx, cfg, downloadRelease, downloadDir, transfer); err != nil {
		return nil, err
	}

	first := filepath.Join(downloadDir, pkg.Volumes[0].Name)
	if err := testArchive(sevenZip, first); err != nil {
		return nil, err
	}

	report(Progress{Phase: "extract", Message: "正在解压并校验"})
	_ = os.RemoveAll(staging)
	if err := extractVolumes(sevenZip, first, staging); err != nil {
		return nil, err
	}

	manifest, files, err := verifyExtracted(staging, rel.Index.Version, pkg.Kind, rel.Index.Channel, report)
	if err != nil {
		return nil, err
	}

	current := currentVersion(root)
	appVersion := ""
	if manifest.Kind == "update" || manifest.Kind == "patch" {
		appVersion = rel.Index.AppVersion
	}

	plan := InstallPlan{
		Target:      root,
		Staging:     staging,
		Backup:      filepath.Join(backupRoot(root), time.Now().Format("20060102-150405")),
		FromVersion: current,
		ToVersion:   manifest.Version,
		AppVersion:  appVersion,
		Component:   manifest.Kind,
		Kind:        manifest.Kind,
		BaseVersion: manifest.BaseVersion,
		Files:       files,
	}

	report(Progress{Phase: "install", Total: len(files), Message: "开始备份并覆盖文件"})
	if err := ApplyPlan(plan, report); err != nil {
		return nil, err
	}

	st, err := readState(root)
	if err != nil {
		return nil, err
	}
	_ = os.RemoveAll(downloadDir)
	_ = os.RemoveAll(filepath.Join(stagingRoot(root), versionDir))
	return st, nil
}

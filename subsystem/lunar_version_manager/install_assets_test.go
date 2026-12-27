package main

import (
	"strings"
	"testing"
)

func TestResolveInstallAssetsIncludesManifest(t *testing.T) {
	rel := &UpdateRelease{
		Assets: []ReleaseAsset{
			{Name: "install-v26.1219.2113.7z.001", Size: 10, URL: "https://example.invalid/install-v26.1219.2113.7z.001"},
			{Name: "install-v26.1219.2113.manifest.json", Size: 20, URL: "https://example.invalid/install-v26.1219.2113.manifest.json"},
		},
	}
	pkg := &PackageInfo{
		ManifestAsset: "install-v26.1219.2113.manifest.json",
		Volumes:       []Volume{{Name: "install-v26.1219.2113.7z.001", Size: 10, SHA256: "abc"}},
	}
	assets, err := resolveInstallAssets(rel, pkg)
	if err != nil {
		t.Fatalf("resolveInstallAssets: %v", err)
	}
	if len(assets) != 2 {
		t.Fatalf("安装资产应包含分卷与清单，实际 %d 个: %+v", len(assets), assets)
	}
	if assets[0].Name != "install-v26.1219.2113.7z.001" || assets[0].SHA256 != "abc" {
		t.Fatalf("分卷资产异常: %+v", assets[0])
	}
	if assets[1].Name != "install-v26.1219.2113.manifest.json" ||
		assets[1].URL != "https://example.invalid/install-v26.1219.2113.manifest.json" ||
		assets[1].Size != 20 {
		t.Fatalf("清单资产未随分卷一起解析: %+v", assets[1])
	}
}

func TestResolveManifestAssetFallsBackToDownloadBase(t *testing.T) {
	rel := &UpdateRelease{}
	pkg := &PackageInfo{
		ManifestAsset: "install-v1.manifest.json",
		DownloadBase:  "https://example.invalid/release/v1/",
		Volumes:       []Volume{{Name: "install-v1.7z.001", Size: 10, SHA256: "abc"}},
	}
	assets, err := resolveInstallAssets(rel, pkg)
	if err != nil {
		t.Fatalf("resolveInstallAssets: %v", err)
	}
	if len(assets) != 2 || !strings.HasSuffix(assets[1].URL, "/release/v1/install-v1.manifest.json") {
		t.Fatalf("清单应回落到 download_base: %+v", assets)
	}
	if _, err := resolveInstallAssets(rel, &PackageInfo{Volumes: pkg.Volumes}); err == nil {
		t.Fatal("缺少 manifest_asset 时应报错")
	}
}

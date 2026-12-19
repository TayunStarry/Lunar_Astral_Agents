package main

import "testing"

func cleanupTestRelease(id int64, tag string, ch string, schema int, pkgs []PackageInfo, assetSize int64) cleanupRelease {
	assets := []giteeAsset{{ID: id*100 + 1, Name: "release.json", Size: 1}}
	for i, pkg := range pkgs {
		for j, v := range pkg.Volumes {
			assets = append(assets, giteeAsset{ID: id*100 + int64(10+i*10+j), Name: v.Name, Size: assetSize})
		}
		if pkg.ManifestAsset != "" {
			assets = append(assets, giteeAsset{ID: id*100 + int64(9+i), Name: pkg.ManifestAsset, Size: 10})
		}
	}
	return cleanupRelease{
		ID: id, Tag: tag, ChannelID: ch, Compatible: true,
		Assets: assets,
		Index:  &ReleaseIndex{Schema: schema, Channel: ch, Version: tag, Packages: pkgs},
	}
}

func exePkg(kind, base string) PackageInfo {
	prefix := kind + "-" + base
	p := PackageInfo{
		Kind: kind, Storage: "gitee", AssetPrefix: prefix,
		ManifestAsset: prefix + ".manifest.json",
		Volumes:       []Volume{{Name: prefix + ".7z.001"}},
		BaseVersion:   base, Scope: []string{"exe"},
	}
	return p
}

func cleanupTestInput(cfg *ManagerConfig, releases []cleanupRelease, target, incomingKind string, keep int, quota, incoming int64) cleanupInput {
	return cleanupInput{
		Releases: releases, Channels: cfg.Channels, TargetChannel: "stable",
		TargetVersion: target, IncomingKind: incomingKind,
		KeepVersions: keep, QuotaBytes: quota, IncomingBytes: incoming,
	}
}

func TestCleanupKeepsRecentWindowAndDropsIncompatibleUpdate(t *testing.T) {
	cfg := testConfig()
	rel1 := cleanupTestRelease(1, "v26.1201.1000", "stable", 3, []PackageInfo{exePkg("install", "")}, 20)
	rel2 := cleanupTestRelease(2, "v26.1201.1001", "stable", 3, []PackageInfo{exePkg("install", ""), exePkg("update", "v26.1201.1000")}, 20)
	rel3 := cleanupTestRelease(3, "v26.1201.1002", "stable", 3, []PackageInfo{exePkg("install", ""), exePkg("update", "v26.1201.1001")}, 20)
	rel4 := cleanupTestRelease(4, "v26.1201.1003", "stable", 3, []PackageInfo{exePkg("install", ""), exePkg("update", "v26.1201.1002")}, 20)
	in := cleanupTestInput(cfg, []cleanupRelease{rel1, rel2, rel3, rel4}, "v26.1201.1004", "update", 2, 0, 0)
	plan, err := planReleaseCleanup(in)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	// keep=2：目标版本占一个名额，只保留最近一个旧版本 v...1003；更早版本整体删除。
	for _, id := range []int64{1, 2, 3} {
		if !containsInt64(plan.DeleteReleaseIDs, id) {
			t.Fatalf("旧版本 %d 应被删除，实际删除 %v", id, plan.DeleteReleaseIDs)
		}
	}
	if containsInt64(plan.DeleteReleaseIDs, 4) {
		t.Fatalf("最近版本不应被删除: %v", plan.DeleteReleaseIDs)
	}
	// v1003 的更新包基准是 v1002，而 v1002 已被清出保留窗口，因此 v1003 的 update 必须移除。
	if idx := plan.Rewrites[4]; idx == nil || len(idx.Packages) != 1 || idx.Packages[0].Kind != "install" {
		t.Fatalf("保留版本的失效更新包应被移除，实际 rewrite=%+v", plan.Rewrites[4])
	}
	foundRemoved := false
	for _, p := range plan.RemovedPackages {
		if p == "v26.1201.1003:update" {
			foundRemoved = true
		}
	}
	if !foundRemoved {
		t.Fatalf("应记录被移除的失效更新包: %v", plan.RemovedPackages)
	}
}

func TestCleanupDropsOldSchemaAndShrinksToQuota(t *testing.T) {
	cfg := testConfig()
	old := cleanupTestRelease(1, "v26.1201.1000", "stable", 2, []PackageInfo{exePkg("install", "")}, 20)
	r2 := cleanupTestRelease(2, "v26.1201.1001", "stable", 3, []PackageInfo{exePkg("install", "")}, 20)
	r3 := cleanupTestRelease(3, "v26.1201.1002", "stable", 3, []PackageInfo{exePkg("install", "")}, 20)
	r4 := cleanupTestRelease(4, "v26.1201.1003", "stable", 3, []PackageInfo{exePkg("install", "")}, 20)
	in := cleanupTestInput(cfg, []cleanupRelease{old, r2, r3, r4}, "v26.1201.1004", "install", 5, 100, 50)
	plan, err := planReleaseCleanup(in)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if !containsInt64(plan.DeleteReleaseIDs, 1) {
		t.Fatalf("旧 schema 发布应被删除: %v", plan.DeleteReleaseIDs)
	}
	// 总占用约 164B + 50B 超出 100B，按最旧优先继续收缩，只剩最近版本。
	for _, id := range []int64{2, 3} {
		if !containsInt64(plan.DeleteReleaseIDs, id) {
			t.Fatalf("配额循环应继续删除最旧版本 %d: %v", id, plan.DeleteReleaseIDs)
		}
	}
	if containsInt64(plan.DeleteReleaseIDs, 4) {
		t.Fatalf("最近版本应被保留: %v", plan.DeleteReleaseIDs)
	}
	if plan.ProjectedBytes > 100 {
		t.Fatalf("投影占用应不超过配额: %d", plan.ProjectedBytes)
	}
	if plan.FreedBytes <= 0 || len(plan.DeleteReleaseIDs) != 3 {
		t.Fatalf("清理统计异常: %+v", plan)
	}
}

func TestCleanupFailsWithoutDeletingWhenStillOverQuota(t *testing.T) {
	cfg := testConfig()
	rel := cleanupTestRelease(1, "v26.1201.1000", "stable", 3, []PackageInfo{exePkg("install", "")}, 20)
	in := cleanupTestInput(cfg, []cleanupRelease{rel}, "v26.1201.1001", "install", 4, 30, 50)
	plan, err := planReleaseCleanup(in)
	if err == nil || plan != nil {
		t.Fatalf("删到只剩目标仍放不下时应报错且不产生删除计划: plan=%+v err=%v", plan, err)
	}
}

func TestCleanupIncomingSameKindReplaced(t *testing.T) {
	cfg := testConfig()
	r4 := cleanupTestRelease(4, "v26.1201.1003", "stable", 3, []PackageInfo{exePkg("install", ""), exePkg("update", "v26.1201.1002")}, 20)
	in := cleanupTestInput(cfg, []cleanupRelease{r4}, "v26.1201.1003", "update", 3, 0, 0)
	plan, err := planReleaseCleanup(in)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if idx := plan.Rewrites[4]; idx == nil || len(idx.Packages) != 1 || idx.Packages[0].Kind != "install" {
		t.Fatalf("目标版本同类型旧包应视为被本次上传替换: %+v", plan.Rewrites[4])
	}
	if len(plan.DeleteAssets[4]) == 0 {
		t.Fatalf("被替换包的附件应列入删除: %+v", plan.DeleteAssets)
	}
}

func TestCleanupProtectsIncomingUpdateBase(t *testing.T) {
	cfg := testConfig()
	rel2 := cleanupTestRelease(2, "v26.1201.1001", "stable", 3, []PackageInfo{exePkg("install", "")}, 20)
	rel3 := cleanupTestRelease(3, "v26.1201.1002", "stable", 3, []PackageInfo{exePkg("install", ""), exePkg("update", "v26.1201.1001")}, 20)
	in := cleanupTestInput(cfg, []cleanupRelease{rel2, rel3}, "v26.1201.1003", "update", 1, 0, 0)
	in.IncomingBase = "v26.1201.1002"
	plan, err := planReleaseCleanup(in)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if !containsInt64(plan.DeleteReleaseIDs, 2) {
		t.Fatalf("更早的版本应被清理: %v", plan.DeleteReleaseIDs)
	}
	if containsInt64(plan.DeleteReleaseIDs, 3) {
		t.Fatalf("本次更新包依赖的基准版本必须保留: %v", plan.DeleteReleaseIDs)
	}
	// 配额只够保留目标 + 基准时也不得删除基准；放不下应直接报错而不删任何内容。
	tight := cleanupTestInput(cfg, []cleanupRelease{rel2, rel3}, "v26.1201.1003", "update", 1, 80, 55)
	tight.IncomingBase = "v26.1201.1002"
	plan, err = planReleaseCleanup(tight)
	if err == nil || plan != nil {
		t.Fatalf("基准版本受保护且仍超配额时应报错且无删除计划: plan=%+v err=%v", plan, err)
	}
}

func containsInt64(list []int64, want int64) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

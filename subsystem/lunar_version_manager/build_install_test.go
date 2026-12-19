package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testSevenZip(t *testing.T) string {
	t.Helper()
	candidates := []string{
		filepath.Join("..", "..", "local_data", "package", "archive", "7z.exe"),
		`C:\Program Files\7-Zip\7z.exe`,
	}
	for _, c := range candidates {
		if abs, err := filepath.Abs(c); err == nil {
			if info, serr := os.Stat(abs); serr == nil && !info.IsDir() {
				return abs
			}
		}
	}
	t.Skip("未找到 7z，跳过打包集成测试")
	return ""
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestBuildInstallDiffLifecycle(t *testing.T) {
	seven := testSevenZip(t)
	root := seedRoot(t)
	writeTestFile(t, root, "local_data/config/version.json", `{"version":"v26.1201.1000"}`)
	cfg := testConfig()
	cfg.Paths.SevenZip = seven
	cfg.PackLevel = 1

	// 1) 构建整合包基准
	fullRecipe := cfg.recipeForPreset("full")
	fullBuild, err := buildRegular(root, cfg, "full", "v26.1201.1000", fullRecipe, nil)
	if err != nil {
		t.Fatalf("build full: %v", err)
	}
	if fullBuild.Kind != "full" || fullBuild.Files == 0 || len(fullBuild.Volumes) == 0 {
		t.Fatalf("full 构建结果异常: %+v", fullBuild)
	}
	if fullBuild.AppVersion != "v26.1201.1000" {
		t.Fatalf("full app_version 应为目标版本，实际 %s", fullBuild.AppVersion)
	}
	// 根目录临时清单已清理
	if fileExists(filepath.Join(root, manifestFileName)) {
		t.Fatal("打包后根目录不应残留临时清单")
	}
	led, err := loadLedger(root)
	if err != nil || len(led.Builds) != 1 {
		t.Fatalf("账本应记录 1 条构建: %v %+v", err, led)
	}

	// 2) 修改 exe + 新增文档 → 构建差分包
	writeTestFile(t, root, "Lunar_Harness.exe", "harness-exe-v2")
	writeTestFile(t, root, "local_data/references/new.md", "new-doc")
	diffBuild, summary, err := buildDiffForTest(root, cfg, "v26.1201.1001", fullBuild, true)
	if err != nil {
		t.Fatalf("build diff: %v", err)
	}
	if summary.Added != 1 || summary.Changed != 1 {
		t.Fatalf("差分统计错误: added=%d changed=%d unchanged=%d removed=%d", summary.Added, summary.Changed, summary.Unchanged, summary.Removed)
	}
	if diffBuild.Kind != "diff" || diffBuild.BaseVersion != "v26.1201.1000" {
		t.Fatalf("diff 构建元数据错误: %+v", diffBuild)
	}

	// 差分包安装要求当前版本 == 基准版本；先制造不匹配
	writeTestFile(t, root, "local_data/config/version.json", `{"version":"v26.1201.0999"}`)
	err = installLocalBuild(root, cfg, diffBuild, nil)
	if err == nil || !strings.Contains(err.Error(), "差分包要求") {
		t.Fatalf("基准不匹配应拒绝安装，实际: %v", err)
	}
	writeTestFile(t, root, "local_data/config/version.json", `{"version":"v26.1201.1000"}`)

	// 3) 安装差分包 → exe 更新、新文件落地、版本前进
	if err := installLocalBuild(root, cfg, diffBuild, nil); err != nil {
		t.Fatalf("install diff: %v", err)
	}
	if got := readFile(t, filepath.Join(root, "Lunar_Harness.exe")); got != "harness-exe-v2" {
		t.Fatalf("exe 未被差分包更新: %q", got)
	}
	if got := readFile(t, filepath.Join(root, "local_data/references/new.md")); got != "new-doc" {
		t.Fatalf("新增文件未落地: %q", got)
	}
	if cur := currentAppVersion(root); cur != "v26.1201.1001" {
		t.Fatalf("安装后状态版本应为 v26.1201.1001，实际 %s", cur)
	}
	if fileExists(journalPath(root)) {
		t.Fatal("提交后事务日志应被清理")
	}
	st, _ := readState(root)
	if st == nil || st.Components["exe"] != "v26.1201.1001" {
		t.Fatalf("组件状态未更新: %+v", st)
	}

	// 4) 以上一版本为基准构建并安装更新包
	installBase, err := buildRegular(root, cfg, "install", "v26.1201.1001", cfg.recipeForPreset("install"), nil)
	if err != nil {
		t.Fatalf("build install baseline: %v", err)
	}
	if installBase.Kind != "install" {
		t.Fatalf("安装包类型错误: %+v", installBase)
	}
	writeTestFile(t, root, "Lunar_Harness.exe", "harness-exe-v3")
	updateSummary, err := buildUpdatePackage(root, cfg, "v26.1201.1002", installBase, nil)
	if err != nil {
		t.Fatalf("build update: %v", err)
	}
	updateBuild := updateSummary.Result
	if updateBuild == nil {
		t.Fatalf("更新包应包含变化的主程序: %+v", updateSummary)
	}
	if len(updateBuild.Scope) == 0 || updateBuild.Restart != true || updateBuild.BaseVersion != "v26.1201.1001" {
		t.Fatalf("update 构建元数据异常: %+v", updateBuild)
	}
	for _, g := range updateBuild.Scope {
		if !isExecutableGroup(g) {
			t.Fatalf("更新包只应收录可执行层，发现分组 %s", g)
		}
	}
	if err := installLocalBuild(root, cfg, updateBuild, nil); err != nil {
		t.Fatalf("install update: %v", err)
	}
	if cur := currentAppVersion(root); cur != "v26.1201.1002" {
		t.Fatalf("更新后版本应为 v26.1201.1002，实际 %s", cur)
	}

	// 5) 篡改分卷 → 安装被拒绝
	tamperedDir := filepath.Join(root, filepath.FromSlash(updateBuild.OutputDir))
	tamperedVol := filepath.Join(tamperedDir, updateBuild.Volumes[0].Name)
	data, _ := os.ReadFile(tamperedVol)
	data[len(data)-1] ^= 0xFF
	if err := os.WriteFile(tamperedVol, data, 0o644); err != nil {
		t.Fatal(err)
	}
	badBuild := *updateBuild
	err = installLocalBuild(root, cfg, &badBuild, nil)
	if err == nil || !strings.Contains(err.Error(), "校验失败") {
		t.Fatalf("被篡改的分卷应校验失败，实际: %v", err)
	}
	if cur := currentAppVersion(root); cur != "v26.1201.1002" {
		t.Fatalf("失败的安装不应改变版本: %s", cur)
	}
}

func buildDiffForTest(root string, cfg *ManagerConfig, version string, base *BuildResult, scopeAll bool) (*BuildResult, *DiffSummary, error) {
	summary, err := buildDiffPackage(root, cfg, version, base, scopeAll, nil, nil)
	if err != nil {
		return nil, summary, err
	}
	return summary.Result, summary, nil
}

func TestDiffNoChanges(t *testing.T) {
	seven := testSevenZip(t)
	root := seedRoot(t)
	writeTestFile(t, root, "local_data/config/version.json", `{"version":"v26.1201.1000"}`)
	cfg := testConfig()
	cfg.Paths.SevenZip = seven
	cfg.PackLevel = 1
	base, err := buildRegular(root, cfg, "full", "v26.1201.1000", cfg.recipeForPreset("full"), nil)
	if err != nil {
		t.Fatal(err)
	}
	result, summary, err := buildDiffForTest(root, cfg, "v26.1201.1001", base, true)
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	if result != nil || summary.Added != 0 || summary.Changed != 0 {
		t.Fatalf("无变更时不应生成差分包: %+v", summary)
	}
}

func TestApplyPlanRollbackOnFailure(t *testing.T) {
	root := t.TempDir()
	staging := filepath.Join(root, ".update", "staging", "s1")
	writeTestFile(t, root, "a.txt", "old-a")
	writeTestFile(t, root, "b.txt", "old-b")
	writeTestFile(t, staging, "a.txt", "new-a")
	writeTestFile(t, staging, "b.txt", "new-b")
	// 让 b.txt 目标父路径是文件，触发覆盖阶段失败
	writeTestFile(t, root, "c.txt", "keep")
	plan := InstallPlan{
		Target:      root,
		Staging:     staging,
		FromVersion: "v26.1201.1000",
		ToVersion:   "v26.1201.1001",
		Kind:        "update",
		AppVersion:  "v26.1201.1001",
		Files: []FileEntry{
			{Path: "a.txt", Group: "exe", Size: 5, SHA256: "x"},
			{Path: "c.txt/locked.txt", Group: "exe", Size: 5, SHA256: "x"},
		},
	}
	writeTestFile(t, staging, "c.txt/locked.txt", "locked")
	// validatePlan 的 staged 检查通过，但 buildJournal 会发现目标父路径不是目录
	err := ApplyPlan(plan, nil)
	if err == nil {
		t.Fatal("目标路径冲突应导致安装失败")
	}
	if got := readFile(t, filepath.Join(root, "a.txt")); got != "old-a" {
		t.Fatalf("安装不应在计划阶段改动文件: %q", got)
	}

	// 构造已进入覆盖阶段的事务，验证确定性回滚
	j, err := buildJournal(InstallPlan{
		Target:      root,
		Staging:     writeStaging(t, root, map[string]string{"a.txt": "new-a", "d.txt": "new-d"}),
		FromVersion: "v26.1201.1000",
		ToVersion:   "v26.1201.1001",
		Kind:        "update",
		AppVersion:  "v26.1201.1001",
		Files: []FileEntry{
			{Path: "a.txt", Group: "exe", Size: 5, SHA256: "x"},
			{Path: "d.txt", Group: "exe", Size: 5, SHA256: "x"},
		},
	})
	if err != nil {
		t.Fatalf("buildJournal: %v", err)
	}
	if err := saveJournal(root, j); err != nil {
		t.Fatal(err)
	}
	j.Phase = phaseApplying
	if err := saveJournal(root, j); err != nil {
		t.Fatal(err)
	}
	for _, f := range j.Files {
		if f.HadOld {
			if err := backupOne(j, f); err != nil {
				t.Fatalf("backupOne: %v", err)
			}
		}
		if err := applyOne(j, f); err != nil {
			t.Fatalf("applyOne: %v", err)
		}
	}
	if err := writeState(root, j.StateAfter); err != nil {
		t.Fatal(err)
	}
	if readFile(t, filepath.Join(root, "a.txt")) != "new-a" {
		t.Fatal("前置条件：a.txt 应已被覆盖")
	}

	recovered, err := RecoverOnStart(root)
	if err != nil || !recovered {
		t.Fatalf("RecoverOnStart: recovered=%v err=%v", recovered, err)
	}
	if got := readFile(t, filepath.Join(root, "a.txt")); got != "old-a" {
		t.Fatalf("回滚后 a.txt 应恢复旧内容: %q", got)
	}
	if fileExists(filepath.Join(root, "d.txt")) {
		t.Fatal("回滚后新增文件 d.txt 应被移除")
	}
	if st, _ := readState(root); st != nil {
		t.Fatalf("回滚后不应保留安装状态: %+v", st)
	}
	if fileExists(journalPath(root)) {
		t.Fatal("回滚后事务日志应被清理")
	}
}

func writeStaging(t *testing.T, root string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(root, ".update", "staging", "s-"+newNonce())
	for rel, content := range files {
		writeTestFile(t, dir, rel, content)
	}
	return dir
}

func TestUploadPolicy(t *testing.T) {
	cfg := testConfig()
	if reason := cfg.uploadBlockReason(&BuildResult{Kind: "full", Bytes: 10, Scope: []string{"exe", "engine"}}); reason == "" {
		t.Fatal("完整包按策略应仅本地交付")
	}
	if reason := cfg.uploadBlockReason(&BuildResult{Kind: "diff", Bytes: 301 * 1024 * 1024, Scope: []string{"exe"}}); reason == "" {
		t.Fatal("超大差分包应仅本地交付")
	}
	if reason := cfg.uploadBlockReason(&BuildResult{Kind: "diff", Bytes: 10, BaseVersion: "v1", Scope: []string{"exe", "engine"}}); reason == "" {
		t.Fatal("含引擎的差分包应仅本地交付")
	}
	if reason := cfg.uploadBlockReason(&BuildResult{Kind: "install", Bytes: 10, Scope: []string{"exe", "manager", "apk"}}); reason != "" {
		t.Fatalf("纯可执行层安装包应允许上传，实际被拒: %s", reason)
	}
	if reason := cfg.uploadBlockReason(&BuildResult{Kind: "patch", Bytes: 10, Scope: []string{"exe"}}); reason != "" {
		t.Fatalf("补丁包应允许上传，实际被拒: %s", reason)
	}
	if reason := cfg.uploadBlockReason(&BuildResult{Kind: "update", Bytes: 10, BaseVersion: "v1", Scope: []string{"exe"}}); reason != "" {
		t.Fatalf("带基准的可执行层更新包应允许上传，实际被拒: %s", reason)
	}
	if reason := cfg.uploadBlockReason(&BuildResult{Kind: "update", Bytes: 10, Scope: []string{"exe"}}); reason == "" {
		t.Fatal("缺少基准版本的更新包必须拒绝上传")
	}
	if reason := cfg.uploadBlockReason(&BuildResult{Kind: "custom", Bytes: 10, Scope: []string{"exe", "engine"}}); reason == "" {
		t.Fatal("含引擎的自定义组合必须仅本地")
	}
	if reason := cfg.uploadBlockReason(&BuildResult{Kind: "diff", Bytes: 10, BaseVersion: "v1", Scope: []string{"exe", "docs"}}); reason != "" {
		t.Fatalf("小体积可执行层差分包应允许上传，实际被拒: %s", reason)
	}
}

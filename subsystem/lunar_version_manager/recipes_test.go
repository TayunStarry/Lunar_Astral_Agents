package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func testConfig() *ManagerConfig {
	cfg := &ManagerConfig{
		Channel: "stable",
		Repo:    &RepoConfig{Owner: "o", Repo: "r", Branch: "main"},
		Paths: PathsConfig{
			Exe: "Lunar_Harness.exe", ArtStudio: "Lunar_ArtStudio.exe", Apk: "Lunar_Android.apk",
			Manager:   "Lunar_VersionManager.exe",
			EngineDir: "local_data/engine", ModelsDir: "local_data/models",
			DocsDir: "local_data/references", ExtensionsDir: "local_data/package",
			OutputDir: ".update/packages",
		},
		Online:          OnlineConfig{LocalOnlyKinds: []string{"backup"}, LocalOnlyOverMB: 300},
		Storage:         StorageConfig{QuotaMB: 1024, VolumeMB: 95},
		DownloadRetries: 1, DownloadTimeoutSecs: 60,
	}
	applyConfigDefaults(cfg)
	return cfg
}

func seedRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"Lunar_Harness.exe":                            "harness-exe",
		"Lunar_ArtStudio.exe":                          "art-studio-exe",
		"Lunar_Android.apk":                            "apk",
		"Lunar_VersionManager.exe":                     "manager",
		"local_data/engine/selenode_runtime.dll":       "dll-v1",
		"local_data/engine/ffmpeg/ffmpeg.exe":          "ffmpeg",
		"local_data/engine/ffmpeg/ffprobe.exe":         "ffprobe",
		"local_data/engine/7zip/7z.exe":                "7z",
		"local_data/engine/7zip/7z.dll":                "7z-dll",
		"local_data/engine/7zip/License.txt":           "7z-license",
		"local_data/engine/7zip/readme.txt":            "7z-readme",
		"local_data/engine/readme.txt":                 "not included by engine filter",
		"local_data/engine/cublas64_13.dll":            "cuda",
		"local_data/models/qwen.gguf":                  "gguf-model",
		"local_data/references/guide.md":               "doc",
		"local_data/config/version_manager.yaml":       "token: secret",
		"local_data/package/archive/lunar.export.ltpx": "exported-package",
		"local_data/package/ext.md":                    "ext",
		"LICENSE":                                      "license",
	}
	for rel, content := range files {
		writeTestFile(t, root, rel, content)
	}
	return root
}

func TestHardExcluded(t *testing.T) {
	for _, rel := range []string{
		"local_data/config/version_manager.yaml",
		"local_data/logs/manager/x.log",
		".update/state.json",
		".update/ledger.json",
		"environment/training/models/base",
		".git/config",
		"local_data/package/archive/lunar.export.ltpx",
		"local_data/models/qwen.gguf",
		"somewhere/weights.gguf",
		"local_data/models/vision.safetensors",
		"foo/bar.log",
		"download.7z.part",
		"local_data/config/version.json",
		".lunar_package_manifest.json",
	} {
		if !isHardExcludedRel(rel) {
			t.Errorf("应被安全硬排除: %s", rel)
		}
	}
	for _, rel := range []string{
		"Lunar_Harness.exe",
		"local_data/engine/selenode_runtime.dll",
		"local_data/engine/7zip/7z.exe",
		"docs/a.md",
	} {
		if isHardExcludedRel(rel) {
			t.Errorf("不应被排除: %s", rel)
		}
	}
}

func TestLegacyConfigDefaultsArtStudio(t *testing.T) {
	cfg := &ManagerConfig{}
	applyConfigDefaults(cfg)
	if cfg.Paths.ArtStudio != "Lunar_ArtStudio.exe" {
		t.Fatalf("旧配置缺少 art_studio 路径时应回落到 Lunar_ArtStudio.exe，实际 %q", cfg.Paths.ArtStudio)
	}
	if got := (&App{cfg: cfg}).groupForPath("Lunar_ArtStudio.exe"); got != "art_studio" {
		t.Fatalf("默认路径的档案分组错误: %q", got)
	}
}

func TestInstallPresetRecipe(t *testing.T) {
	root := seedRoot(t)
	cfg := testConfig()
	entries, err := enumerateRecipe(root, cfg.recipeForPreset("install"), nil)
	if err != nil {
		t.Fatalf("enumerate install: %v", err)
	}
	got := map[string]string{}
	for _, e := range entries {
		got[e.Path] = e.Group
	}
	want := map[string]string{
		"Lunar_Harness.exe":              "exe",
		"Lunar_ArtStudio.exe":            "art_studio",
		"Lunar_VersionManager.exe":       "manager",
		"Lunar_Android.apk":              "apk",
		"local_data/references/guide.md": "docs",
	}
	for p, g := range want {
		if got[p] != g {
			t.Errorf("update 预设缺少或分组错误: %s got=%q want=%q", p, got[p], g)
		}
	}
	for _, excluded := range []string{
		"LICENSE",
		"local_data/engine/selenode_runtime.dll",
		"local_data/engine/ffmpeg/ffmpeg.exe",
		"local_data/engine/7zip/7z.exe",
		"local_data/engine/cublas64_13.dll",
		"local_data/engine/readme.txt",
		"local_data/models/qwen.gguf",
		"local_data/config/version_manager.yaml",
	} {
		if _, ok := got[excluded]; ok {
			t.Errorf("update 预设只应收录可执行层，不应包含 %s", excluded)
		}
	}
}

func TestBackupPresetAndExecutableLayer(t *testing.T) {
	root := seedRoot(t)
	cfg := testConfig()
	for _, p := range presetOrder {
		if p == "engine" || p == "update" || p == "diff" || p == "patch" || p == "full" {
			t.Fatalf("非法包类型不应继续存在: %s", p)
		}
	}
	if r := cfg.recipeForPreset("engine"); len(r.Items) != 0 {
		t.Fatalf("engine 不再是正式预设，应返回空配方: %+v", r.Items)
	}
	entries, err := enumerateRecipe(root, cfg.recipeForPreset("backup"), nil)
	if err != nil {
		t.Fatalf("enumerate backup: %v", err)
	}
	seen := map[string]bool{}
	for _, e := range entries {
		seen[e.Path] = true
		if e.Path == "local_data/engine/readme.txt" || e.Path == "local_data/engine/7zip/readme.txt" {
			t.Errorf("引擎过滤应排除 readme.txt: %s", e.Path)
		}
	}
	for _, p := range []string{
		"local_data/engine/cublas64_13.dll",
		"local_data/engine/ffmpeg/ffmpeg.exe",
		"local_data/engine/ffmpeg/ffprobe.exe",
		"local_data/engine/7zip/7z.exe",
		"local_data/engine/7zip/7z.dll",
		"local_data/engine/7zip/License.txt",
		"local_data/package/ext.md",
	} {
		if !seen[p] {
			t.Errorf("full 预设应包含 %s", p)
		}
	}
	for _, p := range []string{
		"LICENSE",
		"local_data/models/qwen.gguf",
		"local_data/config/version_manager.yaml",
		"local_data/package/archive/lunar.export.ltpx",
	} {
		if seen[p] {
			t.Errorf("full 预设绝不能包含 %s", p)
		}
	}
	for _, g := range groupOrder {
		if g == "licenses" {
			t.Fatal("许可证已内嵌二进制，不应继续作为独立打包分组")
		}
	}

	install, err := enumerateRecipe(root, cfg.recipeForPreset("install"), nil)
	if err != nil {
		t.Fatalf("enumerate install: %v", err)
	}
	installSeen := map[string]bool{}
	for _, e := range install {
		installSeen[e.Path] = true
	}
	for _, p := range []string{"local_data/engine/selenode_runtime.dll", "local_data/engine/cublas64_13.dll", "local_data/package/ext.md"} {
		if installSeen[p] {
			t.Errorf("安装包不应包含引擎或扩展: %s", p)
		}
	}
	if !installSeen["Lunar_Harness.exe"] || !installSeen["Lunar_VersionManager.exe"] || !installSeen["Lunar_ArtStudio.exe"] {
		t.Errorf("安装包应包含可执行层（含艺术工坊）: %v", installSeen)
	}
	app := &App{cfg: cfg}
	if got := app.groupForPath("Lunar_ArtStudio.exe"); got != "art_studio" {
		t.Fatalf("艺术工坊分组错误: %q", got)
	}
}

func TestCustomComposition(t *testing.T) {
	root := seedRoot(t)
	recipe := &Recipe{Preset: "custom", Items: []RecipeItem{
		{Path: "Lunar_Harness.exe", Kind: "file", Group: "exe"},
		{Path: "local_data/engine", Kind: "dir", Group: "engine", Include: []string{"*.dll"}, Exclude: []string{"cublas*"}},
		{Path: "local_data/references/guide.md", Kind: "file", Group: "docs"},
		{Path: "local_data/models/qwen.gguf", Kind: "file", Group: "custom"},
		{Path: "local_data/config/version_manager.yaml", Kind: "file", Group: "custom"},
	}}
	entries, err := enumerateRecipe(root, recipe, nil)
	if err != nil {
		t.Fatalf("enumerate custom: %v", err)
	}
	got := map[string]string{}
	for _, e := range entries {
		got[e.Path] = e.Group
	}
	if len(got) != 4 {
		t.Fatalf("自定义应恰有 4 个文件，实际 %v", got)
	}
	if got["local_data/engine/selenode_runtime.dll"] != "engine" ||
		got["local_data/engine/7zip/7z.dll"] != "engine" ||
		got["local_data/references/guide.md"] != "docs" ||
		got["Lunar_Harness.exe"] != "exe" {
		t.Fatalf("分组不符: %v", got)
	}
	if _, ok := got["local_data/models/qwen.gguf"]; ok {
		t.Fatalf("模型文件不应进入安装包")
	}
	if _, ok := got["local_data/config/version_manager.yaml"]; ok {
		t.Fatalf("安全硬排除失效：配置被纳入打包")
	}
}

func TestPresetCatalogNormalized(t *testing.T) {
	want := []struct {
		id    string
		label string
	}{
		{"install", "安装包"},
		{"backup", "备份包"},
		{"custom", "自定义"},
	}
	if len(presetOrder) != len(want) {
		t.Fatalf("打包预设应恰有 %d 种，实际 %v", len(want), presetOrder)
	}
	seenLabels := map[string]bool{}
	seenDesc := map[string]bool{}
	for i, w := range want {
		if presetOrder[i] != w.id {
			t.Fatalf("预设顺序不符: got %s want %s", presetOrder[i], w.id)
		}
		if got := presetLabel(w.id); got != w.label {
			t.Fatalf("预设 %s 名称不符: got %q want %q", w.id, got, w.label)
		}
		desc := presetDescription(w.id)
		if strings.TrimSpace(desc) == "" {
			t.Fatalf("预设 %s 缺少描述", w.id)
		}
		if seenLabels[w.label] || seenDesc[desc] {
			t.Fatalf("预设名称或描述重复: %s %q", w.id, desc)
		}
		seenLabels[w.label] = true
		seenDesc[desc] = true
	}
	for _, old := range []string{"update", "diff", "patch", "full"} {
		if containsPreset(old) {
			t.Fatalf("非法旧包类型仍在预设中: %s", old)
		}
	}
	cfg := testConfig()
	if got := presetPublishPolicy("install"); got != "gitee" {
		t.Fatalf("安装包发布策略不符: %s", got)
	}
	if got := presetPublishPolicy("backup"); got != "local" {
		t.Fatalf("备份包发布策略不符: %s", got)
	}
	if got := presetPublishPolicy("custom"); got != "conditional" {
		t.Fatalf("自定义发布策略不符: %s", got)
	}
	backup := cfg.recipeForPreset("backup")
	hasEngine := false
	for _, it := range backup.Items {
		if it.Group == "engine" {
			hasEngine = true
		}
	}
	if !hasEngine {
		t.Fatal("备份包应包含推理引擎")
	}
	for _, it := range cfg.recipeForPreset("install").Items {
		if it.Group == "engine" || it.Group == "extensions" {
			t.Fatalf("安装包不应包含引擎或扩展: %+v", it)
		}
	}
}

func TestRequiredMissingFails(t *testing.T) {
	root := seedRoot(t)
	if err := os.Remove(filepath.Join(root, "Lunar_Harness.exe")); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig()
	if _, err := enumerateRecipe(root, cfg.recipeForPreset("install"), nil); err == nil {
		t.Fatal("缺少必需素材应报错")
	}
}

func TestEmptyCustomRecipeFails(t *testing.T) {
	root := t.TempDir()
	cfg := testConfig()
	if _, err := enumerateRecipe(root, cfg.recipeForPreset("custom"), nil); err == nil {
		t.Fatal("空自定义应报错")
	}
}

func TestSafeJoin(t *testing.T) {
	root := t.TempDir()
	if _, err := safeJoin(root, "a/b.txt"); err != nil {
		t.Fatalf("正常相对路径被拒: %v", err)
	}
	for _, bad := range []string{"", "../x", "a/../../x", "/etc/passwd", `C:\Windows\win.ini`, `\\server\share\x`} {
		if _, err := safeJoin(root, bad); err == nil {
			t.Errorf("非法路径应被拒绝: %q", bad)
		}
	}
}

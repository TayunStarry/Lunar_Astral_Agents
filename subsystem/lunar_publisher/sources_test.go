package main

// sources_test.go 校验发布包清单包含主程序之外的发布器、更新器与 APK。
//
// 历史故障：hardExcluded 曾把 Lunar_Publisher.exe / Lunar_Updater.exe 一律排除，
// 且 full/update/diff 只枚举主程序与引擎/模型，导致更新包、整合包、差分包里
// 都没有发布器、更新器与安卓安装包。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writeTestFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return abs
}

func testPublisherConfig() *PublisherConfig {
	return &PublisherConfig{Paths: PathsConfig{
		Exe:           "Lunar_Harness.exe",
		Apk:           "Lunar_Android.apk",
		Updater:       "Lunar_Updater.exe",
		Publisher:     "Lunar_Publisher.exe",
		EngineDir:     "local_data/engine",
		ModelsDir:     "local_data/models",
		DocsDir:       "local_data/references",
		ExtensionsDir: "local_data/package",
	}}
}

func seedReleaseFiles(t *testing.T, root string) {
	t.Helper()
	writeTestFile(t, root, "Lunar_Harness.exe", "harness-binary")
	writeTestFile(t, root, "Lunar_Android.apk", "apk-binary")
	writeTestFile(t, root, "Lunar_Updater.exe", "updater-binary")
	writeTestFile(t, root, "Lunar_Publisher.exe", "publisher-binary")
	writeTestFile(t, root, "local_data/engine/selenode_runtime_1.dll", "dll-binary")
	writeTestFile(t, root, "local_data/references/guide.md", "doc")
}

func pathsByGroup(entries []FileEntry) map[string]string {
	out := map[string]string{}
	for _, e := range entries {
		out[e.Path] = e.Group
	}
	return out
}

// TestEnumerateSourcesShipsAuxExecutables full 与 update 都必须带上
// 主程序、APK、更新器、发布器四类发布产物。
func TestEnumerateSourcesShipsAuxExecutables(t *testing.T) {
	root := t.TempDir()
	seedReleaseFiles(t, root)
	cfg := testPublisherConfig()

	for _, kind := range []string{"full", "update"} {
		entries, err := enumerateSources(root, cfg, kind, "", nil)
		if err != nil {
			t.Fatalf("%s 包枚举失败: %v", kind, err)
		}
		got := pathsByGroup(entries)
		wants := map[string]string{
			"Lunar_Harness.exe":   "exe",
			"Lunar_Android.apk":   "apk",
			"Lunar_Updater.exe":   "updater",
			"Lunar_Publisher.exe": "publisher",
		}
		for path, group := range wants {
			if got[path] != group {
				t.Fatalf("%s 包缺少 %s（组应为 %s，实际 %q）", kind, path, group, got[path])
			}
		}
	}
}

// TestEnumerateSourcesDiffIncludesNewAuxExecutables 差分包以旧整合包清单为基准，
// 旧清单没有的发布器/更新器/APK 必须作为新增文件进入差分包。
func TestEnumerateSourcesDiffIncludesNewAuxExecutables(t *testing.T) {
	root := t.TempDir()
	seedReleaseFiles(t, root)
	cfg := testPublisherConfig()

	exePath := filepath.Join(root, "Lunar_Harness.exe")
	exeSum, err := hashFileSHA256(exePath)
	if err != nil {
		t.Fatal(err)
	}
	dllPath := filepath.Join(root, "local_data", "engine", "selenode_runtime_1.dll")
	dllSum, err := hashFileSHA256(dllPath)
	if err != nil {
		t.Fatal(err)
	}
	base := Manifest{Schema: 1, Kind: "full", Version: "v26.1128.1900"}
	base.Files = []FileEntry{
		{Path: "Lunar_Harness.exe", Group: "exe", SHA256: exeSum},
		{Path: "local_data/engine/selenode_runtime_1.dll", Group: "engine", SHA256: dllSum},
	}
	raw, err := json.Marshal(&base)
	if err != nil {
		t.Fatal(err)
	}
	basePath := writeTestFile(t, root, ".publish/base-manifest.json", string(raw))

	entries, err := enumerateSources(root, cfg, "diff", basePath, nil)
	if err != nil {
		t.Fatalf("差分包枚举失败: %v", err)
	}
	got := pathsByGroup(entries)
	for _, path := range []string{"Lunar_Android.apk", "Lunar_Updater.exe", "Lunar_Publisher.exe"} {
		if _, ok := got[path]; !ok {
			t.Fatalf("差分包缺少 %s", path)
		}
	}
	if _, ok := got["Lunar_Harness.exe"]; ok {
		t.Fatal("未变化的主程序不应进入差分包")
	}
	if _, ok := got["local_data/engine/selenode_runtime_1.dll"]; ok {
		t.Fatal("未变化的引擎 DLL 不应进入差分包")
	}
}

// TestEnumerateSourcesRequiresAuxExecutables 发布器/更新器缺失时必须直接报错，
// 不能静默生成一个缺文件的包。
func TestEnumerateSourcesRequiresAuxExecutables(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "Lunar_Harness.exe", "harness-binary")
	cfg := testPublisherConfig()
	if _, err := enumerateSources(root, cfg, "full", "", nil); err == nil {
		t.Fatal("APK/更新器/发布器缺失时应报错")
	}
}

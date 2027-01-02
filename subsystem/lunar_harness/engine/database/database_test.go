package database

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestFolderForAndPaths(t *testing.T) {
	cases := map[string]string{
		"月华.bin":             BinDirName,
		"character.db":       DBDirName,
		"character.db-wal":   DBDirName,
		"character.db-shm":   DBDirName,
		"handles.db-journal": DBDirName,
		"messages.json":      JSONDirName,
		"desktop_key.txt":    TextDirName,
		"data.SQLITE":        DBDirName,
		"backup.sqlite3-shm": DBDirName,
		"voice.mp3":          "mp3",
		"noext":              MiscDirName,
		"weird.bad!ext":      MiscDirName,
		"UPPER.JSON":         JSONDirName,
	}
	for name, want := range cases {
		if got := FolderFor(name); got != want {
			t.Fatalf("FolderFor(%q) = %q，期望 %q", name, got, want)
		}
	}

	local := t.TempDir()
	if got, want := PathFor(local, "messages.json"), filepath.Join(local, "database", "json", "messages.json"); got != want {
		t.Fatalf("PathFor = %q，期望 %q", got, want)
	}
	if got, want := RelFor("character.db"), "database/db/character.db"; got != want {
		t.Fatalf("RelFor = %q，期望 %q", got, want)
	}
	if got, want := KVDir(local), filepath.Join(local, "database", "kv"); got != want {
		t.Fatalf("KVDir = %q，期望 %q", got, want)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateMovesBySuffixAndKeepsKV(t *testing.T) {
	local := t.TempDir()
	root := Root(local)
	files := map[string]string{
		"character.db":                 "db",
		"character.db-wal":             "wal",
		"character.db-shm":             "shm",
		"messages.json":                "messages",
		"model_stats.json":             "stats",
		"desktop_key.txt":              "key",
		"life/life_state.json":         "life",
		"life/tick_state.json":         "tick",
		"memory/月华.bin":                "bin1",
		"memory/memory_topics.json":    "topics",
		"memory/memory_layout.json":    "obsolete",
		"memory/user_impressions.json": "impressions",
		"persona/route_state.json":     "route",
		"pet/pet_state.json":           "pet",
		"system/location.json":         "location",
		"kv/blocks/aa/bb":              "block",
		"kv/entries/owner-key.man":     "manifest",
		"kv/tmp/scratch.tmp":           "tmp",
	}
	for rel, content := range files {
		writeFile(t, filepath.Join(root, filepath.FromSlash(rel)), content)
	}

	report, err := Migrate(local)
	if err != nil {
		t.Fatalf("迁移失败: %v", err)
	}
	if len(report.Moved) != 14 {
		t.Fatalf("应迁移 14 个非 kv 文件，实际 %d: %+v", len(report.Moved), report.Moved)
	}
	if !reflect.DeepEqual(report.Removed, []string{"memory/memory_layout.json"}) {
		t.Fatalf("应移除旧记忆库升级标记，实际 %v", report.Removed)
	}

	expected := map[string]string{
		"db/character.db":            "db",
		"db/character.db-wal":        "wal",
		"db/character.db-shm":        "shm",
		"json/messages.json":         "messages",
		"json/model_stats.json":      "stats",
		"txt/desktop_key.txt":        "key",
		"json/life_state.json":       "life",
		"json/tick_state.json":       "tick",
		"bin/月华.bin":                 "bin1",
		"json/memory_topics.json":    "topics",
		"json/user_impressions.json": "impressions",
		"json/route_state.json":      "route",
		"json/pet_state.json":        "pet",
		"json/location.json":         "location",
		"kv/blocks/aa/bb":            "block",
		"kv/entries/owner-key.man":   "manifest",
		"kv/tmp/scratch.tmp":         "tmp",
	}
	for rel, content := range expected {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", rel, err)
		}
		if string(raw) != content {
			t.Fatalf("%s 内容 = %q，期望 %q", rel, string(raw), content)
		}
	}
	for _, legacy := range []string{"life", "memory", "persona", "pet", "system"} {
		if _, err := os.Stat(filepath.Join(root, legacy)); !os.IsNotExist(err) {
			t.Fatalf("旧目录 %s 应被清理，stat err=%v", legacy, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "memory_layout.json")); !os.IsNotExist(err) {
		t.Fatalf("旧记忆库升级标记不应进入新 json 目录: %v", err)
	}
	for _, dir := range []string{"bin", "db", "json", "txt"} {
		if info, err := os.Stat(filepath.Join(root, dir)); err != nil || !info.IsDir() {
			t.Fatalf("标准目录 %s 应存在: %v", dir, err)
		}
	}

	// 幂等：第二次迁移不再移动或删除任何内容。
	second, err := Migrate(local)
	if err != nil {
		t.Fatalf("二次迁移失败: %v", err)
	}
	if len(second.Moved) != 0 || len(second.Removed) != 0 || len(second.RemovedDirs) != 0 {
		t.Fatalf("二次迁移应为空操作: %+v", second)
	}
}

func TestMigrateFreshDirectoryCreatesLayout(t *testing.T) {
	local := t.TempDir()
	report, err := Migrate(local)
	if err != nil {
		t.Fatalf("首次初始化失败: %v", err)
	}
	if len(report.Moved) != 0 {
		t.Fatalf("空目录不应产生迁移: %+v", report)
	}
	for _, dir := range []string{"bin", "db", "json", "txt"} {
		if info, err := os.Stat(filepath.Join(Root(local), dir)); err != nil || !info.IsDir() {
			t.Fatalf("首次初始化应创建 %s: %v", dir, err)
		}
	}
}

func TestMigrateConflictAbortsWithoutMoving(t *testing.T) {
	local := t.TempDir()
	root := Root(local)
	writeFile(t, filepath.Join(root, "messages.json"), "old-root")
	writeFile(t, filepath.Join(root, "life", "messages.json"), "old-life")

	if _, err := Migrate(local); err == nil {
		t.Fatal("同名文件迁移冲突应报错")
	}
	if _, err := os.Stat(filepath.Join(root, "messages.json")); err != nil {
		t.Fatalf("冲突时源文件应保持原样: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "life", "messages.json")); err != nil {
		t.Fatalf("冲突时源文件应保持原样: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "json")); !os.IsNotExist(err) {
		t.Fatalf("冲突时不应创建或写入目标目录: %v", err)
	}
}

func TestMigrateExistingTargetConflict(t *testing.T) {
	local := t.TempDir()
	root := Root(local)
	writeFile(t, filepath.Join(root, "db", "character.db"), "new")
	writeFile(t, filepath.Join(root, "character.db"), "old")

	if _, err := Migrate(local); err == nil {
		t.Fatal("目标文件已存在时应报错，不能覆盖")
	}
	raw, _ := os.ReadFile(filepath.Join(root, "db", "character.db"))
	if string(raw) != "new" {
		t.Fatalf("目标文件不应被覆盖: %q", raw)
	}
}

package resource

// path_test.go 钉住 LocalDir 与产物路径的相对化行为。

import (
	"LunarSubsystem/LunarHarness/engine/pathutil"
	"os"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
)

// TestRelativeToLocalDirAcceptsRelativePath 钉住本地相对入口：
// 引擎直写产物在多数组装里拿到的是 local_data/... 这种相对路径，
// 若只做「绝对 LocalDir × 相对路径」的 filepath.Rel，登记会静默失败。
func TestRelativeToLocalDirAcceptsRelativePath(t *testing.T) {
	oldDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(oldDir) }()

	oldLocal := config.LocalDir
	config.LocalDir = "local_data"
	defer func() { config.LocalDir = oldLocal }()

	if err := os.MkdirAll("local_data/multimedia/generated", 0o755); err != nil {
		t.Fatal(err)
	}
	rel, ok := pathutil.RelativeToLocalDir("local_data/multimedia/generated/a.png")
	if !ok || rel != "multimedia/generated/a.png" {
		t.Fatalf("相对产物路径应能相对化：ok=%v rel=%q", ok, rel)
	}
}

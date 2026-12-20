package pathutil

import (
	"os"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
)

func TestNormalizeRel(t *testing.T) {
	cases := map[string]string{
		"":                    "",
		".":                   "",
		"/":                   "",
		"  multimedia/a.png ": "multimedia/a.png",
		"multimedia\\a.png":   "multimedia/a.png",
		"/multimedia/./a.png": "multimedia/a.png",
		"multimedia//sub/a":   "multimedia/sub/a",
	}
	for in, want := range cases {
		if got := NormalizeRel(in); got != want {
			t.Errorf("NormalizeRel(%q) = %q，期望 %q", in, got, want)
		}
	}
}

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
	rel, ok := RelativeToLocalDir("local_data/multimedia/generated/a.png")
	if !ok || rel != "multimedia/generated/a.png" {
		t.Fatalf("相对产物路径应能相对化：ok=%v rel=%q", ok, rel)
	}
	// 越界路径必须拒绝
	if _, ok := RelativeToLocalDir("../outside.png"); ok {
		t.Fatal("越出 LocalDir 的路径不应通过")
	}
	if _, ok := RelativeToLocalDir(".."); ok {
		t.Fatal(".. 不应通过")
	}
}

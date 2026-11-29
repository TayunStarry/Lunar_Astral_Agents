package main

import (
	"os"
	"testing"
)

func TestRealRootUpdateIncludesAux(t *testing.T) {
	root := os.Getenv("LUNAR_REAL_ROOT")
	if root == "" {
		t.Skip("未设置 LUNAR_REAL_ROOT")
	}
	cfg, err := loadPublisherConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := enumerateSources(root, cfg, "update", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, e := range entries {
		found[e.Path] = e.Group
	}
	for _, want := range []string{"Lunar_Harness.exe", "Lunar_Android.apk", "Lunar_Updater.exe", "Lunar_Publisher.exe"} {
		if found[want] == "" {
			t.Fatalf("真实根目录 update 清单缺少 %s", want)
		}
		t.Logf("OK %-24s group=%s", want, found[want])
	}
	t.Logf("update 文件总数 %d", len(entries))
}

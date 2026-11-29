package bilibili

// allow_test.go 发布开关默认关闭，且以配置文件为唯一事实来源。

import (
	"os"
	"path/filepath"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
)

func TestAllowPublishFollowsConfig(t *testing.T) {
	previous := config.LocalDir
	config.LocalDir = t.TempDir()
	t.Cleanup(func() { config.LocalDir = previous })

	if AllowPublish() {
		t.Fatal("缺少配置文件时应默认关闭发布")
	}

	dir := filepath.Join(config.LocalDir, "config")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("创建配置目录失败: %v", err)
	}
	file := filepath.Join(dir, "bilibili.yaml")
	if err := os.WriteFile(file, []byte("allow_publish: true\n"), 0o644); err != nil {
		t.Fatalf("写入配置失败: %v", err)
	}
	if !AllowPublish() {
		t.Fatal("allow_publish: true 时应允许发布")
	}

	if err := os.WriteFile(file, []byte("allow_publish: false\n"), 0o644); err != nil {
		t.Fatalf("写入配置失败: %v", err)
	}
	if AllowPublish() {
		t.Fatal("allow_publish: false 时应关闭发布")
	}
}

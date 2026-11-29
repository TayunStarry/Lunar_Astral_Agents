package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadPublisherConfigAndDefaults(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "local_data", "config")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	yaml := `schema: 1
channel: beta
repo:
  owner: o
  repo: r
  token: test-token
paths:
  exe: Lunar_Harness.exe
  output_dir: .publish/packages
channels:
  - id: beta
    name: 测试
    tag_prefix: beta-v
    tag_regex: '^beta-v[0-9]{2}\.'
    prerelease: true
`
	if err := os.WriteFile(filepath.Join(dir, "publisher.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadPublisherConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.channel().ID != "beta" || cfg.channel().TagPrefix != "beta-v" {
		t.Fatalf("通道解析错误: %+v", cfg.channel())
	}
	if cfg.Storage.VolumeMB != 95 || cfg.Storage.QuotaMB != 1024 {
		t.Fatalf("默认存储参数错误: %+v", cfg.Storage)
	}
	if !cfg.isLocalOnly("model") || !cfg.isLocalOnly("full") || cfg.isLocalOnly("update") {
		t.Fatal("仅本地类型判定错误")
	}
	if len(cfg.ProgramFiles) != 1 || cfg.ProgramFiles[0] != "Lunar_Harness.exe" {
		t.Fatalf("ProgramFiles 未回填: %v", cfg.ProgramFiles)
	}
}

func TestMigrateLegacyConfigWritesPublisherAndUpdater(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "local_data", "config")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := "gitee_owner: o\ngitee_repo: r\ngitee_token: legacy-token\n"
	if err := os.WriteFile(filepath.Join(dir, "release.yaml"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyConfig(root); err != nil {
		t.Fatal(err)
	}
	pub, err := os.ReadFile(filepath.Join(dir, "publisher.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(pub), "token: legacy-token") {
		t.Fatal("旧令牌未迁移到 publisher.yaml")
	}
	if _, err := os.Stat(filepath.Join(dir, "release.yaml")); !os.IsNotExist(err) {
		t.Fatal("旧 release.yaml 未删除")
	}
	if _, err := os.Stat(filepath.Join(dir, "updater.yaml")); err != nil {
		t.Fatal("updater.yaml 未生成")
	}
}

func TestHardExcludedNeverPacksConfigOrSecrets(t *testing.T) {
	root := t.TempDir()
	cfg := &PublisherConfig{}
	for _, rel := range []string{
		"local_data/config/version.json",
		"local_data/config/publisher.yaml",
		"local_data/config/updater.yaml",
		".update/state.json",
		".publish/ledger.json",
		"local_data/logs/publisher/x.log",
	} {
		if !hardExcluded(root, filepath.Join(root, filepath.FromSlash(rel))) {
			t.Fatalf("应被硬排除: %s", rel)
		}
	}
	for _, rel := range []string{
		"Lunar_Harness.exe",
		"Lunar_Publisher.exe",
		"Lunar_Updater.exe",
		"Lunar_Android.apk",
		"local_data/engine/selenode_runtime_1.dll",
		"local_data/references/10-运行配置与安全.md",
	} {
		if func() bool {
			var _ *PublisherConfig = cfg
			return hardExcluded(root, filepath.Join(root, filepath.FromSlash(rel)))
		}() {
			t.Fatalf("不应被排除: %s", rel)
		}
	}
}

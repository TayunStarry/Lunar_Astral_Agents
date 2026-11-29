package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCompareTagNatural(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v26.1128.1200", "v26.1128.1300", -1},
		{"v26.1128.1300", "v26.1128.1200", 1},
		{"v26.1128.1200", "v26.1128.1200", 0},
		{"beta-v26.1128.1200", "v26.1128.1200", 0},
		{"v2026.11.28-1200", "v26.1128.1200", 0},
	}
	for _, c := range cases {
		if got := CompareTagNatural(c.a, c.b); got != c.want {
			t.Fatalf("CompareTagNatural(%q,%q)=%d want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestLoadUpdaterConfig(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "local_data", "config")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	yaml := `schema: 1
channel: dev
repo:
  owner: o
  repo: r
  read_token: null
channels:
  - id: dev
    name: 开发
    tag_regex: '^dev-v[0-9]{2}\.'
program_files:
  - Lunar_Harness.exe
backup_keep: 5
terminate_grace_seconds: 8
`
	if err := os.WriteFile(filepath.Join(dir, "updater.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadUpdaterConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Channel != "dev" || cfg.channelByID("dev") == nil {
		t.Fatal("通道解析失败")
	}
	if cfg.GiteeOwner != "o" || cfg.GiteeRepo != "r" {
		t.Fatal("仓库字段未填平")
	}
	if cfg.BackupKeep != 5 || cfg.TerminateGraceSeconds != 8 {
		t.Fatalf("默认值覆盖失败: %+v", cfg)
	}
}

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeTestFile 在测试临时目录中写入文件（自动创建父目录）
func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("创建目录失败: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("写入文件失败: %v", err)
	}
}

func TestLoadSequenceDefaultsAndRelativePath(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "boot.exe"), "")
	cfgPath := filepath.Join(dir, "launcher.yaml")
	writeTestFile(t, cfgPath, "items:\n  - boot.exe\n")

	cfg, items, err := loadSequence(cfgPath)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if cfg.MinDelaySeconds != DefaultMinDelaySeconds || cfg.MaxDelaySeconds != DefaultMaxDelaySeconds {
		t.Errorf("缺省等待区间错误: min=%d max=%d", cfg.MinDelaySeconds, cfg.MaxDelaySeconds)
	}
	want := filepath.Join(dir, "boot.exe")
	if len(items) != 1 || items[0] != want {
		t.Errorf("启动项解析错误: got %v want [%s]", items, want)
	}
}

func TestLoadConfigOverridesDelay(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "launcher.yaml")
	writeTestFile(t, cfgPath, "min_delay_seconds: 2\nmax_delay_seconds: 4\nitems: []\n")

	cfg, err := loadConfig(cfgPath)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if cfg.MinDelaySeconds != 2 || cfg.MaxDelaySeconds != 4 {
		t.Errorf("等待区间未生效: min=%d max=%d", cfg.MinDelaySeconds, cfg.MaxDelaySeconds)
	}
}

func TestLoadConfigAcceptsUTF8BOM(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "bom.yaml")
	writeTestFile(t, cfgPath, "\uFEFF"+"items: []\n")

	if _, err := loadConfig(cfgPath); err != nil {
		t.Fatalf("带 BOM 的配置应能解析: %v", err)
	}
}

func TestLoadConfigErrors(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"未知字段", "items: []\ntypo: 1\n", "解析配置失败"},
		{"下限大于上限", "min_delay_seconds: 20\nmax_delay_seconds: 5\nitems: []\n", "等待下限不能大于上限"},
		{"负数等待", "min_delay_seconds: -1\nmax_delay_seconds: 5\nitems: []\n", "等待时间不能为负数"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfgPath := filepath.Join(dir, c.name+".yaml")
			writeTestFile(t, cfgPath, c.content)
			_, err := loadConfig(cfgPath)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("期望错误包含 %q，实际: %v", c.want, err)
			}
		})
	}
}

// TestConfigBaseDir 统一配置目录下的启动项相对仓库根目录解析
func TestConfigBaseDir(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "repo")
	unified := filepath.Join(root, "local_data", "config", ConfigFileName)
	if got := configBaseDir(unified); got != root {
		t.Errorf("统一配置应相对仓库根目录: got %s want %s", got, root)
	}

	custom := filepath.Join(root, "custom", ConfigFileName)
	if got := configBaseDir(custom); got != filepath.Dir(custom) {
		t.Errorf("自定义配置应相对配置文件目录: got %s want %s", got, filepath.Dir(custom))
	}
}

func TestResolveItemsErrors(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "ok.bat"), "")
	writeTestFile(t, filepath.Join(dir, "note.txt"), "")
	if err := os.Mkdir(filepath.Join(dir, "folder.exe"), 0o755); err != nil {
		t.Fatalf("创建目录失败: %v", err)
	}

	cases := []struct {
		name  string
		items []string
		want  string
	}{
		{"空列表", nil, "items 为空"},
		{"空字符串", []string{"  "}, "为空"},
		{"不支持的类型", []string{"note.txt"}, "类型不支持"},
		{"文件不存在", []string{"missing.exe"}, "文件不存在"},
		{"目录", []string{"folder.exe"}, "是目录"},
		{"重复项", []string{"ok.bat", "ok.bat"}, "重复"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := resolveItems(c.items, dir)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("期望错误包含 %q，实际: %v", c.want, err)
			}
		})
	}
}

func TestResolveItemsExpandsEnv(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "app.exe"), "")
	t.Setenv("RUN_SEQ_TEST_DIR", dir)

	items, err := resolveItems([]string{"$RUN_SEQ_TEST_DIR/app.exe"}, "other")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if want := filepath.Join(dir, "app.exe"); items[0] != want {
		t.Errorf("环境变量未展开: got %s want %s", items[0], want)
	}
}

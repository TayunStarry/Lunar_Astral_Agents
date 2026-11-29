package config

// config_test.go 覆盖内嵌默认清单的兜底行为。

import (
	"os"
	"path/filepath"
	"testing"
)

// TestLoadOrCreateDefaultCreatesMissingFile 隔离环境裸启动：models.yaml 不存在时
// 必须写入内置默认清单并成功解析，而不是让整个引擎初始化失败。
func TestLoadOrCreateDefaultCreatesMissingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config", "models.yaml")

	f, created, err := LoadOrCreateDefault(path)
	if err != nil {
		t.Fatalf("缺少 models.yaml 时应使用内置默认清单，实际报错: %v", err)
	}
	if !created {
		t.Fatal("首次缺失应标记为已创建")
	}
	if len(f.Models) == 0 {
		t.Fatal("默认清单没有模型条目")
	}
	info, statErr := os.Stat(path)
	if statErr != nil || info.IsDir() {
		t.Fatalf("默认清单未落盘: %v", statErr)
	}

	// 第二次加载走磁盘文件，不再标记创建
	if _, createdAgain, err := LoadOrCreateDefault(path); err != nil || createdAgain {
		t.Fatalf("已存在的清单不应再次生成: created=%v err=%v", createdAgain, err)
	}
}

// TestLoadOrCreateDefaultKeepsCorruptedFile 清单存在但损坏时不得静默替换。
func TestLoadOrCreateDefaultKeepsCorruptedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "models.yaml")
	if err := os.WriteFile(path, []byte("models: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, created, err := LoadOrCreateDefault(path); err == nil || created {
		t.Fatalf("空清单应报错且不重写，实际 created=%v err=%v", created, err)
	}
	raw, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(raw) != "models: []\n" {
		t.Fatalf("损坏的清单被覆盖: %q", string(raw))
	}
}

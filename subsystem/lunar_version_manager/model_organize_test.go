package main

import (
	"os"
	"path/filepath"
	"testing"
)

func writeBytesTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestOrganizeModelFilesMovesLegacyLayout(t *testing.T) {
	root := t.TempDir()
	writeBytesTestFile(t, filepath.Join(root, "local_data", "config", "models.yaml"), []byte(`models:
  - id: qwen-4-35b-a3b
    kind: vlm
    model: ./local_data/models/text-generation/a.gguf
  - id: qwen-image-2.1
    kind: image
    model: ./local_data/models/image-generation/b.gguf
    upscale: ./local_data/models/image-generation/c.pth
  - id: qwen-tts-3-base
    kind: tts
    model: ./local_data/models/voice-generation/main.gguf
    codec: rootfile.gguf
`))
	models := filepath.Join(root, "local_data", "models")
	writeBytesTestFile(t, filepath.Join(models, "primary_reasoning", "a.gguf"), []byte("a"))
	writeBytesTestFile(t, filepath.Join(models, "primary_reasoning", "pack", "index.txt"), []byte("pack"))
	writeBytesTestFile(t, filepath.Join(models, "image_generation", "b.gguf"), []byte("b"))
	writeBytesTestFile(t, filepath.Join(models, "rootfile.gguf"), []byte("rootfile"))
	writeBytesTestFile(t, filepath.Join(models, "stay.gguf"), []byte("stay"))
	writeBytesTestFile(t, filepath.Join(models, "image_generation", "c.pth"), []byte("old"))
	writeBytesTestFile(t, filepath.Join(models, "image-generation", "c.pth"), []byte("new"))

	cfg := &ManagerConfig{Paths: PathsConfig{ModelsDir: "local_data/models"}}
	res := organizeModelFiles(root, cfg, nil)
	if res.Moved != 4 || res.Conflicts != 1 {
		t.Fatalf("整理统计不符: moved=%d conflicts=%d errors=%v", res.Moved, res.Conflicts, res.Errors)
	}
	if got := readTestFile(t, filepath.Join(models, "text-generation", "a.gguf")); got != "a" {
		t.Fatalf("旧目录模型未迁移: %q", got)
	}
	if got := readTestFile(t, filepath.Join(models, "text-generation", "pack", "index.txt")); got != "pack" {
		t.Fatalf("旧目录附属文件未迁移: %q", got)
	}
	if got := readTestFile(t, filepath.Join(models, "image-generation", "b.gguf")); got != "b" {
		t.Fatalf("旧图像目录未迁移: %q", got)
	}
	if got := readTestFile(t, filepath.Join(models, "voice-generation", "rootfile.gguf")); got != "rootfile" {
		t.Fatalf("根目录模型未按目标路径迁移: %q", got)
	}
	if _, err := os.Stat(filepath.Join(models, "stay.gguf")); err != nil {
		t.Fatal("未识别的根目录文件不应被移动")
	}
	if got := readTestFile(t, filepath.Join(models, "image-generation", "c.pth")); got != "new" {
		t.Fatalf("目标文件不应被覆盖: %q", got)
	}
	if got := readTestFile(t, filepath.Join(models, "image_generation", "c.pth")); got != "old" {
		t.Fatalf("冲突源文件应保留: %q", got)
	}
	if _, err := os.Stat(filepath.Join(models, "primary_reasoning")); !os.IsNotExist(err) {
		t.Fatalf("空的旧分类目录应被清理: %v", err)
	}

	again := organizeModelFiles(root, cfg, nil)
	if again.Moved != 0 {
		t.Fatalf("重复整理不应继续移动文件: %+v", again)
	}
}

func TestOrganizeModelFilesCatalogTargetsAndAmbiguity(t *testing.T) {
	root := t.TempDir()
	models := filepath.Join(root, "local_data", "models")
	writeBytesTestFile(t, filepath.Join(models, "speech_generation", "tok.gguf"), []byte("tok"))
	writeBytesTestFile(t, filepath.Join(models, "dup.gguf"), []byte("dup"))
	cat := &ModelCatalog{Models: []ModelEntry{
		{ID: "voice", Files: []ModelFile{{Target: "local_data/models/voice-generation/tok.gguf"}}},
		{ID: "a", Files: []ModelFile{{Target: "local_data/models/text-generation/dup.gguf"}}},
		{ID: "b", Files: []ModelFile{{Target: "local_data/models/image-generation/dup.gguf"}}},
	}}
	cfg := &ManagerConfig{Paths: PathsConfig{ModelsDir: "local_data/models"}}
	res := organizeModelFiles(root, cfg, cat)
	if res.Moved != 1 {
		t.Fatalf("应只迁移唯一目标文件: %+v", res)
	}
	if got := readTestFile(t, filepath.Join(models, "voice-generation", "tok.gguf")); got != "tok" {
		t.Fatalf("模型目录目标文件未迁移: %q", got)
	}
	if _, err := os.Stat(filepath.Join(models, "dup.gguf")); err != nil {
		t.Fatal("存在多个同名目标时不应移动文件")
	}
}

func TestNewAppOrganizesModelsOnStartup(t *testing.T) {
	root := t.TempDir()
	writeBytesTestFile(t, filepath.Join(root, "local_data", "config", "models.yaml"), []byte(`models:
  - id: demo
    kind: vlm
    model: ./local_data/models/text-generation/a.gguf
`))
	models := filepath.Join(root, "local_data", "models")
	writeBytesTestFile(t, filepath.Join(models, "primary_reasoning", "a.gguf"), []byte("a"))
	cfg := &ManagerConfig{Paths: PathsConfig{ModelsDir: "local_data/models"}}
	if _, err := newApp(root, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(models, "text-generation", "a.gguf")); err != nil {
		t.Fatalf("启动时应自动整理模型文件: %v", err)
	}
}

package assets_embed

// config_test.go 配置模板与生成机制的契约。
//
// 三条行为只有一份实现，必须同时守住：缺失写出、已存在只补缺失键、损坏不覆盖。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestConfigTemplatesParse 每份模板都必须是可解析的 YAML，且与清单一一对应。
func TestConfigTemplatesParse(t *testing.T) {
	specs := ConfigSpecs()
	if len(specs) == 0 {
		t.Fatal("配置清单为空")
	}
	for _, spec := range specs {
		raw, err := ConfigTemplate(spec.Name)
		if err != nil {
			t.Fatalf("%s: 读取模板失败: %v", spec.Name, err)
		}
		var doc any
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("%s: 模板不是合法 YAML: %v", spec.Name, err)
		}
		if doc == nil {
			t.Fatalf("%s: 模板为空文档", spec.Name)
		}
	}
}

// TestEnsureConfigFilesCreatesWithComments 缺失时写出模板，并带上文件头与逐行说明。
func TestEnsureConfigFilesCreatesWithComments(t *testing.T) {
	dir := t.TempDir()
	created, err := EnsureConfigFile(dir, "general")
	if err != nil {
		t.Fatalf("写出 general 失败: %v", err)
	}
	if !created {
		t.Fatal("缺失文件应标记为新建")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "general.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.HasPrefix(text, "# 星月智能 · 通用配置") {
		t.Fatalf("缺少文件头注释: %q", text[:min(40, len(text))])
	}
	if !strings.Contains(text, "# 重复输出检测：平均相似度阈值") {
		t.Fatal("缺少逐行注释")
	}
}

// TestEnsureConfigFileCompletesOnlyMissingKeys 已存在时只补缺失键，已有值原样保留。
func TestEnsureConfigFileCompletesOnlyMissingKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "general.yaml")
	custom := "system:\n  loop_similarity: 0.9\n  developer: true\n"
	if err := os.WriteFile(path, []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	if created, err := EnsureConfigFile(dir, "general"); err != nil || created {
		t.Fatalf("补齐已有文件: created=%v err=%v", created, err)
	}
	var doc struct {
		System map[string]any `yaml:"system"`
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if got, _ := doc.System["loop_similarity"].(float64); got != 0.9 {
		t.Fatalf("已有值被改写: %v", doc.System["loop_similarity"])
	}
	if doc.System["developer"] != true {
		t.Fatalf("已有值被改写: %v", doc.System["developer"])
	}
	if _, ok := doc.System["chat_vram_guard_mib"]; !ok {
		t.Fatal("缺失键没有补齐")
	}

	// 稳定后再补一次不应再改文件。
	before := string(raw)
	if created, err := EnsureConfigFile(dir, "general"); err != nil || created {
		t.Fatalf("二次补齐: created=%v err=%v", created, err)
	}
	again, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != before {
		t.Fatal("已完整的文件被重写")
	}
}

// TestEnsureConfigFileKeepsInvalid 解析失败的文件必须报错且原样保留。
func TestEnsureConfigFileKeepsInvalid(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "general.yaml")
	broken := "system: [\n"
	if err := os.WriteFile(path, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureConfigFile(dir, "general"); err == nil {
		t.Fatal("损坏的文件应当报错")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != broken {
		t.Fatalf("损坏的文件被覆盖: %q", string(raw))
	}
}

// TestAnnotateConfigIdempotent 注释注入对同一份文档稳定，不会叠加。
func TestAnnotateConfigIdempotent(t *testing.T) {
	template, err := ConfigTemplate("general")
	if err != nil {
		t.Fatal(err)
	}
	once, err := AnnotateConfig("general", template)
	if err != nil {
		t.Fatal(err)
	}
	twice, err := AnnotateConfig("general", once)
	if err != nil {
		t.Fatal(err)
	}
	if string(once) != string(twice) {
		t.Fatal("重复注入注释导致内容变化")
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

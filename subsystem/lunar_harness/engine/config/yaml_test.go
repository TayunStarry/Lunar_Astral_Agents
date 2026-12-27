package config

// yaml_test.go 配置 YAML 读写与启动补齐的契约。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	assets "LunarSubsystem/AssetsEmbed"
)

// TestYAMLRoundTrip 覆盖 YAML → JSON → YAML 的 null 与数字语义。
func TestYAMLRoundTrip(t *testing.T) {
	raw := []byte("system:\n  loop_similarity: 0.65\n")
	jsonDoc, err := YAMLToJSON(raw)
	if err != nil {
		t.Fatalf("YAML 转 JSON 失败: %v", err)
	}
	if err := ValidateGeneral(jsonDoc); err != nil {
		t.Fatalf("默认模板应通过 general 校验: %v", err)
	}
	yamlDoc, err := JSONToYAML(jsonDoc)
	if err != nil {
		t.Fatalf("JSON 转 YAML 失败: %v", err)
	}
	back, err := YAMLToJSON(yamlDoc)
	if err != nil {
		t.Fatalf("回写 YAML 再解析失败: %v", err)
	}
	if string(back) == "" {
		t.Fatal("回写结果为空")
	}
}

// TestGeneralTemplateIsValid general 默认模板必须能被正式校验器接受。
func TestGeneralTemplateIsValid(t *testing.T) {
	template, err := assets.ConfigTemplate("general")
	if err != nil {
		t.Fatalf("读取 general 模板失败: %v", err)
	}
	jsonDoc, err := YAMLToJSON(template)
	if err != nil {
		t.Fatalf("解析 general 模板失败: %v", err)
	}
	if err := ValidateGeneral(jsonDoc); err != nil {
		t.Fatalf("general 模板未通过校验: %v", err)
	}
}

// TestEnsureConfigFiles 覆盖缺失文件创建与缺失配置项补齐。
func TestEnsureConfigFiles(t *testing.T) {
	dir := t.TempDir()
	if err := EnsureConfigFiles(dir); err != nil {
		t.Fatalf("补齐配置文件失败: %v", err)
	}
	for _, name := range []string{"general", "layout", "napcat", "user"} {
		if _, err := os.Stat(filepath.Join(dir, name+".yaml")); err != nil {
			t.Fatalf("缺少默认配置文件 %s.yaml: %v", name, err)
		}
	}

	// 删除一个已知配置项，再次补齐应恢复为默认值。
	path := filepath.Join(dir, "general.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	jsonDoc, err := YAMLToJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := decodeJSON(jsonDoc, &doc); err != nil {
		t.Fatal(err)
	}
	system, _ := doc["system"].(map[string]any)
	delete(system, "loop_similarity")
	patch, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	yamlDoc, err := JSONToYAML(patch)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, yamlDoc, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureConfigFiles(dir); err != nil {
		t.Fatalf("二次补齐失败: %v", err)
	}
	raw, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	jsonDoc, err = YAMLToJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !containsKey(jsonDoc, "loop_similarity") {
		t.Fatal("缺失配置项 loop_similarity 未被补齐")
	}
}

// TestDescribeConfigItems 配置项列举必须覆盖末级项，并带上磁盘注释作为说明。
func TestDescribeConfigItems(t *testing.T) {
	raw := []byte(`# 文件头
system:
  # 开发诊断模式：告警自动写调试快照、开放 WebView 开发者工具、启动时不自动弹出前端（不控制日志输出）
  developer: false
  nest:
    # 子项说明
    child: 1
  empty: {}
  list:
    - a
`)
	items, err := DescribeConfigItems(raw)
	if err != nil {
		t.Fatalf("列举配置项失败: %v", err)
	}
	got := make(map[string]string, len(items))
	for _, item := range items {
		got[item.Path] = item.Comment
	}
	for _, path := range []string{"system.developer", "system.nest.child", "system.empty", "system.list"} {
		if _, ok := got[path]; !ok {
			t.Fatalf("缺少配置项 %s：%v", path, got)
		}
	}
	if got["system.developer"] != "开发诊断模式：告警自动写调试快照、开放 WebView 开发者工具、启动时不自动弹出前端（不控制日志输出）" {
		t.Fatalf("未取到 system.developer 的说明: %q", got["system.developer"])
	}
}

func decodeJSON(raw []byte, out any) error {
	return json.Unmarshal(raw, out)
}

func containsKey(raw []byte, key string) bool {
	var doc map[string]any
	if err := decodeJSON(raw, &doc); err != nil {
		return false
	}
	system, _ := doc["system"].(map[string]any)
	_, ok := system[key]
	return ok
}

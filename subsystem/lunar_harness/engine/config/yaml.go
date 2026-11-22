package config

// yaml.go 配置文件的 YAML 读写。
//
// 设计取向：配置是给人编辑的，需要注释、人类可读与可空值（null），因此统一使用 YAML。
// 代码里的配置结构体仍以 json tag 描述字段，读写时经「YAML → JSON → 结构体」转换，
// 避免为几十个结构体重复维护一套 yaml tag，也保证前端拿到的仍是 JSON。
//
// 校验与前端写回都以 JSON 字节为边界：调用方只关心「文档内容」，不关心磁盘格式。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// ConfigDir 返回配置文件目录（可执行文件同级的 local_data/config）。
//
// LocalDir 被显式设为绝对路径时（测试隔离、外部数据目录）直接使用它，
// 否则按「可执行文件目录 + LocalDir」解析。
func ConfigDir() string {
	if filepath.IsAbs(LocalDir) {
		return filepath.Join(LocalDir, "config")
	}
	if exe, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(exe), LocalDir, "config")
	}
	return filepath.Join(LocalDir, "config")
}

// YAMLToJSON 把 YAML 文档转换为 JSON 字节；数字保留整数 / 浮点语义。
func YAMLToJSON(raw []byte) ([]byte, error) {
	var doc any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return json.Marshal(normalizeYAMLValue(doc))
}

// JSONToYAML 把 JSON 文档转换为带两空格缩进的 YAML 字节。
func JSONToYAML(raw []byte) ([]byte, error) {
	doc, err := decodeJSONDocument(raw)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(2)
	if err := encoder.Encode(doc); err != nil {
		return nil, err
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ReadConfigJSON 读取配置文件并返回 JSON 字节（文件不存在时返回 os.ErrNotExist）。
func ReadConfigJSON(dir, name string) ([]byte, error) {
	raw, err := os.ReadFile(configFile(dir, name))
	if err != nil {
		return nil, err
	}
	return YAMLToJSON(raw)
}

// WriteConfigJSON 用 JSON 文档覆盖写入 YAML 配置文件（原子替换）。
//
// 写盘前统一补齐注释：即使前端整份保存或智能体改写，磁盘上的说明也不会丢。
func WriteConfigJSON(dir, name string, jsonDoc []byte) error {
	yamlDoc, err := JSONToYAML(jsonDoc)
	if err != nil {
		return err
	}
	yamlDoc, err = annotateYAML(trimConfigName(name), yamlDoc)
	if err != nil {
		return err
	}
	path := configFile(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, yamlDoc, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// configFile 拼出 <dir>/<name>.yaml；name 允许带扩展名，统一归一到 .yaml。
func configFile(dir, name string) string {
	base := strings.TrimSpace(name)
	base = strings.TrimSuffix(base, ".yaml")
	base = strings.TrimSuffix(base, ".yml")
	return filepath.Join(dir, base+".yaml")
}

// normalizeYAMLValue 把 yaml.v3 可能产生的 map[any]any 归一化为 map[string]any，
// 保证后续 json.Marshal 可用。
func normalizeYAMLValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			out[key] = normalizeYAMLValue(item)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			out[fmt.Sprint(key)] = normalizeYAMLValue(item)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = normalizeYAMLValue(item)
		}
		return out
	default:
		return value
	}
}

// decodeJSONDocument 解析 JSON 并保留数字精度：整数转 int64，其余转 float64，
// 便于 YAML 输出为可读数字而不是科学计数法。
func decodeJSONDocument(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var doc any
	if err := decoder.Decode(&doc); err != nil {
		return nil, err
	}
	return normalizeJSONNumbers(doc), nil
}

func normalizeJSONNumbers(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			typed[key] = normalizeJSONNumbers(item)
		}
		return typed
	case []any:
		for i, item := range typed {
			typed[i] = normalizeJSONNumbers(item)
		}
		return typed
	case json.Number:
		if integer, err := typed.Int64(); err == nil {
			return integer
		}
		if number, err := typed.Float64(); err == nil {
			return number
		}
		return typed.String()
	default:
		return value
	}
}

// mergeDefaults 递归补齐缺失键；已有键（包括显式 null）保持原值。
// 返回是否发生了补齐。
func mergeDefaults(doc map[string]any, defaults map[string]any) bool {
	changed := false
	for key, def := range defaults {
		current, exists := doc[key]
		if !exists {
			doc[key] = def
			changed = true
			continue
		}
		currentMap, currentOK := current.(map[string]any)
		defMap, defOK := def.(map[string]any)
		if currentOK && defOK {
			if mergeDefaults(currentMap, defMap) {
				changed = true
			}
		}
	}
	return changed
}

// defaultDocument 返回某配置文件的默认 JSON 文档；不在清单内时返回 nil。
func defaultDocument(name string) (map[string]any, bool) {
	raw, ok := defaultDocuments[name]
	if !ok {
		return nil, false
	}
	doc, err := decodeJSONDocument([]byte(raw))
	if err != nil {
		return nil, false
	}
	object, ok := doc.(map[string]any)
	if !ok {
		return nil, false
	}
	return object, true
}

// ensureConfigFile 缺失时写入默认模板；已存在时补齐缺失键。
func ensureConfigFile(dir, name string) error {
	path := configFile(dir, name)
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		template, ok := defaultTemplates[name]
		if !ok {
			return nil
		}
		templateDoc, err := annotateYAML(name, []byte(template))
		if err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		return os.WriteFile(path, templateDoc, 0o644)
	}
	if err != nil {
		return err
	}
	defaultDoc, ok := defaultDocument(name)
	if !ok {
		return nil
	}
	jsonDoc, err := YAMLToJSON(raw)
	if err != nil {
		return fmt.Errorf("解析 %s 失败: %w", filepath.Base(path), err)
	}
	doc, err := decodeJSONDocument(jsonDoc)
	if err != nil {
		return err
	}
	object, ok := doc.(map[string]any)
	if !ok {
		return nil
	}
	if !mergeDefaults(object, defaultDoc) {
		return nil
	}
	// 补齐后才重写：只在新增配置项时发生一次，之后文件恢复稳定。
	merged, err := json.Marshal(object)
	if err != nil {
		return err
	}
	yamlDoc, err := JSONToYAML(merged)
	if err != nil {
		return err
	}
	yamlDoc, err = annotateYAML(name, yamlDoc)
	if err != nil {
		return err
	}
	return os.WriteFile(path, yamlDoc, 0o644)
}

// EnsureConfigFiles 在启动时补齐全部配置文件与配置项。
func EnsureConfigFiles(dir string) error {
	names := make([]string, 0, len(defaultTemplates))
	for name := range defaultTemplates {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := ensureConfigFile(dir, name); err != nil {
			return err
		}
	}
	return nil
}

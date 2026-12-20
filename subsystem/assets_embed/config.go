package assets_embed

// config.go 可编辑配置文件的模板与生成机制（全子系统唯一一份）。
//
// 为什么在这里：配置模板必须随二进制发布，而"资源只能嵌在资源包目录之下"，
// 所以模板文件与其他资源一起放在 assets/config/ 下；同时这套机制被两个模块
// 共用（LunarHarness 的 engine/config 与 SelenodeRuntime 的 config），而运行时
// 不能反向依赖 harness，唯一的共同下层就是本模块。
//
// 三件事只有一份实现：
//  1. 缺失写出：文件不存在时写入模板；
//  2. 已存在补键：只补缺失的键，已有值（包括显式 null）原样保留；
//  3. 注释注入：写盘前统一补文件头与逐行说明，前端保存、智能体改写、
//     启动补齐都走同一条路径，因此注释不会丢。
//
// 调用方只需要 EnsureConfigFiles(dir)；读模板用 ConfigTemplate，
// 自己写盘（如前端保存）时用 AnnotateConfig 补齐注释。
//
// 命名规则：模板名与配置名一致（assets/config/models.yaml ↔
// local_data/config/models.yaml）。模板在二进制里、配置在数据目录里，路径不同，
// 不需要用 default_ 之类前缀区分。

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// ConfigSpec 一份可编辑配置：磁盘上的 <Name>.yaml 与同名内嵌模板。
type ConfigSpec struct {
	// Name 配置名（磁盘文件名去掉 .yaml，同时也是 assets/config 下的模板名）。
	Name string
}

// configTemplateName 模板文件名与配置名一致：模板在嵌入资源里，用户文件在
// 配置目录里，两者不同路径，不需要靠前缀区分。
func (s ConfigSpec) configTemplateName() string {
	return s.Name + ".yaml"
}

// configSpecs 全部可编辑配置，按补齐顺序排列。
var configSpecs = []ConfigSpec{
	{Name: "models"},
	{Name: "general"},
	{Name: "layout"},
	{Name: "labels"},
	{Name: "bilibili"},
	{Name: "forum"},
	{Name: "napcat"},
	{Name: "user"},
	{Name: "remote"},
}

// ConfigSpecs 返回全部可编辑配置（副本，调用方修改不影响内部清单）。
func ConfigSpecs() []ConfigSpec {
	return append([]ConfigSpec(nil), configSpecs...)
}

// ConfigNames 返回全部可编辑配置名。
func ConfigNames() []string {
	out := make([]string, 0, len(configSpecs))
	for _, spec := range configSpecs {
		out = append(out, spec.Name)
	}
	return out
}

// configSpec 按配置名查模板声明；名字允许带 .yaml / .yml 扩展名。
func configSpec(name string) (ConfigSpec, bool) {
	name = NormalizeConfigName(name)
	for _, spec := range configSpecs {
		if spec.Name == name {
			return spec, true
		}
	}
	return ConfigSpec{}, false
}

// NormalizeConfigName 去掉扩展名与首尾空白。
func NormalizeConfigName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.TrimSuffix(name, ".yaml")
	name = strings.TrimSuffix(name, ".yml")
	return name
}

// ConfigTemplate 返回某个配置的内嵌模板内容。
func ConfigTemplate(name string) ([]byte, error) {
	spec, ok := configSpec(name)
	if !ok {
		return nil, fmt.Errorf("assets_embed: 未知配置 %q", name)
	}
	data, err := readEmbedded(configAssets, DomainConfig, spec.configTemplateName())
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("assets_embed: 配置模板 %s 为空", spec.configTemplateName())
	}
	return data, nil
}

// EnsureConfigFiles 在启动时补齐 dir 下全部配置文件：缺失写出模板，已存在补齐缺失键。
func EnsureConfigFiles(dir string) error {
	for _, spec := range configSpecs {
		if _, err := EnsureConfigFile(dir, spec.Name); err != nil {
			return err
		}
	}
	return nil
}

// EnsureConfigFile 补齐单个配置文件，返回本次是否新建了文件。
//
// 语义（两份配置共用）：
//   - 文件不存在：写入模板（含注释）；
//   - 文件存在且可解析：只补缺失键，补齐后重写一次（含注释），之后文件恢复稳定；
//   - 文件存在但解析失败：返回错误，绝不把用户的错误内容静默替换成默认值。
func EnsureConfigFile(dir, name string) (bool, error) {
	spec, ok := configSpec(name)
	if !ok {
		return false, nil
	}
	path := filepath.Join(dir, spec.Name+".yaml")
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		template, tplErr := ConfigTemplate(spec.Name)
		if tplErr != nil {
			return false, tplErr
		}
		doc, annotateErr := AnnotateConfig(spec.Name, template)
		if annotateErr != nil {
			return false, annotateErr
		}
		if mkErr := os.MkdirAll(dir, 0o755); mkErr != nil {
			return false, mkErr
		}
		return true, os.WriteFile(path, doc, 0o644)
	}
	if err != nil {
		return false, err
	}
	completed, changed, err := completeConfig(spec.Name, raw)
	if err != nil {
		return false, fmt.Errorf("解析 %s 失败: %w", filepath.Base(path), err)
	}
	if !changed {
		return false, nil
	}
	// 补齐后才重写：只在新增配置项时发生一次。
	return false, os.WriteFile(path, completed, 0o644)
}

// completeConfig 按模板补齐缺失键并注入注释；changed 表示是否有新增键。
func completeConfig(name string, raw []byte) ([]byte, bool, error) {
	doc, err := parseYAMLNode(raw)
	if err != nil {
		return nil, false, err
	}
	template, err := ConfigTemplate(name)
	if err != nil {
		return nil, false, err
	}
	defaults, err := parseYAMLNode(template)
	if err != nil {
		return nil, false, fmt.Errorf("内置模板 %s 无效: %w", name, err)
	}
	changed := mergeMissingKeys(rootMapping(doc), rootMapping(defaults))
	if !changed {
		return raw, false, nil
	}
	out, err := encodeWithComments(name, doc)
	if err != nil {
		return nil, false, err
	}
	return out, true, nil
}

// parseYAMLNode 解析为 yaml.Node（保留键序与已有注释）。
func parseYAMLNode(raw []byte) (*yaml.Node, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	return &root, nil
}

// rootMapping 返回文档根节点里的映射节点；根不是映射（如 layout 的数组）时返回 nil。
func rootMapping(doc *yaml.Node) *yaml.Node {
	if doc == nil || len(doc.Content) == 0 {
		return nil
	}
	node := doc.Content[0]
	if node.Kind != yaml.MappingNode {
		return nil
	}
	return node
}

// mergeMissingKeys 递归补齐缺失键：dst 里已有的键（含显式 null）保持原值，
// 只在 dst 缺少该键时从 defaults 复制一个。返回是否发生了补齐。
func mergeMissingKeys(dst, defaults *yaml.Node) bool {
	if dst == nil || defaults == nil || dst.Kind != yaml.MappingNode || defaults.Kind != yaml.MappingNode {
		return false
	}
	changed := false
	for i := 0; i+1 < len(defaults.Content); i += 2 {
		defKey, defValue := defaults.Content[i], defaults.Content[i+1]
		existing := findMappingValue(dst, defKey.Value)
		if existing == nil {
			dst.Content = append(dst.Content, defKey, defValue)
			changed = true
			continue
		}
		if existing.Kind == yaml.MappingNode && defValue.Kind == yaml.MappingNode {
			if mergeMissingKeys(existing, defValue) {
				changed = true
			}
		}
	}
	return changed
}

// findMappingValue 在映射节点里按键名找值节点。
func findMappingValue(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

// AnnotateConfig 为已生成的 YAML 文档补齐该配置的标准注释，并在最前面加上文件头。
//
// 供自己写盘的调用方复用（前端保存、智能体改写），保证与启动补齐写出同样的注释。
func AnnotateConfig(name string, doc []byte) ([]byte, error) {
	name = NormalizeConfigName(name)
	node, err := parseYAMLNode(doc)
	if err != nil {
		return nil, err
	}
	return encodeWithComments(name, node)
}

// encodeWithComments 给节点补注释后按两空格缩进编码，并在最前面加上文件头说明。
func encodeWithComments(name string, node *yaml.Node) ([]byte, error) {
	// 文件头由本函数统一注入：先把磁盘上已有的头注释摘掉，否则反复写盘会叠加。
	stripFileHeader(node)
	if mapping := rootMapping(node); mapping != nil {
		applyConfigComments(mapping, "", configKeyComments[name])
	}
	var buf bytes.Buffer
	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(2)
	if err := encoder.Encode(node); err != nil {
		return nil, err
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}
	header := configHeaderComments[name]
	if header == "" {
		return buf.Bytes(), nil
	}
	return append([]byte(header+"\n"), buf.Bytes()...), nil
}

// stripFileHeader 摘掉文档最前面的头注释（含根节点上的），保证文件头只有一份。
func stripFileHeader(doc *yaml.Node) {
	if doc == nil {
		return
	}
	doc.HeadComment = ""
	if len(doc.Content) > 0 {
		doc.Content[0].HeadComment = ""
	}
}

// applyConfigComments 递归给映射键补注释；已有注释保持原样。
// 顶层分节注释前留一个空行，便于区分文件头与各配置节。
func applyConfigComments(node *yaml.Node, path string, exact map[string]string) {
	switch node.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			key, value := node.Content[i], node.Content[i+1]
			childPath := key.Value
			if path != "" {
				childPath = path + "." + key.Value
			}
			if key.HeadComment == "" {
				if comment := exact[childPath]; comment != "" {
					if path == "" {
						comment = "\n" + comment
					}
					key.HeadComment = comment
				}
			} else if path == "" && !strings.HasPrefix(key.HeadComment, "\n") {
				// 顶层分节注释与文件头之间固定空一行；从磁盘读回的注释已丢了空行，
				// 这里补回去，保证反复写盘内容稳定。
				key.HeadComment = "\n" + key.HeadComment
			}
			applyConfigComments(value, childPath, exact)
		}
	case yaml.SequenceNode:
		for _, item := range node.Content {
			applyConfigComments(item, path, exact)
		}
	}
}

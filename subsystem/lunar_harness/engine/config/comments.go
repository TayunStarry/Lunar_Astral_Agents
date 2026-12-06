package config

// comments.go 配置项说明的读取。
//
// 注释的生成（文件头 + 逐行说明）在 LunarSubsystem/AssetsEmbed：它随模板一起
// 定义，并在每次写盘时补齐，因此与引擎模型清单走同一套机制。
// 本文件只保留反向能力：从磁盘上的 YAML 注释里列出配置项与说明，供琉璃配置工具展示。

import (
	"strings"

	assets "LunarSubsystem/AssetsEmbed"

	"gopkg.in/yaml.v3"
)

// AnnotateYAML 为已生成的 YAML 文档补齐该配置的标准注释（供其他写盘方复用）。
func AnnotateYAML(name string, doc []byte) ([]byte, error) {
	return assets.AnnotateConfig(trimConfigName(name), doc)
}

// ConfigItem 配置项的点分路径与该行的说明（说明取自磁盘上的 YAML 注释，可能为空）。
type ConfigItem struct {
	Path    string
	Comment string
}

// DescribeConfigItems 按 YAML 注释列出配置项，顺序与文件一致。
//
// 只列可写的末级项：映射逐层下钻，数组与空映射整体算一项，
// 因此列举结果与配置文件里能填写的项一一对应。
func DescribeConfigItems(raw []byte) ([]ConfigItem, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	if len(root.Content) == 0 {
		return nil, nil
	}
	items := make([]ConfigItem, 0, 32)
	collectConfigItems(root.Content[0], "", &items)
	return items, nil
}

// collectConfigItems 递归收集末级配置项。
func collectConfigItems(node *yaml.Node, path string, items *[]ConfigItem) {
	if node.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		childPath := key.Value
		if path != "" {
			childPath = path + "." + key.Value
		}
		if value.Kind == yaml.MappingNode && len(value.Content) > 0 {
			collectConfigItems(value, childPath, items)
			continue
		}
		*items = append(*items, ConfigItem{Path: childPath, Comment: yamlCommentText(key.HeadComment)})
	}
}

// yamlCommentText 把 YAML 注释节点还原成一行说明（去掉每行的 # 前缀）。
func yamlCommentText(raw string) string {
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "#"))
		if line != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, " ")
}

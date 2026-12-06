package config

// defaults.go 可编辑配置清单。
//
// 模板本体与生成机制（缺失写出 / 已存在补键 / 注释注入）全子系统只有一份，
// 位于 LunarSubsystem/AssetsEmbed：模板是 assets/config 下的 YAML 文件，
// 随二进制发布；这里只保留"哪些配置对前端与智能体可写"的清单。
//
// 为什么模板不放本模块：SelenodeRuntime 不能反向依赖 LunarHarness，而 models.yaml
// 的默认清单也要在同一套机制下生成，共同下层只能是资源模块。

import "strings"

// EditableConfigNames 可被前端 / 智能体读取与写回的配置文件名（不含扩展名）。
var EditableConfigNames = []string{
	"general", "layout", "labels",
	"bilibili", "forum", "napcat", "user",
}

// IsEditableConfig 判断配置名是否在白名单内。
func IsEditableConfig(name string) bool {
	name = trimConfigName(name)
	for _, item := range EditableConfigNames {
		if item == name {
			return true
		}
	}
	return false
}

// trimConfigName 去掉扩展名并做基础归一化。
func trimConfigName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.TrimSuffix(name, ".yaml")
	name = strings.TrimSuffix(name, ".yml")
	return name
}

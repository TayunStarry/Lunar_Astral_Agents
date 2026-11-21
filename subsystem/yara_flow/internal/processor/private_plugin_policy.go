package processor

import (
	"strings"

	"YaraFlow/internal/plugin"
)

// privatePluginClass 插件在本地私聊里的统一适配类别。
type privatePluginClass int

const (
	privatePluginAvailable     privatePluginClass = iota // 可直接用
	privatePluginGroupAdmin                              // 群管理语义，私聊不投影
	privatePluginGroupDelivery                           // 依赖群投递，投影但明确标记不可用
)

// 统一规则：按插件整体能力分类，而不是逐个工具写特例。
// 新增插件时只需判断它属于“群管理”“依赖群投递”还是“本地可用”。
var privatePluginClasses = map[string]privatePluginClass{
	"com.yaraflow.qingyan": privatePluginGroupAdmin,
	"com.yaraflow.silence": privatePluginGroupAdmin,
	"com.yaraflow.art":     privatePluginGroupDelivery,
}

const (
	privatePluginGroupAdminReason    = "私聊没有群成员/群管理语义，该插件在本地聊天不可用"
	privatePluginGroupDeliveryReason = "该插件按群发送图片/消息，本地聊天没有群投递目标；请改用本地图片/文件能力"
)

func privatePluginClassOf(pluginID string) privatePluginClass {
	id := strings.ToLower(strings.TrimSpace(pluginID))
	if cls, ok := privatePluginClasses[id]; ok {
		return cls
	}
	// 兼容插件目录带版本后缀或命名空间变化。
	for suffix, cls := range privatePluginClasses {
		if strings.HasSuffix(id, suffix) || strings.HasPrefix(id, suffix+"@") {
			return cls
		}
	}
	return privatePluginAvailable
}

// privatePluginPolicyFor 返回某插件工具的本地策略与原因。
func privatePluginPolicyFor(toolName string) (privatePluginClass, string, bool) {
	if plugin.DefaultPluginManager == nil {
		return privatePluginAvailable, "", false
	}
	pluginID, ok := plugin.DefaultPluginManager.PluginIDForTool(toolName)
	if !ok {
		return privatePluginAvailable, "", false
	}
	switch privatePluginClassOf(pluginID) {
	case privatePluginGroupAdmin:
		return privatePluginGroupAdmin, privatePluginGroupAdminReason, true
	case privatePluginGroupDelivery:
		return privatePluginGroupDelivery, privatePluginGroupDeliveryReason, true
	default:
		return privatePluginAvailable, "", false
	}
}

// privatePluginBlockReason 判断插件工具是否应在执行前拦截，并给出可读原因。
func privatePluginBlockReason(toolName string) (string, bool) {
	class, reason, ok := privatePluginPolicyFor(toolName)
	if !ok || class == privatePluginAvailable {
		return "", false
	}
	return reason, true
}

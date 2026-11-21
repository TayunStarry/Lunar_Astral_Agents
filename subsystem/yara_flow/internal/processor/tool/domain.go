package tool

import (
	"strings"

	"YaraFlow/internal/config"
)

// 工具域：按"能力性质"给工具打的分组标签。
//
// 分域只有五类：info（查）、do_task（做）、social（对外）、self（自身）、create（生成）。
// 现在只用于展示与隐藏工具清单分组；归属统一是 Planner，不再有代理层。
//
// 注意：这里不做任何"按用户原话猜需要什么域"的判断——要不要用某个工具，只有 Planner 知道。
type Domain string

const (
	DomainCore    Domain = "core"    // 入口层：表达、检索入口、回复注入
	DomainInfo    Domain = "info"    // 查信息（内部记录 + 外部资料）
	DomainDoTask  Domain = "do_task" // 动手做事（文件、任务、界面操作）
	DomainSocial  Domain = "social"  // 对外沟通（群、带话、提醒）
	DomainSelf    Domain = "self"    // 自身状态（她自己的经历）
	DomainCreate  Domain = "create"  // 生成内容（画图这类）
	DomainUnknown Domain = "unknown" // 未识别：不写标签、不被接管
)

// ToolDomainOf 判断一个工具属于哪个域。Group 优先（工具自带的分区标签），再看名字。
func ToolDomainOf(d config.ToolDefData) Domain {
	if dom := domainFromGroup(d.Group); dom != DomainUnknown {
		return dom
	}
	switch d.Name {
	case "tool_search", "inject_reply_context", "send_emoji":
		return DomainCore
	case "query_memory", "query_facts", "query_profile", "search_messages",
		"web_search", "fetch_url", "get_weather":
		return DomainInfo
	case "work_task", "resume_work_task", "download_file", "browser_operate", "computer_use":
		return DomainDoTask
	case "list_groups", "list_group_members", "relay_task":
		return DomainSocial
	case "life_status", "life_recent":
		return DomainSelf
	case "generate_picture":
		return DomainCreate
	}
	lower := strings.ToLower(d.Name)
	if strings.Contains(lower, "browser") || strings.Contains(lower, "computer") {
		return DomainDoTask
	}
	return DomainUnknown
}

// domainFromGroup 把工具上的 Group 标签翻成域；认不出来返回 unknown。
func domainFromGroup(group string) Domain {
	switch strings.ToLower(strings.TrimSpace(group)) {
	case string(DomainCore), "agent":
		return DomainCore
	case string(DomainInfo), "web", "memory", "搜索", "记忆":
		return DomainInfo
	case string(DomainDoTask), "office", "work", "文件", "办公":
		return DomainDoTask
	case string(DomainSocial), "group", "群", "群管理":
		return DomainSocial
	case string(DomainSelf), "life", "生活":
		return DomainSelf
	case string(DomainCreate), "media", "图片", "画图":
		return DomainCreate
	case "desktop", "computeruse", "电脑", "桌面":
		return DomainDoTask
	}
	return DomainUnknown
}

// DomainGroupName 给工具补分区标签用：认识的域返回域名，未识别返回空（不写标签）。
func DomainGroupName(name string) string {
	if d := ToolDomainOf(config.ToolDefData{Name: name}); d != DomainUnknown {
		return string(d)
	}
	return ""
}

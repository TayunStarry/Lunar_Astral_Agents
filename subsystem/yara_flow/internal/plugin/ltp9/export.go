package ltp9

// ==== 宿主 facade 导出（供 YaraFlow/internal/plugin 宿主包枚举/查询工具与插件） ====
// 这些是 ltp9 包对外新增的能力，供 host facade 完成工具定义汇总、按工具名查插件等操作。

import (
	"fmt"
	"sort"
)

// ToolDefInfo 单工具的只读定义，供宿主枚举工具（name/description/parameters 透传自 engine.tool.register）。
type ToolDefInfo struct {
	PluginID    string
	Name        string
	Description string
	Parameters  []any
	Async       bool // 注册时声明的异步标记（async=true），宿主据此决定是否后台执行
}

// PluginToolDefs 返回 插件ID → 工具定义 映射，仅统计已加载插件。
func PluginToolDefs() map[string][]ToolDefInfo {
	out := map[string][]ToolDefInfo{}
	if Engine == nil {
		return out
	}
	for _, p := range Engine.snapshotPlugins() {
		p.mu.Lock()
		if !p.loaded {
			p.mu.Unlock()
			continue
		}
		list := make([]ToolDefInfo, 0, len(p.tools))
		for _, t := range p.tools {
			list = append(list, ToolDefInfo{
				PluginID:    p.ID,
				Name:        t.name,
				Description: t.description,
				Parameters:  append([]any(nil), t.parameters...),
				Async:       t.async,
			})
		}
		p.mu.Unlock()
		if len(list) > 0 {
			out[p.ID] = list
		}
	}
	return out
}

// FindPluginByToolName 返回注册了指定工具名的插件 ID（仅在已加载插件中查找）。
func FindPluginByToolName(toolName string) (string, bool) {
	if Engine == nil || toolName == "" {
		return "", false
	}
	for _, p := range Engine.snapshotPlugins() {
		p.mu.Lock()
		_, ok := p.tools[toolName]
		loaded := p.loaded
		p.mu.Unlock()
		if ok && loaded {
			return p.ID, true
		}
	}
	return "", false
}

// IsToolAsync 判断指定工具是否声明为异步工具（engine.tool.register 传入 async=true）。
// 宿主据此把耗时工具（如生图）放到后台执行，调用方立即返回、完成后再通知。
// 仅在已加载插件中查找；未注册该工具时按同步处理（返回 false）。
func IsToolAsync(toolName string) bool {
	if Engine == nil || toolName == "" {
		return false
	}
	for _, p := range Engine.snapshotPlugins() {
		p.mu.Lock()
		t, ok := p.tools[toolName]
		loaded := p.loaded
		p.mu.Unlock()
		if ok && loaded {
			return t.async
		}
	}
	return false
}

// IsPluginLoaded 判断插件当前是否处于已加载状态。
func IsPluginLoaded(pluginID string) bool {
	if Engine == nil || pluginID == "" {
		return false
	}
	p := Engine.pluginFor(pluginID)
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.loaded
}

// PluginToolNames 返回某插件注册的工具名（仅统计已加载插件）。
func PluginToolNames(pluginID string) []string {
	if Engine == nil || pluginID == "" {
		return []string{}
	}
	p := Engine.pluginFor(pluginID)
	if p == nil {
		return []string{}
	}
	p.mu.Lock()
	if !p.loaded {
		p.mu.Unlock()
		return []string{}
	}
	names := make([]string, 0, len(p.tools))
	for n := range p.tools {
		names = append(names, n)
	}
	p.mu.Unlock()
	sort.Strings(names)
	return names
}

// PluginConfigSchema 返回某插件自声明的配置 schema（engine.config.registerSchema）。
// 插件未声明或未加载时返回 nil；宿主 WebUI 据此渲染配置，未覆盖项由宿主按值推断。
func PluginConfigSchema(pluginID string) []ConfigSectionDef {
	if Engine == nil || pluginID == "" {
		return nil
	}
	p := Engine.pluginFor(pluginID)
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.loaded {
		return nil
	}
	out := make([]ConfigSectionDef, len(p.configSchema))
	copy(out, p.configSchema)
	return out
}

// RefreshPluginConfig 从磁盘重读插件 config.yaml，热更新运行实例的内存配置。
// 供宿主在外部（如 WebUI 插件配置页）改写配置文件后调用：插件无需重载即可用上新配置。
// 插件不存在、未加载或配置解析失败时返回错误。
func RefreshPluginConfig(pluginID string) error {
	if Engine == nil || pluginID == "" {
		return fmt.Errorf("插件引擎未初始化")
	}
	p := Engine.pluginFor(pluginID)
	if p == nil {
		return fmt.Errorf("插件 %s 未找到", pluginID)
	}
	p.mu.Lock()
	loaded := p.loaded
	p.mu.Unlock()
	if !loaded {
		return fmt.Errorf("插件 %s 未加载", pluginID)
	}
	return p.refreshConfigFromDisk()
}

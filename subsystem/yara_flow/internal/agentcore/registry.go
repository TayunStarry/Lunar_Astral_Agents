package agentcore

import (
	"slices"
	"sort"
	"sync"

	"YaraFlow/internal/config"
)

// Registry 是三个入口共用的工具表。
//
// 它只做三件事：登记、去重、投影。
//   - 登记：来源（插件 → 扩展 → MCP → 内置）按调用方给的顺序进入，先到先得；
//   - 去重：同名工具只保留第一个，并回报被遮蔽的名字，避免模型收到两份 schema；
//   - 投影：按入口的 Surface 输出定义，声明里写清楚的可见性直接生效。
//
// 它不负责执行，也不猜"该不该有"；过滤规则由调用方用 Surface 表达。
type Registry struct {
	mu     sync.RWMutex
	order  []string
	byName map[string]ToolSpec
}

// NewRegistry 创建一个空注册表。
func NewRegistry() *Registry {
	return &Registry{byName: make(map[string]ToolSpec)}
}

// Register 追加一批注册；同名保留先注册的那条，返回被遮蔽的名字。
// 非法定义会出现在 errors 里，但仍然登记——避免因为一条描述为空就把工具静默下架。
func (r *Registry) Register(specs ...ToolSpec) (shadowed []string, errs []error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, spec := range specs {
		name := spec.Definition.Name
		if err := ValidateSpec(spec); err != nil {
			errs = append(errs, err)
		}
		if _, exists := r.byName[name]; exists {
			shadowed = append(shadowed, name)
			continue
		}
		r.byName[name] = spec
		r.order = append(r.order, name)
	}
	return shadowed, errs
}

// Add 只去重、不校验，用于按轮的临时拼表。
// 注册期校验在 Register；消息路径上不该每轮重跑一遍 schema 校验。
func (r *Registry) Add(specs ...ToolSpec) (shadowed []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, spec := range specs {
		name := spec.Definition.Name
		if name == "" {
			continue
		}
		if _, exists := r.byName[name]; exists {
			if !slices.Contains(shadowed, name) {
				shadowed = append(shadowed, name)
			}
			continue
		}
		r.byName[name] = spec
		r.order = append(r.order, name)
	}
	return shadowed
}

// Replace 用一批注册替换整张表，返回被遮蔽的名字与校验错误。
func (r *Registry) Replace(specs ...ToolSpec) (shadowed []string, errs []error) {
	r.mu.Lock()
	r.order = nil
	r.byName = make(map[string]ToolSpec, len(specs))
	r.mu.Unlock()
	return r.Register(specs...)
}

// Get 按名字取注册。
func (r *Registry) Get(name string) (ToolSpec, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	spec, ok := r.byName[name]
	return spec, ok
}

// Remove 移除一个注册；不存在时无操作。
func (r *Registry) Remove(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byName[name]; !ok {
		return
	}
	delete(r.byName, name)
	for i, n := range r.order {
		if n == name {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
}

// Specs 按注册顺序返回全部注册。
func (r *Registry) Specs() []ToolSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ToolSpec, 0, len(r.order))
	for _, name := range r.order {
		out = append(out, r.byName[name])
	}
	return out
}

// Definitions 按入口规则投影出工具定义，保持注册顺序。
func (r *Registry) Definitions(s Surface) []config.ToolDefData {
	return Project(r.AllDefinitions(), s)
}

// AllDefinitions 返回全部定义（含 deferred / hidden），保持注册顺序。
// 用于"全量表"场景：tool_search 发现、页面清单、排障；模型可见面请用 Definitions。
func (r *Registry) AllDefinitions() []config.ToolDefData {
	specs := r.Specs()
	defs := make([]config.ToolDefData, 0, len(specs))
	for _, spec := range specs {
		defs = append(defs, spec.Definition)
	}
	return defs
}

// Names 返回按注册顺序排列的工具名，排障用。
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := append([]string(nil), r.order...)
	return out
}

// SortedNames 返回排序后的工具名，用于稳定输出（页面、日志、测试）。
func (r *Registry) SortedNames() []string {
	names := r.Names()
	sort.Strings(names)
	return names
}

// Len 返回注册数量。
func (r *Registry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.order)
}

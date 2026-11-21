package harness

import (
	"YaraFlow/internal/agentcore"
	"YaraFlow/internal/llm"
)

// 工具授予条件；和办公目录里的 access 标签是同一套词。
const (
	AccessRead    = "read"
	AccessWrite   = "write"
	AccessProject = "project"
	AccessAcquire = "acquire"
	AccessPlan    = "plan"
	AccessGroup   = "group"
)

// ToolEnv 是"这次任务允许什么"的布尔快照，由办公按工单计算一次。
// HasGroup 表示委托来自一个真实群聊（不是本地私聊），群发类工具只在这种情况下投放。
type ToolEnv struct {
	GroupTask  bool
	CanWrite   bool
	Project    bool
	CanAcquire bool
	HasPlan    bool
	HasGroup   bool
}

// ToolSpec 一条工具注册：定义 + 授予条件。
type ToolSpec struct {
	Definition llm.ToolDefinition
	Access     []string
}

// Registry 按授予条件投影出当前可见的工具定义。
//
// 定义本身存在 agentcore.Registry 里（全项目唯一一份），这里只保留办公自己的
// 授予条件并做投影；"给模型看什么"仍然只在这一处决定。
type Registry struct {
	core   *agentcore.Registry
	access map[string][]string
}

// NewRegistry 按注册顺序建表；顺序稳定，便于 KV 缓存复用。
func NewRegistry(specs ...ToolSpec) *Registry {
	core := agentcore.NewRegistry()
	access := make(map[string][]string, len(specs))
	for _, spec := range specs {
		def := agentcore.FromLLMTool(spec.Definition)
		core.Add(agentcore.ToolSpec{Definition: def, Origin: agentcore.OriginBuiltin})
		if len(spec.Access) > 0 {
			access[def.Name] = append([]string(nil), spec.Access...)
		}
	}
	return &Registry{core: core, access: access}
}

// Specs 返回注册副本，供工具页/目录展示。
func (r *Registry) Specs() []ToolSpec {
	if r == nil {
		return nil
	}
	defs := r.core.AllDefinitions()
	out := make([]ToolSpec, 0, len(defs))
	for _, def := range defs {
		out = append(out, ToolSpec{
			Definition: agentcore.ToLLMTool(def),
			Access:     r.access[def.Name],
		})
	}
	return out
}

// Definitions 返回本次真正下发给模型的工具定义。
func (r *Registry) Definitions(env ToolEnv) []llm.ToolDefinition {
	if r == nil {
		return nil
	}
	defs := r.core.AllDefinitions()
	out := make([]llm.ToolDefinition, 0, len(defs))
	for _, def := range defs {
		if env.allows(r.access[def.Name]) {
			out = append(out, agentcore.ToLLMTool(def))
		}
	}
	return out
}

func (e ToolEnv) allows(access []string) bool {
	if len(access) == 0 {
		return true
	}
	for _, a := range access {
		switch a {
		case AccessRead:
			// 基础只读：任何任务都授予。
		case AccessWrite:
			if !e.CanWrite {
				return false
			}
		case AccessProject:
			if !e.Project {
				return false
			}
		case AccessAcquire:
			if !e.CanAcquire {
				return false
			}
		case AccessPlan:
			if !e.HasPlan {
				return false
			}
		case AccessGroup:
			if !e.HasGroup {
				return false
			}
		default:
			return false
		}
	}
	return true
}

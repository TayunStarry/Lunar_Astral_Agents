package agentinfo

// agents.go 「按智能体逐个枚举」场景（数据导出等）的唯一清单来源。
//
// DisplayNames 同时登记了少数**不发起模型调用**的模块（工具库与链级标签），
// 它们不该在导出页单独占一项；其余 ID 都是真实智能体。
// 新增智能体只登记 DisplayNames 即可自动进入清单，避免两处清单漂移。

import "sort"

// nonAgentIDs 已登记显示名、但并非独立智能体的模块。
var nonAgentIDs = map[string]struct{}{
	// agents/file/ArchiveOps：归档写操作工具库，由「归档操纵」智能体调用
	"archive_ops": {},
	// chain/desktop：桌面操纵链的链级标签（模型调用分别由感知/规划/执行三个智能体承担）
	"desktop_operator": {},
}

// AgentIDs 返回全部真实智能体 ID（按 ID 升序）。
func AgentIDs() []string {
	ids := make([]string, 0, len(DisplayNames))
	for id := range DisplayNames {
		if _, skip := nonAgentIDs[id]; skip {
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

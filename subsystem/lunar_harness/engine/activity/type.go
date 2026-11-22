package activity

// type.go 月华「刚刚在做的事情」状态类型定义。

// Entry 一个事件类型最近一次发生的事。
type Entry struct {
	// Kind 事件类型（与生活事件 ID 或回合阶段同名）
	Kind string
	// Label 事件类型的中文名，供运行时消息排版使用
	Label string
	// Text 该事件类型最近一次的状态文案
	Text string
}

// State 活动状态持久化结构。
//
// Entries 按事件类型分别保存文案：同类型再次发生只更新自己，
// 不会覆盖其它事件类型的记录；跨自然日时整表清空。
type State struct {
	Version   int               `json:"version"`
	Date      string            `json:"date"`
	Entries   map[string]string `json:"entries"`
	UpdatedAt int64             `json:"updated_at"`
}

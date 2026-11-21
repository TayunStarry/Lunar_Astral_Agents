package Crystal

// type.go 琉璃智能体的导出类型与内部结构。

import (
	"time"

	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// Request 一次琉璃任务的输入。
type Request struct {
	// Instruction 自然语言任务描述（配置调控或扩展应用调用）
	Instruction string
	// History 会话历史（由调用方按统一聊天记录整理，只含 user / assistant 文本消息）
	History []agentbase.Message
	// Memory 仅属于琉璃自己的相关记忆（RAG 检索结果，已排版为 Markdown 列表）
	Memory string
	// Handles 任务涉及的目标句柄（可为空）
	Handles []string
	// Timeout 整体超时；0 表示使用默认模型超时
	Timeout time.Duration
}

// Result 一次琉璃任务的产出。
type Result struct {
	// Summary 面向调用方的结果说明
	Summary string
	// Handles 结果涉及的目标句柄（原样回传）
	Handles []string
}

// configFileSpec 单个可调控配置文件的声明。
type configFileSpec struct {
	// Name 文件名（相对配置目录）
	Name string
	// Description 用途说明（进入提示词与 list 结果）
	Description string
	// Validate 结构校验；nil 表示只校验 JSON 合法性
	Validate func([]byte) error
}

// configChange 一次按路径的配置更新。
type configChange struct {
	// Path 点分路径（如 system.developer），只允许在对象内定位
	Path string
	// Value 新值（JSON 可表达的类型）
	Value any
}

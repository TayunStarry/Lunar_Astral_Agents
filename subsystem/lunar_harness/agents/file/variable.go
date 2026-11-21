package file

// variable.go 工具推理循环的默认运行参数。
// 成员各自的 AgentID / 角色 / 提示词 / 轮次上限放在各自包的 variable.go，不回流到这里。

import "time"

const (
	// defaultMaxRounds 默认工具循环轮次上限
	defaultMaxRounds = 24
	// defaultTimeout 默认单次模型调用超时
	defaultTimeout = 90 * time.Second
	// maxToolResultRunes 单条工具结果回填模型的字符上限
	maxToolResultRunes = 6000
)

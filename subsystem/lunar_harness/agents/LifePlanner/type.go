package LifePlanner

// type.go 生活规划智能体的输入与输出。
//
// 规划只描述设想，不执行任何动作；执行由被托付的人格在下一 Tick 用工具完成。
// 规划正文同时就是聊天里的那句话：它以「另一个人格」的口吻写给被托付的一方。

import (
	"time"
)

// Ability 一项可规划的能力。
type Ability struct {
	// ID 能力标识（与人格工具的分支名一致）
	ID string
	// Label 中文展示名
	Label string
	// Owner 能力归属人格（lunar / crystal）
	Owner string
	// Hint 一句话说明这项能力能做什么
	Hint string
}

// Request 一次规划输入。
type Request struct {
	Now time.Time
	// Voices 两个人格各自的完整设定（按人格标识索引；空串表示该侧未接入）
	Voices    map[string]string
	Moods     map[string]string
	Records   []string
	Abilities []Ability
}

// Result 一次规划输出。
type Result struct {
	// Owner 归属人格（lunar / crystal）
	Owner string
	// Category 能力标识
	Category string
	// Message 以另一个人格的口吻写给归属人格的一句话，直接作为聊天正文
	Message string
}

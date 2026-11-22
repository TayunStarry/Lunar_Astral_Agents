package LifeChooser

// type.go 生活选择智能体的入参。

import "time"

// Candidate 一个仍有额度、可被挑选的事件类型。
type Candidate struct {
	// ID 事件类型 ID
	ID string
	// Label 展示名
	Label string
	// Remaining 今日剩余额度
	Remaining int
}

// Request 选择事件类型的输入：心情、当前时间与可选事件。
type Request struct {
	Now        time.Time
	Mood       string
	Records    []string
	Candidates []Candidate
}

package taskprogress

// type.go 后台任务进度条目与内部状态类型。

import "time"

// Entry 是一个后台任务的进度快照。
type Entry struct {
	Key      string
	Label    string
	Stage    string
	Percent  int
	Started  time.Time
	Updated  time.Time
	Finished bool
	Error    string
}

type task struct {
	label    string
	stage    string
	percent  int
	started  time.Time
	updated  time.Time
	finished bool
	finishAt time.Time
	errorMsg string
}

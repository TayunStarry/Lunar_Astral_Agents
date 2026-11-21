package forum

// variable.go 论坛链的常量集中管理。

import "time"

const (
	// runTimeout 单次需求的整体超时。
	runTimeout = 2 * time.Minute
	// forumMemoryTopK 每轮从「月华·论坛」召回的条数。
	forumMemoryTopK = 5
)

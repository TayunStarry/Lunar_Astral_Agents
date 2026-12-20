package taskprogress

// variable.go 进度保留时长常量与进程内任务表。

import (
	"sync"
	"time"
)

// keepDone 是任务结束后仍在快照里保留的时长：让「刚完成」在界面停留一会儿，
// 而不是最后一帧直接消失。
const keepDone = 12 * time.Second

// staleAfter 是任务超过多久没有上报就视为已停止（进程内任务卡死/被取消时兜底）。
// 创作任务可能包含长时间模型推理阶段，给足 15 分钟避免误清理。
const staleAfter = 15 * time.Minute

var (
	mu    sync.Mutex
	tasks = map[string]*task{}
)

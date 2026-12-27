package logbuf

// context_stats.go 各模型最近一次调用的上下文占用。
//
// 上下文 token 数只在模型调用完成后才知道（来自引擎回传的 prompt_tokens）；
// 这里只保存在进程内，不落盘：重启后旧值已不代表当前上下文，等待下一次调用刷新。

import (
	"strings"
	"sync"
	"time"
)

var (
	modelContextMu sync.Mutex
	modelContexts  = map[string]ModelContext{}
)

// ModelContext 某个模型最近一次调用的上下文占用。
type ModelContext struct {
	Used int64     `json:"used"`
	At   time.Time `json:"at"`
}

// RecordModelContext 记录模型最近一次调用的输入 token 数（即当时上下文占用）。
func RecordModelContext(model string, used int64) {
	model = strings.TrimSpace(model)
	if model == "" || used <= 0 {
		return
	}
	modelContextMu.Lock()
	modelContexts[model] = ModelContext{Used: used, At: time.Now()}
	modelContextMu.Unlock()
}

// ModelContextUsage 返回指定模型最近一次调用的上下文占用；ok=false 表示本进程尚未观测到。
func ModelContextUsage(model string) (int64, bool) {
	model = strings.TrimSpace(model)
	if model == "" {
		return 0, false
	}
	modelContextMu.Lock()
	defer modelContextMu.Unlock()
	ctx, ok := modelContexts[model]
	if !ok || ctx.Used <= 0 {
		return 0, false
	}
	return ctx.Used, true
}

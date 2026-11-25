// Package taskprogress 是进程内的后台任务进度表：生成侧只登记阶段与完成度，
// TUI 直接读快照渲染，不需要在链里反向依赖 console。
//
// 为什么单独成包：音乐（原生 C++ 回调）、演绎链、观影链都在 engine/chain 下产生
// 进度，而 console 只做展示；若进度状态挂在 console 上，链就要 import UI 包，
// 形成 engine → console 的反向依赖。这里只保留「key → 阶段 + 百分比」的极小状态。
package taskprogress

import (
	"sort"
	"sync"
	"time"
)

// keepDone 是任务结束后仍在快照里保留的时长：让「刚完成」在界面停留一会儿，
// 而不是最后一帧直接消失。
const keepDone = 8 * time.Second

// staleAfter 是任务超过多久没有上报就视为已停止（进程内任务卡死/被取消时兜底）。
const staleAfter = 3 * time.Minute

// Entry 是一个后台任务的进度快照。
type Entry struct {
	Key      string
	Label    string
	Stage    string
	Percent  int
	Updated  time.Time
	Finished bool
}

type task struct {
	label    string
	stage    string
	percent  int
	updated  time.Time
	finished bool
	finishAt time.Time
}

var (
	mu    sync.Mutex
	tasks = map[string]*task{}
)

// Begin 登记一个后台任务（同 key 重复调用会重置进度）。
func Begin(key, label string) {
	mu.Lock()
	defer mu.Unlock()
	tasks[key] = &task{label: label, updated: time.Now()}
}

// Report 按「已完成 / 总数」上报阶段进度；百分比只增不减，避免多阶段任务
// （AR → DiT → VAE）之间来回跳。
func Report(key, stage string, done, total int) {
	percent := 0
	if total > 0 {
		percent = done * 100 / total
	}
	SetPercent(key, stage, percent)
}

// SetPercent 直接上报百分比（适合无法拆成等分步骤的链路）。
func SetPercent(key, stage string, percent int) {
	now := time.Now()
	mu.Lock()
	defer mu.Unlock()
	t := tasks[key]
	if t == nil {
		tasks[key] = &task{label: key, updated: now}
		t = tasks[key]
	}
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	if percent > t.percent {
		t.percent = percent
	}
	t.stage = stage
	t.updated = now
	t.finished = false
}

// End 标记任务结束（进度补到 100%），随后由快照按 keepDone 自动清理。
func End(key string) {
	now := time.Now()
	mu.Lock()
	defer mu.Unlock()
	t := tasks[key]
	if t == nil {
		return
	}
	t.percent = 100
	t.finished = true
	t.finishAt = now
	t.updated = now
}

// List 返回当前任务的进度快照：进行中的在前，其次按 key 稳定排序。
func List() []Entry {
	now := time.Now()
	mu.Lock()
	defer mu.Unlock()
	out := make([]Entry, 0, len(tasks))
	for k, t := range tasks {
		if t.finished && now.Sub(t.finishAt) > keepDone {
			delete(tasks, k)
			continue
		}
		if !t.finished && now.Sub(t.updated) > staleAfter {
			delete(tasks, k)
			continue
		}
		out = append(out, Entry{
			Key:      k,
			Label:    t.label,
			Stage:    t.stage,
			Percent:  t.percent,
			Updated:  t.updated,
			Finished: t.finished,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Finished != out[j].Finished {
			return !out[i].Finished
		}
		return out[i].Key < out[j].Key
	})
	return out
}

package main

// jobs.go：独立应用的统一任务进度表。
//
// 每个生成节点在运行前都用自身 taskId 登记任务；运行端点发起上游请求的同时，
// 后台轮询 Lunar_Harness /art/api/tasks 获取真实阶段，若上游尚未上报（例如旧版
// AI 服务器没有进度端点）则按已耗时给出单调递进、永不为空的本机阶段百分比。
// 前端只在全局「运行队列」中渲染进度条，节点卡片不重复渲染。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

type Job struct {
	TaskID   string    `json:"taskId"`
	Label    string    `json:"label"`
	Stage    string    `json:"stage"`
	Percent  int       `json:"percent"`
	Started  time.Time `json:"-"`
	Updated  time.Time `json:"-"`
	Finished bool      `json:"finished"`
	Error    string    `json:"error"`
	Source   string    `json:"source"` // engine（引擎真实阶段） / local（本机阶段）
	doneAt   time.Time
}

type Jobs struct {
	mu   sync.Mutex
	jobs map[string]*Job
}

func NewJobs() *Jobs {
	return &Jobs{jobs: map[string]*Job{}}
}

func newTaskID(prefix string) string {
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		return prefix + "-" + time.Now().Format("150405.000")
	}
	return prefix + "-" + time.Now().Format("20060102-150405") + "-" + hex.EncodeToString(buf)
}

func clampPercent(p int) int {
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}

func (j *Jobs) Begin(taskID, label string) *Job {
	now := time.Now()
	j.mu.Lock()
	defer j.mu.Unlock()
	job := &Job{
		TaskID:  taskID,
		Label:   label,
		Stage:   "提交任务…",
		Percent: 2,
		Started: now,
		Updated: now,
		Source:  "local",
	}
	j.jobs[taskID] = job
	j.sweepLocked(now)
	return job
}

func (j *Jobs) Update(taskID, stage string, percent int, source string) {
	now := time.Now()
	j.mu.Lock()
	defer j.mu.Unlock()
	job := j.jobs[taskID]
	if job == nil || job.Finished {
		return
	}
	// 引擎真实阶段一旦出现，本机估算不得再覆盖或拉低它。
	if source == "local" && job.Source == "engine" {
		return
	}
	percent = clampPercent(percent)
	if percent > job.Percent {
		job.Percent = percent
	}
	if strings.TrimSpace(stage) != "" && (source == "engine" || percent >= job.Percent) {
		job.Stage = stage
	}
	if source != "" {
		job.Source = source
	}
	job.Updated = now
}

func (j *Jobs) Finish(taskID string) {
	now := time.Now()
	j.mu.Lock()
	defer j.mu.Unlock()
	job := j.jobs[taskID]
	if job == nil {
		return
	}
	job.Percent = 100
	job.Finished = true
	job.Error = ""
	job.Stage = "完成"
	job.Updated = now
	job.doneAt = now
}

func (j *Jobs) Fail(taskID, reason string) {
	now := time.Now()
	j.mu.Lock()
	defer j.mu.Unlock()
	job := j.jobs[taskID]
	if job == nil {
		return
	}
	job.Finished = true
	job.Error = reason
	job.Stage = "失败"
	job.Updated = now
	job.doneAt = now
}

func (j *Jobs) sweepLocked(now time.Time) {
	for id, job := range j.jobs {
		if job.Finished && !job.doneAt.IsZero() && now.Sub(job.doneAt) > 45*time.Second {
			delete(j.jobs, id)
		}
	}
}

func (j *Jobs) List(keys []string) []Job {
	now := time.Now()
	j.mu.Lock()
	defer j.mu.Unlock()
	j.sweepLocked(now)
	want := map[string]bool{}
	for _, k := range keys {
		k = strings.TrimSpace(k)
		if k != "" {
			want[k] = true
		}
	}
	out := make([]Job, 0, len(j.jobs))
	for _, job := range j.jobs {
		if len(want) > 0 && !want[job.TaskID] {
			continue
		}
		out = append(out, *job)
	}
	sort.Slice(out, func(i, k int) bool {
		if out[i].Finished != out[k].Finished {
			return !out[i].Finished
		}
		return out[i].Started.Before(out[k].Started)
	})
	if len(out) > 40 {
		out = out[:40]
	}
	return out
}

// StartPoller 在运行期间同步上游真实阶段；上游无记录时提供单调的本机阶段进度。
func (a *App) StartPoller(ctx context.Context, taskID string, expected time.Duration, fallbackStage string) {
	if expected <= 0 {
		expected = 20 * time.Second
	}
	if strings.TrimSpace(fallbackStage) == "" {
		fallbackStage = "模型推理中…"
	}
	go func() {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		start := time.Now()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				if task, ok := a.Upstream.GetTask(ctx, taskID); ok {
					stage := stringField(task, "stage")
					pct := int(numberField(task, "percent"))
					if pct <= 0 {
						pct = 2
					}
					if stage == "" {
						stage = fallbackStage
					}
					a.Jobs.Update(taskID, stage, pct, "engine")
					continue
				}
				elapsed := now.Sub(start).Seconds()
				exp := expected.Seconds()
				pct := 4 + int(84*(1-math.Exp(-elapsed/(exp*0.6))))
				if pct > 88 {
					pct = 88
				}
				a.Jobs.Update(taskID, fallbackStage, pct, "local")
			}
		}
	}()
}

func (a *App) handleTasks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 GET")
		return
	}
	q := r.URL.Query()
	keys := append([]string{}, q["key"]...)
	for _, part := range q["keys"] {
		for _, item := range strings.Split(part, ",") {
			if v := strings.TrimSpace(item); v != "" {
				keys = append(keys, v)
			}
		}
	}
	jobs := a.Jobs.List(keys)
	now := time.Now()
	out := make([]map[string]any, 0, len(jobs))
	for _, job := range jobs {
		out = append(out, map[string]any{
			"taskId":    job.TaskID,
			"label":     job.Label,
			"stage":     job.Stage,
			"percent":   clampPercent(job.Percent),
			"started":   job.Started.UnixMilli(),
			"updated":   job.Updated.UnixMilli(),
			"elapsedMs": now.Sub(job.Started).Milliseconds(),
			"finished":  job.Finished,
			"error":     job.Error,
			"source":    job.Source,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": out})
}

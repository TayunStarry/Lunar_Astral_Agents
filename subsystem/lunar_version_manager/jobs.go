package main

// ==== 后台任务 ====
//
// 版本管理器同一时刻只允许一个破坏性任务（安装 / 打包 / 上传 / 模型下载），
// 避免它们同时改写程序目录。任务通过 Reporter 回报阶段与百分比，
// 界面轮询 /api/job 获取快照。

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

type Job struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Phase     string `json:"phase"`
	Message   string `json:"message"`
	Detail    string `json:"detail"`
	Percent   int    `json:"percent"`
	State     string `json:"state"` // running | done | failed
	Error     string `json:"error"`
	Result    any    `json:"result"`
	StartedAt string `json:"startedAt"`
	EndedAt   string `json:"endedAt"`
}

type JobManager struct {
	mu      sync.Mutex
	current *Job
}

type Reporter struct {
	mgr *JobManager
	id  string
}

func NewJobManager() *JobManager { return &JobManager{} }

func (m *JobManager) Snapshot() *Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.current == nil {
		return nil
	}
	cp := *m.current
	return &cp
}

func (m *JobManager) Busy() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.current != nil && m.current.State == "running"
}

// Start 启动一个后台任务；已有任务运行时返回错误。
func (m *JobManager) Start(kind, title string, fn func(*Reporter) (any, error)) (*Job, error) {
	m.mu.Lock()
	if m.current != nil && m.current.State == "running" {
		m.mu.Unlock()
		return nil, fmt.Errorf("已有任务正在进行：%s", m.current.Title)
	}
	job := &Job{
		ID:        time.Now().Format("20060102-150405.000"),
		Kind:      kind,
		Title:     title,
		Phase:     "prepare",
		Message:   "准备中",
		Percent:   0,
		State:     "running",
		StartedAt: time.Now().Format(time.RFC3339),
	}
	m.current = job
	cp := *job
	m.mu.Unlock()

	rep := &Reporter{mgr: m, id: job.ID}
	go func() {
		result, err := fn(rep)
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.current == nil || m.current.ID != job.ID {
			return
		}
		m.current.EndedAt = time.Now().Format(time.RFC3339)
		if err != nil {
			m.current.State = "failed"
			m.current.Error = err.Error()
			m.current.Phase = "failed"
			m.current.Message = "任务失败"
			logf("[ERROR] 任务失败 %s: %v", title, err)
			return
		}
		m.current.State = "done"
		m.current.Phase = "done"
		m.current.Percent = 100
		m.current.Message = "已完成"
		m.current.Result = result
		logf("[INFO] 任务完成 %s", title)
	}()
	return &cp, nil
}

func (r *Reporter) Progress(p Progress) {
	if r == nil || r.mgr == nil {
		return
	}
	r.mgr.mu.Lock()
	defer r.mgr.mu.Unlock()
	j := r.mgr.current
	if j == nil || j.ID != r.id || j.State != "running" {
		return
	}
	if p.Phase != "" {
		j.Phase = p.Phase
	}
	if p.Message != "" {
		j.Message = strings.TrimSpace(p.Message)
	}
	if p.Detail != "" {
		j.Detail = p.Detail
	}
	if p.Percent < 0 {
		p.Percent = 0
	}
	if p.Percent > 100 {
		p.Percent = 100
	}
	if p.Percent >= j.Percent {
		j.Percent = p.Percent
	}
}

func (r *Reporter) Message(message string) {
	r.Progress(Progress{Message: message})
}

// Detail 标记任务对象（例如模型 id），供界面把进度挂到对应卡片上。
func (r *Reporter) Detail(detail string) {
	if r == nil || r.mgr == nil {
		return
	}
	r.mgr.mu.Lock()
	defer r.mgr.mu.Unlock()
	j := r.mgr.current
	if j != nil && j.ID == r.id {
		j.Detail = detail
	}
}

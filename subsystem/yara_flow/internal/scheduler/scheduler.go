package scheduler

import (
	"sync"
	"time"
)

// Scheduler 轻量内存一次性定时调度器。
// 用于"指定时间执行一次"的跨群带话等任务回调；基于 time.Timer，进程退出即自然消失。
// 若后续需要"重启后保留任务"，可在之上加持久化，当前粒度不引入。
type Scheduler struct {
	mu     sync.Mutex
	jobs   map[string]*scheduledJob
	nextID uint64
}

type scheduledJob struct {
	id         string
	timer      *time.Timer
	cancelChan chan struct{}
}

// New 创建调度器。
func New() *Scheduler {
	return &Scheduler{jobs: make(map[string]*scheduledJob)}
}

// AddAfter 在 delay 后异步执行一次 fn。返回任务 id。
func (s *Scheduler) AddAfter(delay time.Duration, fn func()) string {
	if delay < 0 {
		delay = 0
	}
	s.mu.Lock()
	s.nextID++
	id := s.nextID
	s.mu.Unlock()

	key := formatID(id)
	job := &scheduledJob{id: key, cancelChan: make(chan struct{})}
	s.mu.Lock()
	s.jobs[key] = job
	s.mu.Unlock()

	timer := time.AfterFunc(delay, func() {
		select {
		case <-job.cancelChan:
			// 已取消
			return
		default:
		}
		s.mu.Lock()
		delete(s.jobs, key)
		s.mu.Unlock()
		if fn != nil {
			fn()
		}
	})
	job.timer = timer
	return key
}

// Cancel 取消指定任务（已执行的返回 false）。
func (s *Scheduler) Cancel(id string) bool {
	s.mu.Lock()
	job, ok := s.jobs[id]
	if ok {
		delete(s.jobs, id)
	}
	s.mu.Unlock()
	if !ok {
		return false
	}
	close(job.cancelChan)
	if job.timer != nil {
		job.timer.Stop()
	}
	return true
}

// Count 返回当前待执行任务数。
func (s *Scheduler) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.jobs)
}

func formatID(n uint64) string {
	return "job_" + itoa(n)
}

func itoa(n uint64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

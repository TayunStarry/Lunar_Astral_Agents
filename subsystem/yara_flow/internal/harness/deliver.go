package harness

import (
	"sync"
	"time"
)

// PresentedFile 是 present 工具登记的一份最终交付。
// Path 是任务根内相对路径（给发送端用），AbsPath 是宿主校验/打开用的绝对路径。
type PresentedFile struct {
	Path        string `json:"path"`
	Description string `json:"description,omitempty"`
	AbsPath     string `json:"abs_path,omitempty"`
	At          int64  `json:"at,omitempty"`
}

// DeliverableSet 是一次会话里"我决定交出去"的文件清单。
// 它不复制文件，也不负责发送；发送由宿主适配器（QQ）在轮次结束后做。
type DeliverableSet struct {
	mu    sync.Mutex
	files []PresentedFile
	seen  map[string]bool
}

// Add 登记交付；同路径只留第一次（后一次只补描述）。
func (d *DeliverableSet) Add(files ...PresentedFile) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.seen == nil {
		d.seen = map[string]bool{}
	}
	for _, f := range files {
		if f.Path == "" {
			continue
		}
		if f.At == 0 {
			f.At = time.Now().UnixMilli()
		}
		if d.seen[f.Path] {
			for i := range d.files {
				if d.files[i].Path == f.Path && f.Description != "" {
					d.files[i].Description = f.Description
				}
			}
			continue
		}
		d.seen[f.Path] = true
		d.files = append(d.files, f)
	}
}

// Files 返回登记副本。
func (d *DeliverableSet) Files() []PresentedFile {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]PresentedFile, len(d.files))
	copy(out, d.files)
	return out
}

// Paths 只返回相对路径，给 LifeTask.Deliverables 合并用。
func (d *DeliverableSet) Paths() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]string, 0, len(d.files))
	for _, f := range d.files {
		out = append(out, f.Path)
	}
	return out
}

// Len 返回登记数量。
func (d *DeliverableSet) Len() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.files)
}

package clock

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// State 是一条调度在磁盘上的样子。
//
// Schedule 描述"是什么"，NextAt 描述"下一次什么时候"。
// 重启后按 NextAt 恢复，而不是重新从"现在 + 间隔"算。
type State struct {
	Schedule
	NextAt    time.Time `json:"next_at"`
	Paused    bool      `json:"paused"`
	LastFired time.Time `json:"last_fired,omitempty"`
}

// Store 是 clock 的持久化接口。
//
// clock 不认识数据库，也不认识文件格式；换存储只要换一个实现。
type Store interface {
	Load() ([]State, error)
	Save([]State) error
}

// FileStore 把调度表存成一个 JSON 文件。
//
// 写入是"先写 .tmp 再 rename"，避免进程中途退出留下半截文件。
type FileStore struct {
	path string
	mu   sync.Mutex
}

// NewFileStore 创建文件存储。
func NewFileStore(path string) *FileStore {
	return &FileStore{path: path}
}

// Load 读取调度表；文件不存在时返回空表，不算错误。
func (s *FileStore) Load() ([]State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var states []State
	if err := json.Unmarshal(data, &states); err != nil {
		return nil, fmt.Errorf("clock: 解析 %s 失败: %w", s.path, err)
	}
	return states, nil
}

// Save 原子写入调度表。
func (s *FileStore) Save(states []State) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(states, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

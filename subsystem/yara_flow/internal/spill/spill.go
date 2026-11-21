// Package spill 把过大的工具结果存到磁盘，账本里只留 id 和开头预览。
//
// 它不是模型上下文的一部分（当前阶段），而是事件日志的"全文仓库"：
// 回放/排查时可以按 id 取回完整内容，不再被 4000 字截断。
//
// 安全边界：id 只允许小写十六进制，文件名由本包生成；Get/Cleanup 都只碰
// 固定根目录，不接受调用方传路径。
package spill

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// idPattern 限制可接受的 id 形状，避免路径穿越。
var idPattern = regexp.MustCompile(`^[a-f0-9]{16}$`)

// Store 是按日期分目录的全文仓库。
type Store struct {
	root string
	mu   sync.Mutex
}

// New 绑定根目录；目录不存在时第一次 Put 自动创建。
func New(root string) *Store {
	return &Store{root: root}
}

var (
	defaultMu sync.RWMutex
	defaultS  *Store
)

// SetDefault 注入进程默认仓库（启动时由 main 调用）。
func SetDefault(s *Store) {
	defaultMu.Lock()
	defaultS = s
	defaultMu.Unlock()
}

// Default 返回默认仓库；未注入时返回 nil，调用方自行降级为截断。
func Default() *Store {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	return defaultS
}

// Put 写入全文并返回 id。内容按天分目录存放，便于按保留期整目录清理。
func (s *Store) Put(content string) (string, error) {
	if s == nil {
		return "", fmt.Errorf("spill: store is nil")
	}
	id, err := newID()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(s.root, time.Now().Format("2006-01-02"))
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("spill: mkdir: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".txt"), []byte(content), 0o644); err != nil {
		return "", fmt.Errorf("spill: write: %w", err)
	}
	return id, nil
}

// Get 按 id 取回全文。只接受本包生成的 id，不接收路径。
func (s *Store) Get(id string) (string, error) {
	if s == nil {
		return "", fmt.Errorf("spill: store is nil")
	}
	if !idPattern.MatchString(id) {
		return "", fmt.Errorf("spill: invalid id %q", id)
	}
	matches, err := filepath.Glob(filepath.Join(s.root, "*", id+".txt"))
	if err != nil {
		return "", fmt.Errorf("spill: glob: %w", err)
	}
	if len(matches) != 1 {
		return "", fmt.Errorf("spill: id %s not found", id)
	}
	data, err := os.ReadFile(matches[0])
	if err != nil {
		return "", fmt.Errorf("spill: read: %w", err)
	}
	return string(data), nil
}

// Cleanup 删除超过 maxAge 的按天目录；返回删除的文件数。
func (s *Store) Cleanup(maxAge time.Duration) int {
	if s == nil || maxAge <= 0 {
		return 0
	}
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return 0
	}
	cutoff := time.Now().Add(-maxAge)
	removed := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		day, err := time.ParseInLocation("2006-01-02", entry.Name(), time.Local)
		if err != nil || !day.Before(cutoff) {
			continue
		}
		dir := filepath.Join(s.root, entry.Name())
		if files, err := os.ReadDir(dir); err == nil {
			removed += len(files)
		}
		_ = os.RemoveAll(dir)
	}
	return removed
}

func newID() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("spill: random id: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// IsValidID 供未来的 read_spill 工具校验参数。
func IsValidID(id string) bool {
	return idPattern.MatchString(strings.TrimSpace(id))
}

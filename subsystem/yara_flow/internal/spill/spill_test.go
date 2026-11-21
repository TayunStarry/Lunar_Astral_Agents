package spill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPutGetRoundTrip(t *testing.T) {
	s := New(t.TempDir())
	content := strings.Repeat("很长的工具结果", 1000)
	id, err := s.Put(content)
	if err != nil {
		t.Fatal(err)
	}
	if !IsValidID(id) {
		t.Fatalf("生成的 id 不合法: %q", id)
	}
	got, err := s.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if got != content {
		t.Fatalf("取回内容不一致: got %d runes, want %d", len([]rune(got)), len([]rune(content)))
	}
}

func TestGetRejectsPathTraversal(t *testing.T) {
	s := New(t.TempDir())
	for _, bad := range []string{"", "../etc/passwd", "abc/def", "ABC123", "0123456789abcdef0"} {
		if _, err := s.Get(bad); err == nil {
			t.Fatalf("非法 id %q 应被拒绝", bad)
		}
	}
}

func TestCleanupRemovesOldDays(t *testing.T) {
	root := t.TempDir()
	s := New(root)

	oldDir := filepath.Join(root, "2000-01-01")
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, "0123456789abcdef.txt"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	newDir := filepath.Join(root, time.Now().Format("2006-01-02"))
	if err := os.MkdirAll(newDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newDir, "fedcba9876543210.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}

	if removed := s.Cleanup(7 * 24 * time.Hour); removed != 1 {
		t.Fatalf("应删除 1 个过期文件，实际 %d", removed)
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatalf("过期目录应被删除: %v", err)
	}
	if _, err := os.Stat(newDir); err != nil {
		t.Fatalf("当天目录不应被删除: %v", err)
	}
}

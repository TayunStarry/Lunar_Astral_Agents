package psyche

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 选定办公区时，沙箱以办公区为根；盘符大小写不能被误判成越界。
func TestWorkspaceSandboxResolveRootAndWrite(t *testing.T) {
	dir := t.TempDir()
	home := strings.ToLower(dir)
	box := NewWorkspaceSandbox(home, 10, true)
	if _, err := box.Resolve("."); err != nil {
		t.Fatalf("解析办公区根失败: %v", err)
	}
	abs, err := box.Resolve("result.md")
	if err != nil {
		t.Fatalf("解析办公区文件失败: %v", err)
	}
	if err := os.WriteFile(abs, []byte("ok"), 0o644); err != nil {
		t.Fatalf("写入办公区文件失败: %v", err)
	}
	if _, err := box.Resolve(filepath.Join("..", "outside.txt")); err == nil {
		t.Fatal("办公区外的路径必须被拒绝")
	}
}

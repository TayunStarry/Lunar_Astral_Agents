package fileops

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWithinRejectsPrefixTrick(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "a", "b.txt")
	outside := root + "_evil" + string(filepath.Separator) + "x.txt"
	if !Within(root, root) {
		t.Fatal("root 本身应在范围内")
	}
	if !Within(root, inside) {
		t.Fatal("子路径应在范围内")
	}
	if Within(root, outside) {
		t.Fatal("同前缀的兄弟目录不应误判为范围内")
	}
	if Within(root, "..") {
		t.Fatal("父目录不应在范围内")
	}
}

func TestMoveEntryAndAutoRename(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(src, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	tgt := filepath.Join(dir, "sub", "b.txt")
	if err := MoveEntry(src, tgt); err != nil {
		t.Fatalf("MoveEntry 失败: %v", err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatal("源文件应已移除")
	}
	data, err := os.ReadFile(tgt)
	if err != nil || string(data) != "hello" {
		t.Fatalf("目标内容异常: %q err=%v", data, err)
	}

	// 冲突自动改名
	if err := os.WriteFile(filepath.Join(dir, "sub", "b (1).txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := AutoRenamePath(tgt)
	want := filepath.Join(dir, "sub", "b (2).txt")
	if got != want {
		t.Fatalf("AutoRenamePath = %q，期望 %q", got, want)
	}

	// 解析越界路径必须拒绝
	if _, err := ResolveWithin(dir, filepath.Join("..", "outside.txt")); err == nil {
		t.Fatal("越界路径应返回错误")
	}
}

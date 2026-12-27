package resource

import (
	"os"
	"path/filepath"
	"testing"
)

// TestBlobPrefixLikeEscaping 验证批量改路径 / 删除按字面量匹配前缀：
// 目录名里的 `_` 与 `%` 属于 LIKE 通配符，未转义会误伤其他目录。
func TestBlobPrefixLikeEscaping(t *testing.T) {
	tmp := setupArchiveTest(t)
	files := map[string]string{
		"documents/a_b/x.txt":  "one",
		"documents/axb/y.txt":  "two",
		"documents/a%b/z.txt":  "three",
		"documents/aXXb/w.txt": "four",
	}
	for rel, body := range files {
		abs := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := SyncStorageHandles(); err != nil {
		t.Fatalf("同步失败: %v", err)
	}
	for rel := range files {
		if _, ok := ForPath(rel); !ok {
			t.Fatalf("前置登记缺失: %s", rel)
		}
	}

	// 改写 documents/a_b → documents/moved：只应影响 a_b 子树
	if _, err := archiveDB.RewriteBlobPrefix("documents/a_b", "documents/moved"); err != nil {
		t.Fatalf("改写前缀失败: %v", err)
	}
	if _, ok := ForPath("documents/moved/x.txt"); !ok {
		t.Fatal("a_b 下的文件应迁移到 documents/moved/x.txt")
	}
	for _, untouched := range []string{"documents/axb/y.txt", "documents/a%b/z.txt", "documents/aXXb/w.txt"} {
		if _, ok := ForPath(untouched); !ok {
			t.Fatalf("不该被通配符误改路径: %s", untouched)
		}
	}
	if _, ok := ForPath("documents/a_b/x.txt"); ok {
		t.Fatal("旧路径记录应已迁移")
	}

	// 删除 documents/a%b 子树：只应删除 a%b，不得误伤 aXXb 或 axb
	if err := archiveDB.DeleteResourcesByBlobPrefix("documents/a%b"); err != nil {
		t.Fatalf("删除前缀失败: %v", err)
	}
	if _, ok := ForPath("documents/a%b/z.txt"); ok {
		t.Fatalf("含百分号目录下的资源应已删除: %s", "documents/a%b/z.txt")
	}
	if _, ok := ForPath("documents/aXXb/w.txt"); !ok {
		t.Fatalf("LIKE 未转义：删除含百分号目录时误删了 %s", "documents/aXXb/w.txt")
	}
	if _, ok := ForPath("documents/axb/y.txt"); !ok {
		t.Fatalf("删除含百分号目录时误删了 %s", "documents/axb/y.txt")
	}
	if _, ok := ForPath("documents/moved/x.txt"); !ok {
		t.Fatalf("删除含百分号目录时误删了 %s", "documents/moved/x.txt")
	}
}

func TestLikeSubtreePattern(t *testing.T) {
	cases := map[string]string{
		"documents/a_b":   `documents/a\_b/%`,
		"documents/a%b":   `documents/a\%b/%`,
		`documents/a\b`:   `documents/a\\b/%`,
		"documents/plain": "documents/plain/%",
	}
	for prefix, want := range cases {
		if got := likeSubtreePattern(prefix); got != want {
			t.Fatalf("likeSubtreePattern(%q) = %q，期望 %q", prefix, got, want)
		}
	}
}

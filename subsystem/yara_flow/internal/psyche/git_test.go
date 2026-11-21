package psyche

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestGitCheckpointCommitDiffRollback(t *testing.T) {
	if !gitReady() {
		t.Skip("机器上没有 git")
	}
	box := NewSandbox(t.TempDir(), 10, true)
	if _, _, err := box.WriteText("a.txt", "v1", false); err != nil {
		t.Fatal(err)
	}
	if err := ensureGitRepo(context.Background(), box); err != nil {
		t.Fatalf("初始化 git 失败: %v", err)
	}
	if !isGitRepo(box) {
		t.Fatal("应该创建 .git")
	}

	// 第二次提交：v2
	if _, _, err := box.WriteText("a.txt", "v2", false); err != nil {
		t.Fatal(err)
	}
	r := &WorkRunner{}
	out, ok := r.gitCheckpoint(context.Background(), box, "diff", "", "")
	if !ok || !strings.Contains(out, "a.txt") {
		t.Fatalf("diff 应包含改动文件:\n%s", out)
	}
	out, ok = r.gitCheckpoint(context.Background(), box, "commit", "change to v2", "")
	if !ok || !strings.Contains(out, "change to v2") {
		t.Fatalf("commit 失败:\n%s", out)
	}

	// 改坏：v3 未提交，rollback 回到 v2
	if _, _, err := box.WriteText("a.txt", "v3-broken", false); err != nil {
		t.Fatal(err)
	}
	out, ok = r.gitCheckpoint(context.Background(), box, "rollback", "", "")
	if !ok {
		t.Fatalf("rollback 失败:\n%s", out)
	}
	p, _ := box.Resolve("a.txt")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "v2" {
		t.Fatalf("rollback 后应回到 v2，got %q", string(raw))
	}
}

func TestGitCheckpointRejectsUnknownAction(t *testing.T) {
	if !gitReady() {
		t.Skip("机器上没有 git")
	}
	box := NewSandbox(t.TempDir(), 10, true)
	if err := ensureGitRepo(context.Background(), box); err != nil {
		t.Fatal(err)
	}
	r := &WorkRunner{}
	if out, ok := r.gitCheckpoint(context.Background(), box, "push", "", ""); ok {
		t.Fatalf("不允许的 git 动作应失败: %s", out)
	}
}

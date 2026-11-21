package psyche

import (
	"path/filepath"
	"testing"
)

// 交付物四种写法 + 大小写/分隔符差异都要归一到同一盒内路径和产物。
func TestResolveDeliverablePathForms(t *testing.T) {
	home := t.TempDir()
	box := NewSandbox(home, 0, true)
	artifacts := []string{"office/e2e_check.txt", "office/sub/report.md", "office/sub/note.txt"}

	cases := []struct {
		name     string
		in       string
		wantRel  string
		wantArti string
	}{
		{"裸文件名", "e2e_check.txt", "office/e2e_check.txt", "office/e2e_check.txt"},
		{"点斜杠前缀", "./e2e_check.txt", "office/e2e_check.txt", "office/e2e_check.txt"},
		{"子目录相对", "sub/report.md", "office/sub/report.md", "office/sub/report.md"},
		{"绝对路径", filepath.Join(home, "office", "e2e_check.txt"), "office/e2e_check.txt", "office/e2e_check.txt"},
		{"反斜杠与大小写", `office\SUB\REPORT.md`, "office/sub/report.md", "office/sub/report.md"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rel, art, ok := resolveDeliverableInSandbox(box, "", tc.in, artifacts)
			if !ok {
				t.Fatalf("应当匹配：%q", tc.in)
			}
			if rel != tc.wantRel {
				t.Fatalf("盒内路径=%q，期望 %q", rel, tc.wantRel)
			}
			if art != tc.wantArti {
				t.Fatalf("产物=%q，期望 %q", art, tc.wantArti)
			}
		})
	}
}

// 任务目录前缀下的产物同样按盒内相对路径归一。
func TestResolveDeliverableWithRootPrefix(t *testing.T) {
	home := t.TempDir()
	box := NewSandbox(home, 0, true)
	artifacts := []string{"office/tasks/7/e2e_check.txt"}

	rel, art, ok := resolveDeliverableInSandbox(box, "office/tasks/7", "./e2e_check.txt", artifacts)
	if !ok {
		t.Fatal("应当匹配任务目录下的产物")
	}
	if rel != "e2e_check.txt" {
		t.Fatalf("盒内路径=%q，期望 e2e_check.txt", rel)
	}
	if art != "office/tasks/7/e2e_check.txt" {
		t.Fatalf("产物=%q", art)
	}
}

// 归一化不能绕过越界限制：.. 与根外绝对路径必须拒绝，即使产物列表里有人写了同名。
func TestResolveDeliverableRejectsEscape(t *testing.T) {
	home := t.TempDir()
	outside := t.TempDir()
	box := NewSandbox(home, 0, true)
	artifacts := []string{"../secret.txt", "office/normal.txt", filepath.Join(outside, "secret.txt")}

	for _, in := range []string{
		"../secret.txt",
		`..\secret.txt`,
		"office/../../secret.txt",
		filepath.Join(outside, "secret.txt"),
	} {
		if _, _, ok := resolveDeliverableInSandbox(box, "", in, artifacts); ok {
			t.Fatalf("根外路径不应通过：%q", in)
		}
	}
}

// 归一化后的路径仍要经过 verifyArtifact 的存在/非空校验。
func TestResolveDeliverableStillNeedsRealFile(t *testing.T) {
	home := t.TempDir()
	box := NewSandbox(home, 0, true)
	rel, _, ok := resolveDeliverableInSandbox(box, "", "missing.txt", nil)
	if !ok {
		t.Fatal("应能解析为盒内路径")
	}
	if err := verifyArtifact(box, rel); err == nil {
		t.Fatal("不存在的产物不应通过验收")
	}
}

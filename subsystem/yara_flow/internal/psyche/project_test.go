package psyche

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestProjectRelativePathsDropsProjectRoot(t *testing.T) {
	dir := dirLifeProjects + "/情感分析Bot-6"
	// 心灵有时把"项目目录本身"当交付物（"life/projects/xxx/"）：
	// 换算成项目内相对路径是空串，空交付物没有任何验收含义，必须丢掉（任务 #24 就误判过）。
	got := projectRelativePaths([]string{dir + "/", dir + "/src/a.js", "life/notes/x.md"}, dir)
	if len(got) != 1 || got[0] != "src/a.js" {
		t.Fatalf("项目根的交付物应被丢掉，只剩项目内文件: %+v", got)
	}
}

func TestSameProjectDirAllowsManagementFiles(t *testing.T) {
	outs := []string{"life/projects/情感分析Bot-6/阅读笔记.md"}
	if !sameProjectDir(outs, "life/projects/情感分析Bot-6/PROGRESS.md") {
		t.Fatal("同项目的 PROGRESS.md 应允许写")
	}
	if sameProjectDir(outs, "life/notes/other.md") {
		t.Fatal("项目外的文件不应放行")
	}
	if sameProjectDir(outs, "life/projects/另一个项目/PROGRESS.md") {
		t.Fatal("别的项目不应放行")
	}
}

func TestAutoProjectBelongsToGroupAndCanResume(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	dir, err := ensureAutoProject(box, TaskOriginChat, "g1", "做一个待办应用", "new")
	if err != nil {
		t.Fatal(err)
	}
	if m := readProjectMetaAt(box, dir); m.GroupID != "g1" {
		t.Fatalf("项目应记录所属群，got %+v", m)
	}
	// 同群指定同一个目录：复用，不新建。
	again, err := ensureAutoProject(box, TaskOriginChat, "g1", "继续做待办应用", dir)
	if err != nil || again != dir {
		t.Fatalf("同群应复用项目目录，got %q err=%v", again, err)
	}
	// 别的群指定这个目录：不能串项目，只能新建。
	other, err := ensureAutoProject(box, TaskOriginChat, "g2", "做另一个项目", dir)
	if err != nil {
		t.Fatal(err)
	}
	if other == dir {
		t.Fatalf("别的群不能复用 g1 的项目")
	}
	hint := projectDirectory(box, TaskOriginChat, "g1", 8)
	if !strings.Contains(hint, dir) {
		t.Fatalf("同群项目清单应包含 %s：\n%s", dir, hint)
	}
	if strings.Contains(hint, other) {
		t.Fatalf("清单不该包含别的群的项目：\n%s", hint)
	}
}

func TestEnsureProjectSkeleton(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	created, err := ensureProjectSkeleton(box, (dirLifeProjects + "/tool"), "做一个记账工具")
	if err != nil {
		t.Fatal(err)
	}
	if len(created) != 3 {
		t.Fatalf("应创建 3 个骨架文件，got %+v", created)
	}
	for _, name := range []string{"PROJECT.md", "FEATURES.json", "PROGRESS.md"} {
		p, _ := box.Resolve((dirLifeProjects + "/tool/") + name)
		if _, serr := os.Stat(p); serr != nil {
			t.Fatalf("%s 没创建: %v", name, serr)
		}
	}
	// 再跑一次不应重复创建/覆盖
	created, err = ensureProjectSkeleton(box, (dirLifeProjects + "/tool"), "做一个记账工具")
	if err != nil || len(created) != 0 {
		t.Fatalf("已有骨架时不该重复创建: %+v err=%v", created, err)
	}
}

func TestValidateProjectCommandWhitelist(t *testing.T) {
	good := [][]string{
		{"go", "test", "./..."},
		{"go", "build", "./..."},
		{"npm", "test"},
		{"npm", "run", "build"},
		{"node", "--test"},
		{"node", "src/main.js"},
	}
	for _, argv := range good {
		if err := validateProjectCommand(argv); err != nil {
			t.Fatalf("应允许 %v: %v", argv, err)
		}
	}
	bad := [][]string{
		{"powershell", "-c", "x"},
		{"rm", "-rf", "."},
		{"node", "-e", "1"},
		{"node", "C:/Windows/x.js"},
		{"node", "../x.js"},
		{"go", "run", "."},
		{"npm", "install"},
	}
	for _, argv := range bad {
		if err := validateProjectCommand(argv); err == nil {
			t.Fatalf("应拒绝 %v", argv)
		}
	}
}

func TestRunProjectCommandSmoke(t *testing.T) {
	if _, err := lookPath("node.exe", "node"); err != nil {
		t.Skip("机器上没有 Node，跳过项目命令测试")
	}
	box := NewSandbox(t.TempDir(), 10, true)
	if _, _, err := box.WriteText("src/smoke.js", `console.log("smoke-ok")`+"\n", false); err != nil {
		t.Fatal(err)
	}
	out, err := runProjectCommand(context.Background(), box, []string{"node", "src/smoke.js"})
	if err != nil {
		t.Fatalf("项目命令失败: %v %s", err, out)
	}
	if !strings.Contains(out, "smoke-ok") {
		t.Fatalf("应看到脚本输出，got %q", out)
	}
}

func TestEnsureProjectDirCreatesAndReusesByWish(t *testing.T) {
	base := NewSandbox(t.TempDir(), 10, true)
	dir1, err := ensureProjectDir(base, dirLifeProjects, 7, "做一个记账工具", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(dir1, dirLifeProjects+"/") {
		t.Fatalf("项目目录应在 %s 下，got %q", dirLifeProjects, dir1)
	}
	// 同一个愿望再派一次，复用同一个目录。
	dir2, err := ensureProjectDir(base, dirLifeProjects, 7, "继续做记账工具", "")
	if err != nil || dir2 != dir1 {
		t.Fatalf("同一愿望应复用目录: %q vs %q err=%v", dir1, dir2, err)
	}
	// 不同愿望必须是不同目录。
	dir3, err := ensureProjectDir(base, dirLifeProjects, 8, "做一个别的工具", "")
	if err != nil {
		t.Fatal(err)
	}
	if dir3 == dir1 {
		t.Fatal("不同愿望不能共用项目目录")
	}
	// 项目元数据记录愿望号。
	p, _ := base.Resolve(dir1 + "/project.json")
	raw, err := os.ReadFile(p)
	if err != nil || !strings.Contains(string(raw), `"wish_id": 7`) {
		t.Fatalf("project.json 应记录 wish_id: %s err=%v", raw, err)
	}
	// 骨架文件在项目目录里，而不是家目录根。
	for _, name := range []string{"PROJECT.md", "FEATURES.json", "PROGRESS.md"} {
		abs, _ := base.Resolve(dir1 + "/" + name)
		if _, serr := os.Stat(abs); serr != nil {
			t.Fatalf("%s 不在项目目录里: %v", name, serr)
		}
	}
}

// 项目沙箱读不到父目录的输入时，要复制进项目 notes/ 并改写工单路径，
// 否则模型会一直按 life/notes/HANDOFF-xx.md 找不到文件（#57/#63/#64）。
func TestLocalizeProjectInputsCopiesExternal(t *testing.T) {
	base := NewSandbox(t.TempDir(), 10, true)
	if _, _, err := base.WriteText("life/notes/HANDOFF-58.md", "改写清单：给 assert 补消息", false); err != nil {
		t.Fatal(err)
	}
	dir := dirLifeProjects + "/p"
	sub, err := base.Sub(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := sub.WriteText("src/a.js", "console.log(1)\n", false); err != nil {
		t.Fatal(err)
	}
	brief := TaskBrief{
		Objective: "按 life/notes/HANDOFF-58.md 修 src/a.js",
		Inputs:    []string{"life/notes/HANDOFF-58.md", "src/a.js"},
	}
	got := localizeProjectInputs(base, sub, dir, brief, 7)
	if strings.Contains(got.Objective, "life/notes/HANDOFF-58.md") {
		t.Fatalf("Objective 里的外部路径应改写成项目内路径: %s", got.Objective)
	}
	want := []string{"notes/HANDOFF-58.md", "src/a.js"}
	if len(got.Inputs) != len(want) {
		t.Fatalf("Inputs 应被本地化: %+v", got.Inputs)
	}
	for i := range want {
		if got.Inputs[i] != want[i] {
			t.Fatalf("Inputs[%d]=%q, want %q", i, got.Inputs[i], want[i])
		}
	}
	if _, err := sub.ReadText("notes/HANDOFF-58.md", 1000); err != nil {
		t.Fatalf("外部输入应复制进项目 notes/: %v", err)
	}
}

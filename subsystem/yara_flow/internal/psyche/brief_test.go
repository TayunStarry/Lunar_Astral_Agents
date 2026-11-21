package psyche

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"YaraFlow/internal/llm"
)

func TestHumanSizeDoesNotLieAboutSmallFiles(t *testing.T) {
	// 707B 以前显示成 "0 KB"，模型据此判定"写入失败、内容为空"。
	if got := humanSize(707); got != "707 B" {
		t.Fatalf("707B 应显示 707 B，got %q", got)
	}
	if got := humanSize(586); got != "586 B" {
		t.Fatalf("586B 应显示 586 B，got %q", got)
	}
	if got := humanSize(2560); got != "2.5 KB" {
		t.Fatalf("2560B 应显示 2.5 KB，got %q", got)
	}
}

// 工单带参考链接时，必须明确告诉办公：本地找不到就先下载，别直接 blocked。
func TestTaskBriefRenderReferenceTellsDownloadFirst(t *testing.T) {
	b := TaskBrief{
		Objective:     "阅读文件 004-核心的真相.md",
		ReferenceURL:  "https://gzc-download.ftn.qq.com/ftn_handler/abc",
		ReferenceName: "004-核心的真相.md",
	}
	out := b.Render()
	for _, want := range []string{
		"004-核心的真相.md",
		"第一步就用 download_file",
		"url 参数只填链接本身",
		"只有下载真的报错",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("工单渲染缺少 %q：\n%s", want, out)
		}
	}
}

func TestTaskBriefAllowsWriteWithoutDeliverableForPlanning(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	// 心灵可以只给需求：没说交付到哪，交给办公先做只读规划。
	b := TaskBrief{Objective: "把情感分析Bot的权重原型补完", Mode: TaskModeWrite}
	if err := b.Normalize(TaskOriginPsyche, 0, box); err != nil {
		t.Fatalf("没说交付路径时应允许进入规划: %v", err)
	}
	if !b.NeedsPlan() || b.Deliverable != "" {
		t.Fatalf("应标记为需要规划: %+v", b)
	}

	// 一旦给了交付物，就必须落在 life/notes/ 或 life/projects/。
	bad := TaskBrief{Objective: "写一个脚本", Deliverable: "bubble_sort.js"}
	if err := bad.Normalize(TaskOriginPsyche, 0, box); err == nil {
		t.Fatal("不在 life/notes/ 或 life/projects/ 下的交付物应该拒绝")
	}

	ok := TaskBrief{Objective: "把结论补进指南", Deliverable: "life/notes/指南.md"}
	if err := ok.Normalize(TaskOriginPsyche, 0, box); err != nil {
		t.Fatalf("合法工单不该报错: %v", err)
	}
	if len(ok.NonGoals) == 0 || len(ok.DoneWhen) == 0 || len(ok.Outputs) != 1 {
		t.Fatalf("应自动补边界、完成标准和 outputs: %+v", ok)
	}
	if ok.NeedsPlan() {
		t.Fatalf("已有交付物时不该再花预算做规划: %+v", ok)
	}

	project := TaskBrief{Objective: "做一个多文件小工具", Deliverable: "life/projects/小工具/"}
	if err := project.Normalize(TaskOriginPsyche, 0, box); err != nil {
		t.Fatalf("life/projects/ 下的项目应该允许: %v", err)
	}
}

// done_when 要求"更新"的已有输入文件要进入 outputs，验收才会核对它是否真的被改。
func TestNormalizePromotesDoneWhenInputToOutput(t *testing.T) {
	b := TaskBrief{
		Objective:   "改测试并更新报告",
		Mode:        TaskModeWrite,
		Deliverable: "life/projects/测试-1/src/a.js",
		Outputs:     []string{"life/projects/测试-1/src/a.js"},
		Inputs:      []string{"life/projects/测试-1/docs/report.json"},
		DoneWhen:    []string{"测试通过并把结果写进 docs/report.json"},
	}
	if err := b.Normalize(TaskOriginPsyche, 0, nil); err != nil {
		t.Fatal(err)
	}
	if !containsString(b.Outputs, "life/projects/测试-1/docs/report.json") {
		t.Fatalf("done_when 点名的报告应进入交付物，got %+v", b.Outputs)
	}
}

func TestTaskBriefRejectsDeliverablePhrase(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	b := TaskBrief{Objective: "做十个项目", Deliverable: "10个实际项目文件"}
	if err := b.Normalize(TaskOriginPsyche, 0, box); err == nil {
		t.Fatal("需求描述不能当交付路径")
	}
}

func TestTaskBriefNormalizeDropsMissingInputs(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if _, _, err := box.WriteText("life/notes/real.md", "内容", false); err != nil {
		t.Fatal(err)
	}
	b := TaskBrief{
		Objective:   "整理两份笔记",
		Deliverable: "life/notes/out.md",
		Inputs:      []string{"life/notes/real.md", "life/notes/missing.md"},
	}
	if err := b.Normalize(TaskOriginPsyche, 0, box); err != nil {
		t.Fatal(err)
	}
	if len(b.Inputs) != 1 || b.Inputs[0] != "life/notes/real.md" {
		t.Fatalf("不存在的输入应被丢弃，got %+v", b.Inputs)
	}
}

func TestConfirmArtifactsExcludesDownloadsForPsyche(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	for _, rel := range []string{"life/notes/a.md", "life/downloads/b.zip", "office/tmp/c.txt"} {
		if _, _, err := box.WriteText(rel, "x", false); err != nil {
			t.Fatal(err)
		}
	}
	r := &WorkRunner{}
	start := time.Now().Add(-time.Minute)
	got := r.confirmArtifacts([]string{"life/notes/a.md", "life/downloads/b.zip", "office/tmp/c.txt"}, box, "", start, false)
	if len(got) != 1 || got[0] != "life/notes/a.md" {
		t.Fatalf("心灵任务的产物只该有 life/notes/a.md，got %+v", got)
	}

	// 群委托下载回来的文件本身就是交付物，可以计入。
	got = r.confirmArtifacts([]string{"life/notes/a.md", "life/downloads/b.zip", "office/tmp/c.txt"}, box, "", start, true)
	if len(got) != 2 {
		t.Fatalf("群委托应允许 downloads，got %+v", got)
	}
}

// 复验轮次/旧成品：任务开始前就存在的文件，只要被声明为产物就照样认；
// 临时目录和下载素材已经由路径规则排除，不需要再按修改时间筛。
func TestConfirmArtifactsKeepsDeclaredExistingFiles(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if _, _, err := box.WriteText("life/notes/old.md", "旧内容", false); err != nil {
		t.Fatal(err)
	}
	p, _ := box.Resolve("life/notes/old.md")
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	r := &WorkRunner{}
	got := r.confirmArtifacts([]string{"life/notes/old.md", "office/tmp/x.txt"}, box, "", time.Now(), false)
	if len(got) != 1 || got[0] != "life/notes/old.md" {
		t.Fatalf("已存在的成品应保留、临时目录仍应排除，got %+v", got)
	}
}

func TestGuardAllowsDownloadsWithinSandbox(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	brief := TaskBrief{Objective: "把两份笔记合进指南", Mode: TaskModeWrite, Deliverable: "life/notes/指南.md"}
	tc := llm.ToolCall{Function: llm.ToolCallFunction{
		Name:      "download_file",
		Arguments: `{"url":"https://example.com/36mb.zip"}`,
	}}
	// 统一办公不再按工单限制下载；带宽/目录由 download_file 自己控制。
	if msg, ok := guardToolCall(tc, box, brief, false, nil); !ok {
		t.Fatalf("公开链接应允许下载，got %q", msg)
	}
	tc.Function.Arguments = `{"url":"https://example.com/other.zip"}`
	if _, ok := guardToolCall(tc, box, brief, false, nil); !ok {
		t.Fatal("工单外的公开链接也应允许下载")
	}
}

func TestGuardAllowsWritesAnywhereInSandbox(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	brief := TaskBrief{Objective: "补指南", Mode: TaskModeWrite, Deliverable: "life/notes/指南.md"}

	okCall := llm.ToolCall{Function: llm.ToolCallFunction{
		Name: "write_file", Arguments: `{"path":"life/notes/指南.md","content":"x"}`,
	}}
	if _, ok := guardToolCall(okCall, box, brief, false, nil); !ok {
		t.Fatal("写交付物应该放行")
	}

	other := llm.ToolCall{Function: llm.ToolCallFunction{
		Name: "write_file", Arguments: `{"path":"life/notes/另一个版本.md","content":"x"}`,
	}}
	if _, ok := guardToolCall(other, box, brief, false, nil); !ok {
		t.Fatal("统一办公不再拦第二个文档；只要还在沙箱里就放行")
	}

	escape := llm.ToolCall{Function: llm.ToolCallFunction{
		Name: "write_file", Arguments: `{"path":"../outside.md","content":"x"}`,
	}}
	if _, ok := guardToolCall(escape, box, brief, false, nil); ok {
		t.Fatal("离开办公根目录的写入必须拦住")
	}
}

func TestGuardDeleteAnyFileInSandbox(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	brief := TaskBrief{Objective: "补指南", Mode: TaskModeWrite, Deliverable: "life/notes/指南.md"}
	del := llm.ToolCall{Function: llm.ToolCallFunction{
		Name: "delete_file", Arguments: `{"path":"life/notes/旧笔记.md"}`,
	}}
	// 统一办公允许删沙箱里的旧文件；不再要求"只能删这次写的"。
	if _, ok := guardToolCall(del, box, brief, false, map[string]bool{}); !ok {
		t.Fatal("沙箱里的旧文件应允许删除")
	}
	del.Function.Arguments = `{"path":"../outside.md"}`
	if _, ok := guardToolCall(del, box, brief, false, nil); ok {
		t.Fatal("离开办公根目录的删除必须拦住")
	}
}

func TestGuardEditAfterReadWithPrefixedPath(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	// 项目任务会把沙箱缩到项目目录，模型却常在 read 时写完整前缀、edit 时只写短路径。
	if _, _, err := box.WriteText("life/projects/bot/src/a.js", "console.log(1)\n", false); err != nil {
		t.Fatal(err)
	}
	sub, err := box.Sub("life/projects/bot")
	if err != nil {
		t.Fatal(err)
	}
	readFiles := map[string]bool{normalizeSandboxPath(sub, "life/projects/bot/src/a.js"): true}
	edit := llm.ToolCall{Function: llm.ToolCallFunction{
		Name: "edit_file", Arguments: `{"path":"src/a.js","old_text":"console.log(1)","new_text":"print(2)"}`,
	}}
	if msg, ok := guardToolCall(edit, sub, TaskBrief{}, false, nil, readFiles); !ok {
		t.Fatalf("完整前缀读过、短路径编辑应放行，got %q", msg)
	}
	// 没读过的文件仍然要拦，避免把守卫放松成"随便覆盖"。
	if _, ok := guardToolCall(edit, sub, TaskBrief{}, false, nil, map[string]bool{}); ok {
		t.Fatal("没读过原文的编辑必须拦住")
	}
}

func TestParseThinkTaskBriefFields(t *testing.T) {
	raw := `{"thoughts":["该补指南了"],"action":{"type":"task",
		"query":"把 I/O 流程和权限检查两节补进指南",
		"why":"定稿还缺这两节",
		"deliverable":"life/notes/指南.md",
		"inputs":["life/notes/办公循环研究借鉴笔记.md"],
		"done_when":["含 I/O 三段式","含权限检查"]}}`
	got, ok := parseThinkJSON(raw)
	if !ok || got.Action == nil {
		t.Fatalf("task action 应能解析: %+v", got)
	}
	if got.Action.Type != "task" || got.Action.Deliverable != "life/notes/指南.md" {
		t.Fatalf("任务字段没保留: %+v", got.Action)
	}
	if len(got.Action.Inputs) != 1 || len(got.Action.DoneWhen) != 2 {
		t.Fatalf("inputs/done_when 没保留: %+v", got.Action)
	}
	if len([]rune(got.Action.Query)) < 10 {
		t.Fatalf("query 不该再被截成短句: %q", got.Action.Query)
	}
}

func TestResultCardRoundTrip(t *testing.T) {
	c := ResultCard{TaskID: 7, Verdict: "failed", FailureCode: FailNoDeliverable, Missing: []string{"life/notes/a.md"}}
	got := ParseResultCard(c.Encode())
	if got.TaskID != 7 || got.Verdict != "failed" || got.FailureCode != FailNoDeliverable {
		t.Fatalf("结果卡往返丢了字段: %+v", got)
	}
}

func TestRoomSnapshotShowsNotesAndTaskCards(t *testing.T) {
	st := newTestStore(t, true)
	box := NewSandbox(t.TempDir(), 10, true)
	if _, _, err := box.WriteText(filepath.ToSlash("life/notes/guide.md"), "# 指南\n内容", false); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTask(&WorkTask{
		Origin: TaskOriginPsyche, Goal: "补指南", Status: TaskFailed,
		Title: "补指南", LastError: "没写出交付物",
		Verdict: ResultCard{TaskID: 1, Verdict: "failed", FailureCode: FailNoDeliverable, NextHint: "先读旧笔记"}.Encode(),
	}); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st, lifeSandbox: box}
	// 愿望续接：下一次思考要能看到"上次做到哪、还欠什么"，而不是只有愿望标题。
	wid, err := st.AddWish(Wish{Title: "情感分析Bot项目"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTask(&WorkTask{
		Origin: TaskOriginPsyche, Goal: "补 F3", Status: TaskDone, WishID: wid, Attempts: 1,
		Verdict: ResultCard{TaskID: 9, Verdict: "partial", Summary: "写完第一节",
			Missing: []string{"第二节"}, NextHint: "先补第二节"}.Encode(),
	}); err != nil {
		t.Fatal(err)
	}
	got := w.roomSnapshot()
	if !strings.Contains(got, "life/notes/guide.md") || !strings.Contains(got, "《指南》") {
		t.Fatalf("房间快照应列出笔记和标题:\n%s", got)
	}
	if !strings.Contains(got, "failed") || !strings.Contains(got, "no_deliverable") {
		t.Fatalf("房间快照应带上任务结论:\n%s", got)
	}
	if !strings.Contains(got, "愿望和上次做到哪") || !strings.Contains(got, "写完第一节") ||
		!strings.Contains(got, "还欠：第二节") {
		t.Fatalf("房间快照应带上愿望的上次进度:\n%s", got)
	}
}

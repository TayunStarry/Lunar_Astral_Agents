package psyche

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"YaraFlow/internal/harness"
	"YaraFlow/internal/llm"
)

// 待看里存的是 file:/<uuid>，NapCat 只认纯 uuid；前导斜杠必须去掉，
// 同时把文件名一起传给适配器，供它在 file_id 解不开时回查群文件列表。
func TestRefreshFileURLStripsLeadingSlash(t *testing.T) {
	st := newTestStore(t, true)
	oldURL := "https://gzc-download.ftn.qq.com/old"
	if _, err := st.AddStimulus(Stimulus{
		Kind:    "file_link",
		RefID:   "file:/abc-123-uuid",
		URL:     oldURL,
		GroupID: "262221051",
		Context: "钛宇星光阁发了文件：004-核心的真相.md",
	}); err != nil {
		t.Fatal(err)
	}
	var gotGroup, gotFile, gotName string
	w := &Watcher{store: st, fileURLResolver: func(group, file, name string) (string, error) {
		gotGroup, gotFile, gotName = group, file, name
		return "https://fresh", nil
	}}
	fresh, err := w.refreshFileURL(oldURL)
	if err != nil || fresh != "https://fresh" {
		t.Fatalf("换链失败: fresh=%q err=%v", fresh, err)
	}
	if gotGroup != "262221051" || gotFile != "abc-123-uuid" || gotName != "004-核心的真相.md" {
		t.Fatalf("传给 NapCat 的参数不对: group=%q file=%q name=%q", gotGroup, gotFile, gotName)
	}
}

// 工单带的群文件已经在 downloads 里时，不再重复下载，直接作为只读输入。
func TestPrefetchTaskFileUsesExistingDownload(t *testing.T) {
	home := t.TempDir()
	box := NewSandbox(home, 10, true)
	dl := filepath.Join(home, "life", "downloads")
	if err := os.MkdirAll(dl, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dl, "004-核心的真相.md"), []byte("正文"), 0o644); err != nil {
		t.Fatal(err)
	}
	brief := &TaskBrief{
		Objective:     "阅读 004-核心的真相.md",
		ReferenceURL:  "https://gzc-download.ftn.qq.com/expired",
		ReferenceName: "004-核心的真相.md",
	}
	prefetchTaskFile(context.Background(), box, brief)
	if !brief.Prefetched || brief.ReferenceURL != "" {
		t.Fatalf("已有下载文件时应直接标记预取，brief=%+v", brief)
	}
	if len(brief.Inputs) != 1 || !strings.HasSuffix(brief.Inputs[0], "004-核心的真相.md") {
		t.Fatalf("应把已有文件加进只读输入，got %v", brief.Inputs)
	}
}

// 预下载落盘的名字要跟原文件一致：哈希名没有扩展名，模型会把它当目录，
// 再去拼 life/downloads/<hash>/004-核心的真相.md，永远读不到。
func TestNameDownloadedFileKeepsOriginalName(t *testing.T) {
	home := t.TempDir()
	box := NewSandbox(home, 10, true)
	dl := filepath.Join(home, "life", "downloads")
	if err := os.MkdirAll(dl, 0o755); err != nil {
		t.Fatal(err)
	}
	hashName := "8c08210bee96429083dcab107b96f923c2be725f794437fdb3a95789ed415525"
	if err := os.WriteFile(filepath.Join(dl, hashName), []byte("正文"), 0o644); err != nil {
		t.Fatal(err)
	}
	rel := nameDownloadedFile(box, "life/downloads/"+hashName, "004-核心的真相.md")
	if rel != "life/downloads/004-核心的真相.md" {
		t.Fatalf("应改回原始文件名，got %q", rel)
	}
	if _, err := os.Stat(filepath.Join(dl, "004-核心的真相.md")); err != nil {
		t.Fatalf("重命名后文件应存在: %v", err)
	}
}

// 复验型续跑里，交付物往往在前几段就写好了；只要它仍在产物清单里，
// 本段没有重新写入也不能判成"没交"。
func TestConfirmDeliverablesAcceptsEarlierArtifact(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.md")
	if err := os.WriteFile(path, []byte("done"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	box := NewSandbox(dir, 10, true)
	r := &WorkRunner{}
	got := r.confirmDeliverables([]string{"a.md"}, []string{"a.md"}, box, "", false)
	if len(got) != 1 || got[0] != "a.md" {
		t.Fatalf("早先写好的交付物应被认可，got %+v", got)
	}
}

func TestExecToolReturnsFailureToModel(t *testing.T) {
	r := &WorkRunner{}
	out, ok := r.execTool(context.Background(), llm.ToolCall{
		Type:     "function",
		Function: llm.ToolCallFunction{Name: "list_files", Arguments: `{}`},
	}, nil)
	if ok {
		t.Fatalf("失败的工具调用不该返回成功，got %q", out)
	}
	if strings.TrimSpace(out) == "" {
		t.Fatal("失败原因必须回给模型，不能只写日志")
	}
}

func TestToolArgStringAnyAcceptsAliases(t *testing.T) {
	raw := `{"pattern":"白名单","path":"a.js"}`
	if got := toolArgStringAny(raw, "query", "pattern"); got != "白名单" {
		t.Fatalf("应接受 pattern 作为 query 的别名，got %q", got)
	}
	if got := toolArgStringAny(`{"query":" x "}`, "query"); got != "x" {
		t.Fatalf("应去掉首尾空白，got %q", got)
	}
	if got := toolArgStringAny(`{"path":"a.js"}`, "query", "pattern"); got != "" {
		t.Fatalf("没有关键词时应返回空，got %q", got)
	}
}

func TestCommandHintSuggestsAlternative(t *testing.T) {
	if !strings.Contains(commandHint("'node' 不是内部或外部命令"), "命令不存在") {
		t.Fatal("命令缺失应提示换命令")
	}
	if got := commandHint("AssertionError: 1 != 2"); got != "" {
		t.Fatalf("普通业务失败不该乱加提示，got %q", got)
	}
}

func TestPlanDeliverablesFallbackWhenModelForgets(t *testing.T) {
	plan := TaskPlan{Deliverables: []string{"report.md", "src/a.js"}}
	got := planDeliverablesAsDeclared(nil, plan)
	if len(got) != 2 || got[0] != "report.md" {
		t.Fatalf("模型没声明时应按计划兜底，got %+v", got)
	}
	// 模型自己声明了就以它为准，不硬塞计划里的内部文件。
	got = planDeliverablesAsDeclared([]string{"mine.md"}, plan)
	if len(got) != 1 || got[0] != "mine.md" {
		t.Fatalf("模型已声明时不该被计划覆盖，got %+v", got)
	}
	if got := planDeliverablesAsDeclared(nil, TaskPlan{}); got != nil {
		t.Fatalf("没有计划时保持空，got %+v", got)
	}
}

func TestSettleBudgetCutTaskWhenOutputsPresent(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if _, _, err := box.WriteText("report.md", "# 说明\n内容", false); err != nil {
		t.Fatal(err)
	}
	task := &LifeTask{Verdict: "partial", Missing: []string{"预算用完提前收尾"}}
	plan := TaskPlan{Deliverables: []string{"report.md"}}
	if !settleBudgetCutTask(task, plan, box) {
		t.Fatal("交付物齐了应按完成收尾")
	}
	if task.Verdict != "done" || len(task.Missing) != 0 || task.NextHint != "" {
		t.Fatalf("收尾结果不对: %+v", task)
	}
	// 计划里还有一个没写出来：不能把半成品报成完成。
	half := &LifeTask{Verdict: "partial"}
	if settleBudgetCutTask(half, TaskPlan{Deliverables: []string{"report.md", "src/a.js"}}, box) {
		t.Fatal("还有交付物没落盘时不该收成 done")
	}
	if half.Verdict != "partial" {
		t.Fatalf("不该改 verdict: %+v", half)
	}
	// 空文件不算交付。
	if _, _, err := box.WriteText("empty.md", "   ", false); err != nil {
		t.Fatal(err)
	}
	if settleBudgetCutTask(&LifeTask{Verdict: "partial"}, TaskPlan{Deliverables: []string{"empty.md"}}, box) {
		t.Fatal("空交付物不该被当成做完")
	}
}

func TestWorkIndexListsTopLevel(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if _, _, err := box.WriteText("life/notes/idea.md", "想法", false); err != nil {
		t.Fatal(err)
	}
	got := workIndex(box)
	// 根沙箱只列家目录根：顶层是 life/office 两个目录，不含正文。
	if !strings.Contains(got, "life") || !strings.Contains(got, "office") {
		t.Fatalf("开工索引应列出顶层目录:\n%s", got)
	}
	sub, err := box.Sub("life/notes")
	if err != nil {
		t.Fatal(err)
	}
	got = workIndex(sub)
	if !strings.Contains(got, "idea.md") {
		t.Fatalf("子沙箱的开工索引应列出里面的文件:\n%s", got)
	}
}

func TestToolDefinitionsAlwaysExposeOfficeTools(t *testing.T) {
	r := &WorkRunner{}
	// 统一办公：不再按任务类型/有没有计划裁剪工具。
	names := map[string]bool{}
	for _, d := range r.toolDefinitionsFor(TaskBrief{Mode: TaskModeRead}, false, false, "12345") {
		names[d.Function.Name] = true
	}
	want := []string{
		"write_file", "edit_file", "delete_file", "archive_files",
		"run_command", "present", "todo_write", "submit_result",
		"download_file", "browse", "extract_archive", "run_project_check", "git_checkpoint",
	}
	for _, name := range want {
		if !names[name] {
			t.Fatalf("%s 应始终可见", name)
		}
	}
}

func TestApplyTodosReplacesWholeList(t *testing.T) {
	plan := TaskPlan{Items: []PlanItem{{Text: "旧步骤", Status: "pending"}}}
	raw := `{"todos":[{"content":"读现有代码","status":"completed"},{"content":"改权重函数","status":"in_progress"},{"content":"跑测试","status":"pending"}]}`
	out, ok := plan.ApplyTodos(raw)
	if !ok {
		t.Fatalf("整表替换应成功: %s", out)
	}
	if len(plan.Items) != 3 || plan.Items[0].Status != "done" || plan.Items[1].Status != "doing" {
		t.Fatalf("状态/内容没换成新的: %+v", plan.Items)
	}
	if strings.Contains(out, "旧步骤") || !strings.Contains(out, "1 进行中") || !strings.Contains(out, "1 已完成") {
		t.Fatalf("返回应带 counts 且不残留旧清单: %s", out)
	}
	// 完成的和没做的都要列出来；只剩下没做的。
	if open := plan.OpenItems(); len(open) != 2 {
		t.Fatalf("未完成项应为 2，got %+v", open)
	}
}

func TestApplyTodosRejectsInvalidList(t *testing.T) {
	plan := TaskPlan{}
	if _, ok := plan.ApplyTodos(`{"todos":[]}`); ok {
		t.Fatal("空清单应被拒绝")
	}
	if _, ok := plan.ApplyTodos(`{"todos":[{"content":"a","status":"in_progress"},{"content":"b","status":"in_progress"}]}`); ok {
		t.Fatal("同一时间两个 in_progress 应被拒绝")
	}
	// 重复步骤只留一条、工具名那一条直接丢掉：个别行写错不该退整张清单。
	if _, ok := plan.ApplyTodos(`{"todos":[{"content":"读代码","status":"pending"},{"content":"读代码","status":"pending"}]}`); !ok {
		t.Fatal("重复步骤应去重后接受")
	}
	if len(plan.Items) != 1 {
		t.Fatalf("重复步骤应去重: %+v", plan.Items)
	}
	if _, ok := plan.ApplyTodos(`{"todos":[{"content":"read_file","status":"pending"},{"title":"看测试文件","status":"pending"}]}`); !ok {
		t.Fatal("工具名那一行应跳过、其余步骤保留")
	}
	if len(plan.Items) != 1 || plan.Items[0].Text != "看测试文件" {
		t.Fatalf("工具名不该被当成待办: %+v", plan.Items)
	}
	// 被拒绝时不改动原清单。
	plan = TaskPlan{Items: []PlanItem{{Text: "原步骤", Status: "doing"}}}
	if _, ok := plan.ApplyTodos(`{"todos":[{"content":"a","status":"in_progress"},{"content":"b","status":"in_progress"}]}`); ok {
		t.Fatal("非法清单应被拒绝")
	}
	if len(plan.Items) != 1 || plan.Items[0].Text != "原步骤" {
		t.Fatalf("非法清单不该覆盖原清单: %+v", plan.Items)
	}
}

func TestParseSubmitResultArgsValidatesSchema(t *testing.T) {
	task, msg := parseSubmitResultArgs(`{"title":"写好了","summary":"写完了冒泡排序","verdict":"done","artifacts":["bubble_sort.js"],"deliverables":["bubble_sort.js"]}`)
	if task == nil || msg != "" {
		t.Fatalf("合法结果卡应通过: task=%+v msg=%s", task, msg)
	}
	if task.Verdict != "done" || len(task.Artifacts) != 1 {
		t.Fatalf("字段没解析对: %+v", task)
	}
	// 漏 title / verdict 自动补齐，不退回整张结果卡。
	derived, msg := parseSubmitResultArgs(`{"title":"","summary":"写完了冒泡排序","verdict":"done"}`)
	if msg != "" || derived == nil || derived.Title == "" {
		t.Fatalf("缺 title 应自动补齐: task=%+v msg=%s", derived, msg)
	}
	odd, msg := parseSubmitResultArgs(`{"title":"x","summary":"y","verdict":"finished"}`)
	if msg != "" || odd == nil || odd.Verdict != "partial" {
		t.Fatalf("未知 verdict 应按 partial 接受: task=%+v msg=%s", odd, msg)
	}
	if _, msg := parseSubmitResultArgs(`not json`); msg == "" {
		t.Fatal("坏 JSON 应被拒绝")
	}
	// 小模型常把数组写成字符串；要能自动拆开，而不是整条拒绝。
	tolerant, msg := parseSubmitResultArgs(`{"title":"写好了","summary":"ok","verdict":"done","key_points":"先读代码；再改函数","artifacts":"a.js、b.js"}`)
	if tolerant == nil || msg != "" {
		t.Fatalf("字符串形式数组应被兼容: task=%+v msg=%s", tolerant, msg)
	}
	if len(tolerant.KeyPoints) != 2 || len(tolerant.Artifacts) != 2 {
		t.Fatalf("字符串数组没拆开: %+v", tolerant)
	}
}

// present 只登记当前沙箱里真实存在的非空文件；它就是最终交付声明。
func TestPresentDeliverables(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if _, _, err := box.WriteText("life/notes/成品.md", "内容", false); err != nil {
		t.Fatal(err)
	}
	set := &harness.DeliverableSet{}
	out, ok := presentDeliverables(box, "", `{"files":[{"path":"life/notes/成品.md","description":"最终报告"}]}`, set)
	if !ok {
		t.Fatalf("合法交付应登记成功: %s", out)
	}
	if set.Len() != 1 || set.Paths()[0] != "life/notes/成品.md" {
		t.Fatalf("登记的路径不对: %+v", set.Files())
	}
	if set.Files()[0].Description != "最终报告" {
		t.Fatalf("描述没带上: %+v", set.Files()[0])
	}

	// 纯路径数组 / deliverables 别名也接受：小模型常这样写。
	plain := &harness.DeliverableSet{}
	if _, ok := presentDeliverables(box, "", `{"deliverables":["life/notes/成品.md"]}`, plain); !ok || plain.Len() != 1 {
		t.Fatalf("纯路径数组应能登记: %+v", plain.Files())
	}

	// 不存在、空文件、目录、越界路径都不能登记。
	if _, _, err := box.WriteText("life/notes/空.md", "", false); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"files":[]}`,
		`{"files":[{"path":"life/notes/不存在.md"}]}`,
		`{"files":[{"path":"life/notes/空.md"}]}`,
		`{"files":[{"path":"../外面.md"}]}`,
		`{"files":[{"path":"life/notes"}]}`,
	} {
		if _, ok := presentDeliverables(box, "", raw, set); ok {
			t.Fatalf("不该登记成功: %s", raw)
		}
	}
}

// 交付物只要真实存在就该认，不要求它在本段产物清单里：
// 复验轮次和 present 登记的老成品都不在这段 written 里。
func TestConfirmDeliverablesKeepsExistingFileNotInArtifacts(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if _, _, err := box.WriteText("life/notes/成品.md", "内容", false); err != nil {
		t.Fatal(err)
	}
	r := &WorkRunner{}
	got := r.confirmDeliverables([]string{"life/notes/成品.md"}, nil, box, "", false)
	if len(got) != 1 || got[0] != "life/notes/成品.md" {
		t.Fatalf("已存在的交付物应保留，got %+v", got)
	}
}

// 群发类工具只在任务来自真实群聊时投放；本地私聊来源是 local:<uid>。
func TestOfficeGroupMessageOnlyForRealGroup(t *testing.T) {
	r := &WorkRunner{}
	has := func(groupID string) bool {
		for _, d := range r.toolDefinitionsFor(TaskBrief{Mode: TaskModeRead}, false, false, groupID) {
			if d.Function.Name == "send_group_message" {
				return true
			}
		}
		return false
	}
	if has("local:local_user") {
		t.Fatal("本地私聊任务不应投放 send_group_message")
	}
	if !has("12345") {
		t.Fatal("真实群聊任务应保留 send_group_message")
	}
}

func TestOfficeToolCatalogMatchesProjection(t *testing.T) {
	catalog := OfficeToolCatalog()
	if len(catalog) != len(officeToolDefinitions()) {
		t.Fatalf("目录应覆盖全部办公工具，got %d", len(catalog))
	}
	// 每个工具都要标出授予条件；漏标会在工具页被误显示成“基础只读”。
	for _, info := range catalog {
		if len(info.Access) == 0 {
			t.Fatalf("%s 缺少授予条件", info.Name)
		}
	}

	r := &WorkRunner{}
	granted := map[string]bool{}
	for _, d := range r.toolDefinitionsFor(TaskBrief{Mode: TaskModeRead}, false, false, "12345") {
		granted[d.Function.Name] = true
	}
	for _, info := range catalog {
		// 统一办公不再按任务投影：目录里的每个工具都应始终下发。
		if !granted[info.Name] {
			t.Fatalf("%s 应始终下发", info.Name)
		}
	}
}

func TestResolveTaskTargetUsesPendingStimulus(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	const realURL = "https://gzc-download.example.com/x.zip"
	if _, err := st.AddStimulus(Stimulus{
		Kind:       "file_link",
		RefID:      "file:f1",
		URL:        realURL,
		Context:    "Ember发了文件：PCL 正式版 2.13.0.1.zip",
		GroupID:    "g1",
		SenderName: "Ember",
	}); err != nil {
		t.Fatal(err)
	}

	// 模型只看得见标题，写不出真链接：命中哪条待看就换成那条的真链接。
	got, stim := w.resolveTaskTarget("PCL 正式版 2.13.0.1.zip")
	if got != realURL {
		t.Fatalf("target 应换成真链接，got %q", got)
	}
	if stim == nil || stim.GroupID != "g1" {
		t.Fatalf("应带出对应的待看条目: %+v", stim)
	}

	// 已经命中不了的标题，不能再兜底抓第一条文件待看——那会把无关链接塞进任务。
	if got, stim := w.resolveTaskTarget("完全无关的另一件事"); got != "" || stim != nil {
		t.Fatalf("不该把无关待看塞进任务，got %q stim=%+v", got, stim)
	}

	// 已经是公开链接的原样保留。
	if got, _ := w.resolveTaskTarget(realURL); got != realURL {
		t.Fatalf("公开链接不该被改写，got %q", got)
	}
}

func TestParseLifeTaskJSONDraftAndArtifacts(t *testing.T) {
	raw := `{"title":"整理完了","summary":"看完了","feeling":"挺有意思","draft":"@某人 看完啦，C:\\Users\\a\\x.txt 就不贴了","artifacts":["life/notes/a.md","life/notes/b.md"]}`
	task := parseLifeTaskJSON(raw)
	if task == nil {
		t.Fatal("parse failed")
	}
	if task.Draft != "@某人 看完啦，C:\\Users\\a\\x.txt 就不贴了" {
		t.Fatalf("draft = %q", task.Draft)
	}
	if len(task.Artifacts) != 2 || task.Artifacts[0] != "life/notes/a.md" {
		t.Fatalf("artifacts = %+v", task.Artifacts)
	}
}

func TestStepLineIsReadable(t *testing.T) {
	out := "【最近群消息，按时间】\n[星月智能(710834920)] 月华：刚看了变人鱼（23:39）\n[养猪场(974149426)] 岩琪月：笑死（23:40）"
	if got := stepLine("recent_messages", `{"hours":24}`, out); got != "翻了最近的群消息（2 条）" {
		t.Fatalf("recent_messages 步骤应可读，got %q", got)
	}
	if got := stepLine("search_messages", `{"keyword":"变人鱼"}`, ""); !strings.Contains(got, "变人鱼") {
		t.Fatalf("search_messages 应带上关键词，got %q", got)
	}
	if got := stepLine("write_file", `{"path":"a.js"}`, "已写入 a.js（20 字节）"); got != "已写入 a.js（20 字节）" {
		t.Fatalf("write_file 应保留真实结果，got %q", got)
	}
}

func TestPlainFinalTextDropsBrokenJSON(t *testing.T) {
	// 合法 JSON 不该被当成摘要；解析失败时交给兜底。
	if got := plainFinalText(`{"title":"x","summary":"y"}`); got != "" {
		t.Fatalf("JSON 不该当纯文本摘要，got %q", got)
	}
	if got := plainFinalText("  ```json\n我翻了群消息，但没找到硬盘报价\n```  "); !strings.Contains(got, "硬盘报价") {
		t.Fatalf("纯文本应收下并去掉围栏，got %q", got)
	}
}

func TestFallbackTaskSummaryOnlyMentionsWrittenFiles(t *testing.T) {
	got := fallbackTaskSummary(map[string]bool{"fibonacci.js": true}, "", "")
	if !strings.Contains(got, "fibonacci.js") {
		t.Fatalf("兜底摘要应包含写出来的文件，got %q", got)
	}
	// 有交付物时，摘要要带上"写到哪 + 本来要做什么"。
	got = fallbackTaskSummary(map[string]bool{"life/notes/a.js": true}, "补齐权重函数", "life/notes/a.js")
	if !strings.Contains(got, "life/notes/a.js") || !strings.Contains(got, "补齐权重函数") {
		t.Fatalf("兜底摘要应包含交付物和目标，got %q", got)
	}
	// 没有产物时必须返回空，让调用方按失败处理；不能把工具流水当结论。
	if got := fallbackTaskSummary(map[string]bool{}, "", ""); got != "" {
		t.Fatalf("没有产物时不该编摘要，got %q", got)
	}
}

func TestFormatRecentMessages(t *testing.T) {
	now := time.Now()
	list := []RecentMessage{
		{GroupID: "710834920", GroupName: "星月智能", SenderName: "月华", Content: "刚看了变人鱼", Timestamp: now.UnixMilli()},
		{GroupID: "974149426", GroupName: "养猪场", SenderName: "语瞳", Content: "我也去听听", Timestamp: now.UnixMilli(), Outgoing: true},
	}
	got := formatRecentMessages(list, now)
	if !strings.Contains(got, "[星月智能(710834920)] 月华：刚看了变人鱼") {
		t.Fatalf("缺少群名/群号/发言内容:\n%s", got)
	}
	if !strings.Contains(got, "你：我也去听听") {
		t.Fatalf("自己的消息应标成你:\n%s", got)
	}
}

func TestParseLifeTaskTargetGroup(t *testing.T) {
	task := parseLifeTaskJSON(`{"title":"写完了","summary":"ok","draft":"发这里","target_group":"710834920"}`)
	if task == nil || task.TargetGroup != "710834920" {
		t.Fatalf("合法群号应保留: %+v", task)
	}
	// 群名也保留，交给分享前按最近活跃群解析；解析不到会回退来源群。
	named := parseLifeTaskJSON(`{"title":"写完了","summary":"ok","target_group":"星月智能"}`)
	if named == nil || named.TargetGroup != "星月智能" {
		t.Fatalf("群名应保留: %+v", named)
	}
}

func TestResolveShareGroup(t *testing.T) {
	w := &Watcher{recentByGroup: map[string]*groupChat{
		"710834920": {Name: "星月智能", LastAt: 100},
		"974149426": {Name: "养猪场", LastAt: 200},
		"private_1": {Name: "月华", LastAt: 300},
	}}

	// 空目标 = 回来源群。
	if got, ok := w.resolveShareGroup("", "710834920"); !ok || got != "710834920" {
		t.Fatalf("空目标应回来源群，got %q ok=%v", got, ok)
	}
	// 群号直接命中。
	if got, ok := w.resolveShareGroup("974149426", "710834920"); !ok || got != "974149426" {
		t.Fatalf("群号应命中，got %q ok=%v", got, ok)
	}
	// 群名（含部分匹配）解析成群号。
	if got, ok := w.resolveShareGroup("星月", "974149426"); !ok || got != "710834920" {
		t.Fatalf("群名应解析成群号，got %q ok=%v", got, ok)
	}
	// 私聊不参与群分享。
	if _, ok := w.resolveShareGroup("月华", "710834920"); ok {
		t.Fatalf("私聊不该被当成可分享群")
	}
	// 解析不到就失败，调用方回退来源群。
	if _, ok := w.resolveShareGroup("不存在的群", "710834920"); ok {
		t.Fatalf("不存在的群不该解析成功")
	}
}

func TestShareTargetForFallsBackToSource(t *testing.T) {
	w := &Watcher{recentByGroup: map[string]*groupChat{
		"710834920": {Name: "星月智能", LastAt: 100},
	}}
	// 没填群：发来源群，不审批。
	if got, need := w.shareTargetFor(&LifeTask{}, "710834920"); got != "710834920" || need {
		t.Fatalf("没填群应回来源群，got %q need=%v", got, need)
	}
	// 填了同一个群：不算跨群。
	if got, need := w.shareTargetFor(&LifeTask{TargetGroup: "星月智能"}, "710834920"); got != "710834920" || need {
		t.Fatalf("同名群不该算跨群，got %q need=%v", got, need)
	}
	// 解析不到：回退来源群，也不审批。
	if got, need := w.shareTargetFor(&LifeTask{TargetGroup: "查无此群"}, "710834920"); got != "710834920" || need {
		t.Fatalf("解析不到应回退来源群，got %q need=%v", got, need)
	}
}

func TestGroupDirectoryListsGroupsOnly(t *testing.T) {
	w := &Watcher{recentByGroup: map[string]*groupChat{
		"710834920": {Name: "星月智能", LastAt: 100},
		"974149426": {Name: "养猪场", LastAt: 200},
		"private_1": {Name: "月华", LastAt: 300},
	}}
	got := w.groupDirectory(8)
	if !strings.Contains(got, "710834920 星月智能") || !strings.Contains(got, "974149426 养猪场") {
		t.Fatalf("群清单缺内容:\n%s", got)
	}
	if strings.Contains(got, "private_1") {
		t.Fatalf("群清单不该包含私聊:\n%s", got)
	}
	// 最近活跃的排前面。
	if strings.Index(got, "974149426") > strings.Index(got, "710834920") {
		t.Fatalf("应按最近活跃排序:\n%s", got)
	}
}

func TestBaseNamesFromInternalPaths(t *testing.T) {
	got := baseNames([]string{"office/tmp/分享包-14.zip", "office/tasks/14/README.md", "office/tasks/14/projects/a/src/main.js", "office/tasks/14/README.md"})
	want := []string{"分享包-14.zip", "README.md", "main.js"}
	if len(got) != len(want) {
		t.Fatalf("文件名去重不对: %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("第 %d 个应为 %q，got %+v", i, want[i], got)
		}
	}
}

func TestCarryOverChatInputs(t *testing.T) {
	st := newTestStore(t, true)
	box := NewSandbox(t.TempDir(), 10, true)
	w := &Watcher{store: st, lifeSandbox: box}

	prevID, err := st.CreateTask(&WorkTask{Origin: TaskOriginChat, SourceGroup: "g1", Goal: "写日志摘要", Status: TaskDone})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := box.WriteText(fmt.Sprintf("office/tasks/%d/log_summary.md", prevID), "# 摘要", false); err != nil {
		t.Fatal(err)
	}
	arts, _ := json.Marshal([]string{fmt.Sprintf("office/tasks/%d/log_summary.md", prevID)})
	prev, _ := st.TaskByID(prevID)
	prev.Artifacts = string(arts)
	if err := st.UpdateTask(prev); err != nil {
		t.Fatal(err)
	}

	curID, err := st.CreateTask(&WorkTask{Origin: TaskOriginChat, SourceGroup: "g1", Goal: "分析 log_summary.md 并修正", Status: TaskQueued})
	if err != nil {
		t.Fatal(err)
	}
	cur, _ := st.TaskByID(curID)
	brief := &TaskBrief{Objective: "分析 log_summary.md 并修正"}
	w.carryOverChatInputs(cur, brief)

	if len(brief.Inputs) != 1 || brief.Inputs[0] != "log_summary.md" {
		t.Fatalf("应把上次产物带进输入，got %+v", brief.Inputs)
	}
	if _, err := box.Resolve(fmt.Sprintf("office/tasks/%d/log_summary.md", curID)); err != nil {
		t.Fatalf("复制后的路径不对: %v", err)
	}
	if _, serr := os.Stat(mustResolve(t, box, fmt.Sprintf("office/tasks/%d/log_summary.md", curID))); serr != nil {
		t.Fatalf("文件应已复制到新任务目录: %v", serr)
	}

	// 不同群、没点名文件都不带。
	other := &TaskBrief{Objective: "随便聊两句"}
	w.carryOverChatInputs(&WorkTask{ID: curID, Origin: TaskOriginChat, SourceGroup: "g2"}, other)
	if len(other.Inputs) != 0 {
		t.Fatalf("不同群不该带文件: %+v", other.Inputs)
	}
}

func mustResolve(t *testing.T, box *Sandbox, rel string) string {
	t.Helper()
	p, err := box.Resolve(rel)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestIncompleteTaskSendsOneBundle(t *testing.T) {
	st := newTestStore(t, true)
	box := NewSandbox(t.TempDir(), 10, true)
	for _, rel := range []string{"life/notes/a.js", "life/notes/b.js"} {
		if _, _, err := box.WriteText(rel, "print('x')", false); err != nil {
			t.Fatal(err)
		}
	}
	w := &Watcher{store: st, lifeSandbox: box}
	var names []string
	w.fileSendFn = func(groupID, filePath, fileName string) error {
		names = append(names, fileName)
		return nil
	}
	task := &LifeTask{
		Title:     "半成品",
		Verdict:   "failed",
		Missing:   []string{"src/c.js"},
		Artifacts: []string{"life/notes/a.js", "life/notes/b.js"},
	}
	got, failed := w.sendTaskArtifacts("g1", task, 1, true)
	if failed != 0 || len(got) != 1 || !strings.HasSuffix(got[0], ".zip") {
		t.Fatalf("没做完时应打成一个包，got %+v failed=%d", got, failed)
	}
	if len(names) != 1 || !strings.HasSuffix(names[0], ".zip") {
		t.Fatalf("群里应只收到一个压缩包，got %+v", names)
	}
	// 包里应带一份原因说明。
	if _, err := box.Resolve("office/tmp/未完成说明-半成品.md"); err != nil {
		t.Fatalf("原因说明路径不对: %v", err)
	}
}

func TestTaskNotifyFramesAsOwnWork(t *testing.T) {
	w := &Watcher{}
	var got string
	w.taskNotifyFn = func(groupID, text string) { got = text }
	task := &LifeTask{
		Verdict:   "partial",
		Title:     "10个项目任务",
		Summary:   "完成了4个",
		Artifacts: []string{"office/tasks/17/a.js", "office/tasks/17/b.js"},
		Missing:   []string{"还缺 project_9"},
	}
	w.notifyTaskDone(&WorkTask{ID: 17, SourceGroup: "g1"}, task, nil,
		[]string{"office/tmp/未完成-x.zip"}, 0)
	if !strings.Contains(got, "做了一部分") || !strings.Contains(got, "实际产出 2 个文件") {
		t.Fatalf("完成通知应说清做了一部分和实际产物: %s", got)
	}
	if !strings.Contains(got, "不是别人发给你") {
		t.Fatalf("通知要让聊天侧知道这是她自己的成果: %s", got)
	}
}

func TestPickDeliverablesHonorsExplicitChoice(t *testing.T) {
	// 心灵自己的分享：没有明确填 deliverables 就是这次不发文件，不拿 artifacts 顶替。
	task := &LifeTask{Artifacts: []string{"a.md", "b.zip"}}
	if got := pickDeliverables(task, true); len(got) != 0 {
		t.Fatalf("心灵分享没选交付物时不该发文件，got %+v", got)
	}
	// 明确填了包就只发包。
	task.Deliverables = []string{"b.zip"}
	if got := pickDeliverables(task, true); len(got) != 1 || got[0] != "b.zip" {
		t.Fatalf("应只发包，got %+v", got)
	}
	// 聊天委托没填时兜底：有包发包，没有包发产物。
	chat := &LifeTask{Artifacts: []string{"a.md", "b.zip"}}
	if got := pickDeliverables(chat, false); len(got) != 1 || got[0] != "b.zip" {
		t.Fatalf("聊天委托兜底应优先发包，got %+v", got)
	}
	plain := &LifeTask{Artifacts: []string{"a.md"}}
	if got := pickDeliverables(plain, false); len(got) != 1 || got[0] != "a.md" {
		t.Fatalf("聊天委托没有包时应发产物，got %+v", got)
	}
}

func TestShareWorkResultSendsTextAndFiles(t *testing.T) {
	st := newTestStore(t, true)
	box := NewSandbox(t.TempDir(), 10, true)
	if _, _, err := box.WriteText("life/notes/a.md", "hello", false); err != nil {
		t.Fatal(err)
	}

	w := &Watcher{store: st, lifeSandbox: box}
	var texts []string
	var files []string
	w.speakFn = func(groupID, text string) error {
		texts = append(texts, groupID+":"+text)
		return nil
	}
	w.fileSendFn = func(groupID, filePath, fileName string) error {
		files = append(files, groupID+":"+fileName)
		return nil
	}

	w.shareWorkResult("g1", &LifeTask{
		Draft:        "@月华 写好了，在 C:\\Users\\me\\a.txt 里",
		Artifacts:    []string{"life/notes/a.md"},
		Deliverables: []string{"life/notes/a.md"},
	}, false)
	// 没有配额限制：第二次照样发。
	w.shareWorkResult("g1", &LifeTask{Draft: "再补一句"}, false)

	if len(texts) != 2 {
		t.Fatalf("文本应发 2 次，实际 %d: %+v", len(texts), texts)
	}
	if strings.Contains(texts[0], "@") || strings.Contains(texts[0], `C:\Users`) {
		t.Fatalf("发群前应清洗 @ 和绝对路径: %q", texts[0])
	}
	if len(files) != 1 || files[0] != "g1:a.md" {
		t.Fatalf("文件发送不对: %+v", files)
	}

	acts, err := st.Acts(10)
	if err != nil || len(acts) < 2 {
		t.Fatalf("应记录 share 活动: %+v err=%v", acts, err)
	}
	for _, a := range acts {
		if a.Activity != "share" {
			t.Fatalf("活动类型应为 share: %+v", a)
		}
	}
}

func TestShareWorkResultSkipsPrivateAndEmpty(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	var texts, files int
	w.speakFn = func(string, string) error {
		texts++
		return nil
	}
	w.fileSendFn = func(string, string, string) error {
		files++
		return nil
	}

	w.shareWorkResult("private_123", &LifeTask{Draft: "私聊不发"}, false)
	w.shareWorkResult("g1", &LifeTask{Draft: ""}, false)
	w.shareWorkResult("g1", &LifeTask{Draft: "   "}, false)

	if texts != 0 || files != 0 {
		t.Fatalf("私聊/空内容都不该发: texts=%d files=%d", texts, files)
	}
}

func TestVerifyFileFormatOfficeAndArchive(t *testing.T) {
	dir := t.TempDir()
	writeZip := func(name string, files map[string]string) string {
		p := filepath.Join(dir, name)
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		zw := zip.NewWriter(f)
		for member, body := range files {
			w, cerr := zw.Create(member)
			if cerr != nil {
				t.Fatal(cerr)
			}
			if _, werr := w.Write([]byte(body)); werr != nil {
				t.Fatal(werr)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		return p
	}

	if err := verifyFileFormat(writeZip("ok.zip", map[string]string{"a.txt": "hi"})); err != nil {
		t.Fatalf("正常压缩包应通过: %v", err)
	}
	if err := verifyFileFormat(writeZip("ok.docx", map[string]string{"word/document.xml": "<w/>"})); err != nil {
		t.Fatalf("结构完整的 docx 应通过: %v", err)
	}
	if err := verifyFileFormat(writeZip("fake.docx", map[string]string{"a.txt": "hi"})); err == nil {
		t.Fatal("缺少 word/document.xml 的不该算 docx")
	}

	bad := filepath.Join(dir, "bad.pdf")
	if err := os.WriteFile(bad, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyFileFormat(bad); err == nil {
		t.Fatal("文件头不对的不该算 PDF")
	}
	good := filepath.Join(dir, "good.pdf")
	if err := os.WriteFile(good, []byte("%PDF-1.4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyFileFormat(good); err != nil {
		t.Fatalf("文件头正确的 PDF 应通过: %v", err)
	}
}

func TestPlanSatisfiedRequiresDoneAndDeliverable(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if _, _, err := box.WriteText("life/notes/ok.md", "内容", false); err != nil {
		t.Fatal(err)
	}
	brief := TaskBrief{Mode: TaskModeWrite, Deliverable: "life/notes/ok.md"}

	if planSatisfied(TaskPlan{}, brief, box) {
		t.Fatal("没有计划时不该判成做完了")
	}
	open := TaskPlan{Items: []PlanItem{{Text: "写文件", Status: "doing"}}}
	if planSatisfied(open, brief, box) {
		t.Fatal("还有未完成项时不该判成做完了")
	}
	done := TaskPlan{Items: []PlanItem{{Text: "写文件", Status: "done"}}}
	if !planSatisfied(done, brief, box) {
		t.Fatal("计划项都完成且交付物在，应该判成不欠工作")
	}
	if planSatisfied(done, TaskBrief{Mode: TaskModeWrite, Deliverable: "life/notes/missing.md"}, box) {
		t.Fatal("交付物不在时不该判成做完了")
	}
}

// 统一办公不再拦"第二个版本"；只要写入留在办公根目录内就允许。
func TestGuardAllowsHelperAndSecondDocInSandbox(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	brief := TaskBrief{
		Mode:        TaskModeWrite,
		Deliverable: "life/notes/音频素材清单.md",
		Outputs:     []string{"life/notes/音频素材清单.md"},
	}
	mk := func(name, path string) llm.ToolCall {
		return llm.ToolCall{Function: llm.ToolCallFunction{
			Name:      name,
			Arguments: `{"path":"` + path + `","content":"x"}`,
		}}
	}
	if _, ok := guardToolCall(mk("write_file", "life/tmp/inspect_audio.js"), box, brief, false, nil); !ok {
		t.Fatal("辅助分析脚本应允许写入")
	}
	if _, ok := guardToolCall(mk("write_file", "life/notes/音频素材清单-第二版.md"), box, brief, false, nil); !ok {
		t.Fatal("沙箱里的第二个文档不再按任务拦")
	}
}

// 统一办公唯一的终端限制：危险命令与越界路径。
func TestGuardRunCommand(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	mk := func(command string) llm.ToolCall {
		return llm.ToolCall{Function: llm.ToolCallFunction{
			Name:      "run_command",
			Arguments: `{"command":` + strconv.Quote(command) + `}`,
		}}
	}
	if msg, ok := guardToolCall(mk("node --test"), box, TaskBrief{}, false, nil); !ok {
		t.Fatalf("普通命令应放行: %s", msg)
	}
	for _, cmd := range []string{"rm -rf /", "shutdown /s", "cd .. && dir", "cat C:\\Windows\\win.ini"} {
		if _, ok := guardToolCall(mk(cmd), box, TaskBrief{}, false, nil); ok {
			t.Fatalf("危险命令应拦下: %s", cmd)
		}
	}
}

// 只读诊断任务不该因为目标里出现"框架"这类普通名词就被要求产出文件（任务 #43）。
func TestNeedsArtifactForReadTask(t *testing.T) {
	goal := "把5条失败用例的原因列出来，判断哪些能靠现有权重框架修"
	if needsArtifactFor(goal, TaskBrief{Mode: TaskModeRead}) {
		t.Fatal("只读任务不应要求产出文件")
	}
	if !needsArtifactFor(goal, TaskBrief{Mode: TaskModeWrite, Deliverable: "docs/a.md"}) {
		t.Fatal("写任务有交付物时应要求产出文件")
	}
}

// 项目自动测试只应约束改了源码的任务；写文档/测试脚本时历史失败不该拖累本任务（#48）。
func TestProjectSourceChanged(t *testing.T) {
	if projectSourceChanged(map[string]bool{
		"tests/repro_singleton.js": true,
		"FEATURES.json":            true,
		"PROGRESS.md":              true,
		"HANDOFF.md":               true,
		"docs/a.md":                true,
	}) {
		t.Fatal("只写测试/文档/管理文件时不算改了源码")
	}
	if !projectSourceChanged(map[string]bool{
		"src/emotion_weight.js": true,
	}) {
		t.Fatal("改 src 下的源码应算改了源码")
	}
	// 名字像测试的源码文件不算（src/test_xxx.js 是测试，不是被测代码）。
	if projectSourceChanged(map[string]bool{"src/test_emotion_weight.js": true}) {
		t.Fatal("src 下的 test_*.js 应视为测试文件")
	}
}

// 失败用例没有断言消息时，要提示补期望/实际，否则模型不知道哪条断言挂了（#62/#63/#64）。
func TestEmptyAssertFailHint(t *testing.T) {
	out := "FAIL test_whitelist_fail_demote_immediate: \n报告: 18/19 通过"
	if hint := emptyAssertFailHint(out); !strings.Contains(hint, "期望") {
		t.Fatalf("空断言失败应给出补消息提示，got %q", hint)
	}
	if hint := emptyAssertFailHint("FAIL test_x: expected 1 got 2"); hint != "" {
		t.Fatalf("有断言消息时不应再加提示，got %q", hint)
	}
}

// cardProvider 只返回一张固定结果卡；用来验证强制收尾能把
// verdict / missing / next_hint 和"预算用完"的提示都带上。
type cardProvider struct {
	content    string
	lastPrompt string
}

func (c *cardProvider) Chat(_ []llm.ChatMessage) (string, error) { return c.content, nil }

func (c *cardProvider) ChatEx(messages []llm.ChatMessage) (*llm.ChatResponse, error) {
	for _, m := range messages {
		if m.Role == "user" {
			c.lastPrompt = m.Content
		}
	}
	return &llm.ChatResponse{Content: c.content, PromptTokens: 120, CompletionTokens: 40}, nil
}

// 复验轮次里，交付物早在前几轮就写好了；模型跑完测试交 done，不能再被"本段没重写"改判。
func TestVerificationRoundKeepsDoneForExistingDeliverables(t *testing.T) {
	dir := t.TempDir()
	box := NewSandbox(dir, 10, true)
	old := time.Now().Add(-2 * time.Hour)
	for _, name := range []string{"FEATURES.json", "HANDOFF.md"} {
		p, err := box.Resolve(name)
		if err != nil {
			t.Fatal(err)
		}
		content := []byte("old")
		if name == "FEATURES.json" {
			content = []byte(`[]`)
		}
		if err := os.WriteFile(p, content, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	p := &scriptedProvider{steps: []scriptedStep{
		{calls: []llm.ToolCall{{Function: llm.ToolCallFunction{Name: "read_file", Arguments: `{"path":"FEATURES.json"}`}}}},
		{calls: []llm.ToolCall{{Function: llm.ToolCallFunction{Name: "read_file", Arguments: `{"path":"HANDOFF.md"}`}}}},
		{calls: []llm.ToolCall{{Function: llm.ToolCallFunction{Name: "write_file", Arguments: `{"path":"PROGRESS.md","content":"F3 复验通过"}`}}}},
		{calls: []llm.ToolCall{{Function: llm.ToolCallFunction{Name: "submit_result", Arguments: `{"title":"复验","summary":"测试通过","verdict":"done","artifacts":["PROGRESS.md","FEATURES.json","HANDOFF.md"]}`}}}},
	}}
	r := NewWorkRunner(p, box)
	task, err := r.Run(context.Background(), "复验 F3，测试通过就更新 PROGRESS", &RunOptions{
		Brief: &TaskBrief{
			Objective:   "复验 F3，测试通过就更新 PROGRESS",
			Mode:        TaskModeWrite,
			Deliverable: "PROGRESS.md",
			Outputs:     []string{"FEATURES.json", "HANDOFF.md", "PROGRESS.md"},
		},
		PrevArtifacts: []string{"FEATURES.json", "HANDOFF.md"},
		MaxRounds:     10,
		MaxToolCalls:  20,
		BudgetTokens:  60000,
	})
	if err != nil {
		t.Fatalf("Run 失败: %v", err)
	}
	if task.Verdict != "done" {
		t.Fatalf("复验交 done 不该被改判，got %+v", task)
	}
	if len(task.Missing) != 0 {
		t.Fatalf("已有交付物不该出现在 missing: %+v", task.Missing)
	}
}

// 一个任务最多在来源群说一次：反复催人会把同一个任务变成刷屏（#139 三分钟连发三条）。
func TestSendGroupMessageOncePerTask(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	var sent []string
	p := &scriptedProvider{steps: []scriptedStep{
		{calls: []llm.ToolCall{{Function: llm.ToolCallFunction{
			Name: "send_group_message", Arguments: `{"text":"能发一下 yuehua_bubble_sort.js 吗"}`}}}},
		{calls: []llm.ToolCall{{Function: llm.ToolCallFunction{
			Name: "send_group_message", Arguments: `{"text":"急，再发一次 yuehua_bubble_sort.js"}`}}}},
		{calls: []llm.ToolCall{{Function: llm.ToolCallFunction{
			Name: "submit_result", Arguments: `{"title":"等文件","summary":"群友没回","verdict":"blocked","missing":["yuehua_bubble_sort.js"]}`}}}},
	}}
	r := NewWorkRunner(p, box)
	r.SetTextSender(func(group, text string) error {
		sent = append(sent, group+":"+text)
		return nil
	})
	task, err := r.Run(context.Background(), "找群友要 yuehua_bubble_sort.js", &RunOptions{
		Brief:        &TaskBrief{Objective: "找群友要 yuehua_bubble_sort.js", Mode: TaskModeRead},
		GroupID:      "12345",
		MaxRounds:    10,
		MaxToolCalls: 20,
		BudgetTokens: 60000,
	})
	if err != nil {
		t.Fatalf("Run 失败: %v", err)
	}
	if len(sent) != 1 {
		t.Fatalf("同一任务只应真发一条群消息，got %v", sent)
	}
	if task.Verdict != "blocked" {
		t.Fatalf("等不到回复应如实交 blocked，got %+v", task)
	}
}

// 一轮就是一轮：交 partial 也立刻收尾交报告，不在同一个上下文里把模型按回去补活。
// 要不要再开下一轮由愿望推进器按状态/轮次/预算决定。
func TestPartialSubmitEndsRound(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	p := &scriptedProvider{steps: []scriptedStep{
		{calls: []llm.ToolCall{{Function: llm.ToolCallFunction{
			Name: "write_file", Arguments: `{"path":"a.md","content":"x"}`}}}},
		{calls: []llm.ToolCall{{Function: llm.ToolCallFunction{
			Name: "submit_result", Arguments: `{"title":"t","summary":"先写一半","verdict":"partial","missing":["补第246行结论"],"artifacts":["a.md"]}`}}}},
		{calls: []llm.ToolCall{{Function: llm.ToolCallFunction{
			Name: "read_file", Arguments: `{"path":"a.md"}`}}}},
	}}
	r := NewWorkRunner(p, box)
	task, err := r.Run(context.Background(), "写 a.md 并补结论", &RunOptions{
		Brief:        &TaskBrief{Objective: "写 a.md 并补结论", Mode: TaskModeWrite, Deliverable: "a.md", Outputs: []string{"a.md"}},
		MaxRounds:    10,
		MaxToolCalls: 20,
		BudgetTokens: 60000,
	})
	if err != nil {
		t.Fatalf("Run 失败: %v", err)
	}
	if task.Verdict != "partial" || task.Summary != "先写一半" {
		t.Fatalf("partial 应原样收尾交报告，got %+v", task)
	}
	if len(task.Missing) != 1 || task.Missing[0] != "补第246行结论" {
		t.Fatalf("缺项应保留在结果卡里: %+v", task.Missing)
	}
	if p.i > 2 {
		t.Fatalf("提交后不该继续跑第 3 步，实际用了 %d 步", p.i)
	}
}

// 同一个愿望的两次任务共用一条会话：第二次的请求里历史在前、新目标在最后，
// 就像上一件活做完、用户在同一条会话里又发了一句话。
func TestWishThreadContinuesInSameSession(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	p := &scriptedProvider{steps: []scriptedStep{
		{calls: []llm.ToolCall{{Function: llm.ToolCallFunction{
			Name: "write_file", Arguments: `{"path":"a.md","content":"第一版"}`}}}},
		{calls: []llm.ToolCall{{Function: llm.ToolCallFunction{
			Name: "submit_result", Arguments: `{"title":"第一件","summary":"写完了","verdict":"done","artifacts":["a.md"]}`}}}},
		{calls: []llm.ToolCall{{Function: llm.ToolCallFunction{
			Name: "read_file", Arguments: `{"path":"a.md"}`}}}},
		{calls: []llm.ToolCall{{Function: llm.ToolCallFunction{
			Name: "submit_result", Arguments: `{"title":"第二件","summary":"看过了","verdict":"done","artifacts":["a.md"]}`}}}},
	}}
	r := NewWorkRunner(p, box)
	run := func(taskID int64, objective string) {
		if _, err := r.Run(context.Background(), objective, &RunOptions{
			Brief:         &TaskBrief{Objective: objective, Mode: TaskModeWrite, Deliverable: "a.md", Outputs: []string{"a.md"}},
			TaskID:        taskID,
			ThreadKey:     "wish-9",
			NewThreadTask: true,
			MaxRounds:     6,
			MaxToolCalls:  10,
			BudgetTokens:  60000,
		}); err != nil {
			t.Fatalf("第 %d 次 Run 失败: %v", taskID, err)
		}
	}
	run(701, "先写一版 a.md")
	p.mu.Lock()
	p.history = nil
	p.mu.Unlock()
	run(702, "接着把 a.md 看一遍")

	threadPath := harnessSessionPath(box, 702, "wish-9")
	if _, err := os.Stat(threadPath); err != nil {
		t.Fatalf("同一个愿望应写进同一条会话日志: %v", err)
	}
	if _, err := os.Stat(harnessSessionPath(box, 701, "")); !os.IsNotExist(err) {
		t.Fatal("用了线程会话就不该再按任务另开一条")
	}
	p.mu.Lock()
	secondFirst := p.history[0]
	p.mu.Unlock()
	if len(secondFirst) < 3 {
		t.Fatalf("第二次任务应带上第一次的历史，实际只有 %d 条消息", len(secondFirst))
	}
	if secondFirst[0].Role != "system" {
		t.Fatalf("第一条应是 system: %+v", secondFirst[0].Role)
	}
	var hasTool bool
	for _, m := range secondFirst {
		if m.Role == "tool" {
			hasTool = true
		}
	}
	if !hasTool {
		t.Fatal("同一条会话的第二次任务应回放上一次的工具记录")
	}
	last := secondFirst[len(secondFirst)-1]
	if last.Role != "user" || !strings.Contains(last.Content, "接着把 a.md 看一遍") {
		t.Fatalf("这次的目标应是最后一条用户消息，实际 %q（role=%s）", last.Content, last.Role)
	}
}

func TestHarnessSessionPathSharesThread(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	a := harnessSessionPath(box, 1, "wish-9")
	b := harnessSessionPath(box, 2, "wish-9")
	if a == "" || a != b {
		t.Fatalf("同一愿望的不同任务应共用一条会话: %q vs %q", a, b)
	}
	if !strings.HasSuffix(a, "session-wish-9.jsonl") {
		t.Fatalf("线程会话文件名不对: %q", a)
	}
	if c := harnessSessionPath(box, 3, ""); c == a {
		t.Fatalf("没有线程的任务应单独一条会话: %q", c)
	}
}

func TestForceResultCardKeepsVerdictAndMissing(t *testing.T) {
	p := &cardProvider{content: `{"title":"只读定位","summary":"失败点在 test 第 246 行","verdict":"partial","missing":["确认 demote 是否清掉失败标记"],"next_hint":"补一个不会随 demote 清掉的失败标记"}`}
	r := &WorkRunner{llm: p}
	plan := TaskPlan{Items: []PlanItem{{Text: "读测试用例", Status: "pending"}}}
	card, used := r.forceResultCard(TaskBrief{Objective: "定位失败原因"}, plan,
		[]string{"read_file: 测试 235-247 行"}, "", map[string]bool{"tmp/dbg.js": true}, true)
	if card == nil {
		t.Fatal("强制收尾应解析出结果卡")
	}
	if card.Verdict != "partial" {
		t.Fatalf("verdict 应保留，got %q", card.Verdict)
	}
	if len(card.Missing) == 0 || !strings.Contains(card.Missing[0], "demote") {
		t.Fatalf("missing 应保留，got %+v", card.Missing)
	}
	if card.NextHint == "" {
		t.Fatal("next_hint 应保留")
	}
	if used != 160 {
		t.Fatalf("收尾 token 应计入，got %d", used)
	}
	if !strings.Contains(p.lastPrompt, "预算已经用完") {
		t.Fatalf("预算耗尽时收尾提示应写明原因，got %q", p.lastPrompt)
	}
}

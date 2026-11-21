package psyche

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// blocked/failed 不能算"读过"：否则群文件链接一次失败就被标 opened，后面再也找不到。
func TestTaskVerdictSucceeded(t *testing.T) {
	cases := map[string]bool{
		"":        true,
		"done":    true,
		"opened":  true,
		"blocked": false,
		"failed":  false,
		"partial": false,
	}
	for verdict, want := range cases {
		if got := taskVerdictSucceeded(verdict); got != want {
			t.Fatalf("taskVerdictSucceeded(%q)=%v，期望 %v", verdict, got, want)
		}
	}
}

func TestTaskUsageStoresPromptAndCacheTokens(t *testing.T) {
	st := newTestStore(t, true)
	id, err := st.CreateTask(&WorkTask{
		Origin: TaskOriginPsyche, Goal: "看看缓存", Status: TaskQueued,
		TokensUsed: 1200, PromptTokens: 8000, CacheHitTokens: 6000, BudgetTokens: 20000,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.TaskByID(id)
	if err != nil || got == nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	if got.PromptTokens != 8000 || got.CacheHitTokens != 6000 {
		t.Fatalf("用量字段没存住: prompt=%d cache=%d", got.PromptTokens, got.CacheHitTokens)
	}

	// 续段累加后要能整行写回，列表接口也要带出来。
	got.PromptTokens += 2000
	got.CacheHitTokens += 1000
	if err := st.UpdateTask(got); err != nil {
		t.Fatal(err)
	}
	list, err := st.Tasks("", 5)
	if err != nil || len(list) == 0 {
		t.Fatalf("列任务失败: %v", err)
	}
	if list[0].PromptTokens != 10000 || list[0].CacheHitTokens != 7000 {
		t.Fatalf("列表里的用量不对: prompt=%d cache=%d", list[0].PromptTokens, list[0].CacheHitTokens)
	}
}

// 续段时两段用量要相加，不能只留最后一段。
func TestAddSegmentUsageAccumulates(t *testing.T) {
	task := &WorkTask{}
	addSegmentUsage(task, &LifeTask{PromptTokens: 100, CacheHitTokens: 70})
	addSegmentUsage(task, &LifeTask{PromptTokens: 50, CacheHitTokens: 20})
	if task.PromptTokens != 150 || task.CacheHitTokens != 90 {
		t.Fatalf("续段用量应累加，got prompt=%d cache=%d", task.PromptTokens, task.CacheHitTokens)
	}
}

func TestLatestUnfinishedTaskByGroup(t *testing.T) {
	st := newTestStore(t, true)
	mk := func(group, status string) int64 {
		id, err := st.CreateTask(&WorkTask{
			Origin:      TaskOriginChat,
			SourceGroup: group,
			Goal:        "做点东西",
			Status:      status,
		})
		if err != nil {
			t.Fatalf("创建任务失败: %v", err)
		}
		return id
	}
	mk("111", TaskDone)
	first := mk("111", TaskFailed)
	second := mk("111", TaskInterrupted)
	mk("222", TaskFailed)

	id, err := st.LatestUnfinishedTaskID("111")
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if id != second {
		t.Fatalf("应该拿到本群最近一件没做完的任务 #%d，实际 #%d（旧任务 #%d 不该被选中）", second, id, first)
	}
	if id, err := st.LatestUnfinishedTaskID("333"); err != nil || id != 0 {
		t.Fatalf("没有未完成任务时应返回 0: id=%d err=%v", id, err)
	}
}

func TestTaskStoreLifecycle(t *testing.T) {
	st := newTestStore(t, true)

	id, err := st.CreateTask(&WorkTask{
		Origin:      TaskOriginChat,
		SourceGroup: "123456",
		Requester:   "群友",
		Goal:        "整理下载的压缩包",
		Status:      TaskQueued,
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	if id <= 0 {
		t.Fatalf("任务 id 应该 > 0，实际 %d", id)
	}

	got, err := st.TaskByID(id)
	if err != nil || got == nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	if got.Status != TaskQueued || got.Origin != TaskOriginChat || got.SourceGroup != "123456" {
		t.Fatalf("任务字段不对: %+v", got)
	}

	// 模拟 worker 开始跑
	got.Status = TaskRunning
	got.StartedAt = nowUnix()
	if err := st.UpdateTask(got); err != nil {
		t.Fatalf("更新任务失败: %v", err)
	}

	// 重启恢复：running 应变 interrupted，且 queued 任务被重新排出来。
	if _, err := st.CreateTask(&WorkTask{Origin: TaskOriginPsyche, Goal: "写笔记", Status: TaskQueued}); err != nil {
		t.Fatalf("创建第二个任务失败: %v", err)
	}
	ids, err := st.RecoverTasks()
	if err != nil {
		t.Fatalf("恢复任务失败: %v", err)
	}
	if len(ids) != 1 {
		t.Fatalf("应该只捞到 1 条 queued，实际 %d", len(ids))
	}
	after, err := st.TaskByID(id)
	if err != nil || after == nil {
		t.Fatalf("恢复后读取失败: %v", err)
	}
	if after.Status != TaskInterrupted {
		t.Fatalf("running 应该被标成 interrupted，实际 %s", after.Status)
	}
}

func TestDeleteTaskRemovesWorkspace(t *testing.T) {
	st := newTestStore(t, true)
	id, err := st.CreateTask(&WorkTask{Origin: TaskOriginChat, Goal: "写个脚本", Status: TaskDone})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	box := NewSandbox(t.TempDir(), 10, true)
	rel := filepath.ToSlash(filepath.Join(filepath.FromSlash(dirOfficeTasks), itoa(id), "a.js"))
	if _, _, err := box.WriteText(rel, "print(1)", false); err != nil {
		t.Fatalf("写工作区文件失败: %v", err)
	}
	abs, err := box.Resolve(rel)
	if err != nil {
		t.Fatalf("解析工作区路径失败: %v", err)
	}

	w := &Watcher{store: st, lifeSandbox: box}
	if err := w.DeleteTask(id); err != nil {
		t.Fatalf("删除任务失败: %v", err)
	}
	if got, _ := st.TaskByID(id); got != nil {
		t.Fatalf("任务记录应该被删掉: %+v", got)
	}
	if _, err := os.Stat(abs); !os.IsNotExist(err) {
		t.Fatalf("工作区文件应该被删掉: %v", err)
	}
}

func TestDeleteAutonomousTaskKeepsLifeFiles(t *testing.T) {
	st := newTestStore(t, true)
	id, err := st.CreateTask(&WorkTask{Origin: TaskOriginPsyche, Goal: "写点自己的笔记", Status: TaskDone})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	box := NewSandbox(t.TempDir(), 10, true)
	if _, _, err := box.WriteText("life/notes/own.md", "自己的东西", false); err != nil {
		t.Fatalf("写笔记失败: %v", err)
	}

	w := &Watcher{store: st, lifeSandbox: box}
	if err := w.DeleteTask(id); err != nil {
		t.Fatalf("删除任务失败: %v", err)
	}
	if got, _ := st.TaskByID(id); got != nil {
		t.Fatalf("任务记录应该被删掉: %+v", got)
	}
	if _, err := box.Resolve("life/notes/own.md"); err != nil {
		t.Fatalf("生活产物不该被删: %v", err)
	}
	if _, err := os.Stat(filepath.Join(box.NotesDir(), "own.md")); err != nil {
		t.Fatalf("生活产物文件应该还在: %v", err)
	}
}

func itoa(v int64) string {
	return strconv.FormatInt(v, 10)
}

func TestAppendTaskStep(t *testing.T) {
	st := newTestStore(t, true)
	id, err := st.CreateTask(&WorkTask{Origin: TaskOriginPsyche, Goal: "看看包里有什么", Status: TaskRunning})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	for i := 0; i < 3; i++ {
		if err := st.AppendTaskStep(id, StepRecord{Index: i + 1, Tool: "list_files", OK: true}); err != nil {
			t.Fatalf("追加步骤失败: %v", err)
		}
	}
	got, err := st.TaskByID(id)
	if err != nil || got == nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	if got.StepNo != 3 {
		t.Fatalf("step_no 应该是 3，实际 %d", got.StepNo)
	}
	if got.Steps == "" {
		t.Fatal("steps 台账不应该为空")
	}
}

// 删掉一条属于愿望的任务，等于这件事不做了：愿望必须一起暂停，
// 否则推进器下一跳会原样再开一轮（"删了还在"）。
func TestDeleteTaskPausesLinkedWish(t *testing.T) {
	st := newTestStore(t, true)
	wid, err := st.AddWish(Wish{Title: "周末和爸爸的双人局策划", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st, filesEnabled: true, workRunner: &WorkRunner{}, taskCh: make(chan int64, 1)}
	id, err := w.EnqueueTask(TaskSpec{
		Origin: TaskOriginPsyche,
		Goal:   "周末和爸爸的双人局策划",
		Brief: TaskBrief{
			Objective:   "周末和爸爸的双人局策划",
			Mode:        TaskModeWrite,
			Deliverable: "life/notes/09-执行方案.md",
			DoneWhen:    []string{"life/notes/09-执行方案.md 存在"},
		},
		WishID: wid,
		Auto:   true,
	})
	if err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	if err := w.DeleteTask(id); err != nil {
		t.Fatalf("删除任务失败: %v", err)
	}
	got, err := st.WishByID(wid)
	if err != nil || got == nil {
		t.Fatalf("读回愿望失败: %v", err)
	}
	if got.Status != "paused" {
		t.Fatalf("删除任务后愿望应暂停，got %s", got.Status)
	}
}

// 任务失败要把"卡在哪"写回愿望；否则思考时自报的"已跑通"会一直留在愿望里。
func TestFailedTaskWritesBackWishProgress(t *testing.T) {
	st := newTestStore(t, true)
	id, err := st.AddWish(Wish{Title: "把白名单用例修到绿"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateWish(id, "active", "已按清单跑通并落到测试文件"); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}
	w.updateWishFromTask(&WorkTask{ID: 70, WishID: id}, nil, errors.New("这次没有修改测试文件（文件本来就在）"))
	got, err := st.WishByID(id)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Progress, "卡在：") || !strings.Contains(got.Progress, "没有修改") {
		t.Fatalf("失败应把卡点写回愿望，got %q", got.Progress)
	}
}

// 只读任务的成功不能清掉写文件的失败冷却，失败也不能把写文件冷却拖长。
func TestTaskActActivitySeparatesReadTasks(t *testing.T) {
	if got := taskActActivity(&WorkTask{Brief: `{"mode":"read"}`}); got != "file_read" {
		t.Fatalf("只读任务应记到 file_read，got %q", got)
	}
	if got := taskActActivity(&WorkTask{Brief: `{"mode":"write","deliverable":"life/notes/a.md"}`}); got != "file" {
		t.Fatalf("写任务应记到 file，got %q", got)
	}
	st := newTestStore(t, true)
	now := time.Now().Unix()
	if _, err := st.InsertAct(Act{TS: now, Activity: "file", OK: false, Error: "验收失败"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertAct(Act{TS: now + 1, Activity: "file_read", OK: true}); err != nil {
		t.Fatal(err)
	}
	streak, _, err := st.FailureStreak("file", 10)
	if err != nil || streak != 1 {
		t.Fatalf("只读任务不该清零写文件失败计数: streak=%d err=%v", streak, err)
	}
}

// 愿望已经 pause 时，迟到的任务结果只能更新进度，不能把它重新激活。
func TestTaskResultDoesNotReactivatePausedWish(t *testing.T) {
	st := newTestStore(t, true)
	id, err := st.AddWish(Wish{Title: "情感分析Bot项目"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateWish(id, "paused", "暂不推进：先歇一晚"); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}
	w.updateWishFromTask(&WorkTask{WishID: id}, &LifeTask{Verdict: "done", Deliverable: "life/projects/情感分析Bot-6/src/a.js"}, nil)
	got, err := st.WishByID(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "paused" {
		t.Fatalf("pause 后不该被任务结果激活: %+v", got)
	}
	if !strings.Contains(got.Progress, "已写到") {
		t.Fatalf("进度仍应更新: %q", got.Progress)
	}
}

func TestEnqueueWishAdvanceCarriesDoneWhen(t *testing.T) {
	st := newTestStore(t, true)
	wid, err := st.AddWish(Wish{
		Title:     "解包工具",
		Status:    "active",
		Progress:  "能解到一半",
		Direction: "先读完解包逻辑，把剩下的格式补上",
	})
	if err != nil {
		t.Fatal(err)
	}
	wv, err := st.WishByID(wid)
	if err != nil || wv == nil {
		t.Fatalf("读回愿望失败: %v", err)
	}
	// 没有办公执行器时会被"办公未启用"挡住；这里只验证工单本身带上了验收标准和方向，
	// 所以直接看 brief 的构造结果，而不是依赖入队成功。
	brief := wishAdvanceBrief(wv)
	if len(brief.DoneWhen) == 0 {
		t.Fatal("自动推进必须带上可核对的 done_when")
	}
	if !strings.Contains(brief.Why, "解包逻辑") {
		t.Fatalf("自动推进应带上下一轮方向，got %q", brief.Why)
	}
}

func TestEnqueueWishAdvanceUsesExistingProject(t *testing.T) {
	st := newTestStore(t, true)
	wid, err := st.AddWish(Wish{Title: "情感分析Bot项目", Status: "active", Progress: "先读测试文件确认现状"})
	if err != nil {
		t.Fatal(err)
	}
	box := NewSandbox(t.TempDir(), 10, true)
	dir := "life/projects/情感分析Bot-9"
	if err := createProjectAt(box, dir, wid, "", "情感分析Bot项目"); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st, filesEnabled: true, workRunner: &WorkRunner{}, taskCh: make(chan int64, 1), lifeSandbox: box}
	wv, err := st.WishByID(wid)
	if err != nil || wv == nil {
		t.Fatalf("读回愿望失败: %v", err)
	}
	id, err := w.enqueueWishAdvance(wv)
	if err != nil {
		t.Fatalf("推进愿望入队失败: %v", err)
	}
	task, err := st.TaskByID(id)
	if err != nil || task == nil {
		t.Fatalf("读回任务失败: %v", err)
	}
	if got := ParseTaskBrief(task.Brief).ProjectDir; got != dir {
		t.Fatalf("已有项目应直接站进项目里续做，got project_dir=%q", got)
	}
}

func TestShareableArtifactsDropsInternalFiles(t *testing.T) {
	files := []string{
		"office/tasks/96/群相册与动漫插画说明.md",
		"office/tasks/96/HANDOFF.md",
		"life/notes/HANDOFF-94.md",
		"life/projects/demo/PROGRESS.md",
		"life/projects/demo/FEATURES.json",
		"office/tasks/96/tmp/素材.png",
	}
	got := shareableArtifacts(files)
	if len(got) != 1 || got[0] != "office/tasks/96/群相册与动漫插画说明.md" {
		t.Fatalf("内部文件不该跟成品一起发出去，got %+v", got)
	}
}

func TestPrevFailureKeysSkipsLaterSuccess(t *testing.T) {
	steps := []StepRecord{
		{Tool: "run_command", Args: `{"command":"node --test src/t.js"}`, OK: false},
		{Tool: "read_file", Args: `{"path":"src/t.js","start_line":242}`, OK: true},
		{Tool: "run_command", Args: `{"command":"node x.js"}`, OK: false},
		{Tool: "run_command", Args: `{"command":"node x.js"}`, OK: true},
	}
	keys := prevFailureKeys(steps, 6)
	if len(keys) != 1 || !strings.HasPrefix(keys[0], "run_command|") || !strings.Contains(keys[0], "node --test") {
		t.Fatalf("只该记下始终没成功过的 node --test，got %+v", keys)
	}
	failures, reads := prevTriedActions(steps, 5, 6)
	if len(failures) != 1 || !strings.Contains(failures[0], "node --test") {
		t.Fatalf("失败动作清单不对: %+v", failures)
	}
	if len(reads) != 1 || !strings.Contains(reads[0], "242") {
		t.Fatalf("已读内容清单不对: %+v", reads)
	}
	if !prevFailureMatch("run_command", `{"command":"node --test src/t.js"}`, keys) {
		t.Fatal("同样的失败命令应被拦住")
	}
	if prevFailureMatch("run_command", `{"command":"node --test src/other.js"}`, keys) {
		t.Fatal("换了目标的命令不该被误伤")
	}
}

func TestGoalSimilarityCatchesRewrittenSameTask(t *testing.T) {
	a := "继续上次只读定位：从 test_emotion_weight.js 第242行往下读完白名单降级用例的全部断言，理清这条用例期望的输入、行为和断言点，输出简短结论：哪几行是关键断言、当前实现可能差在哪。只读不改代码。"
	b := "只读定位：完整阅读 test_emotion_weight.js 第242-246行，逐条记录每个断言的准确行号与语义，重点核对第246行断言：降级后再次调用 calc_weights 应返回 full-pipeline。对照现有实现说明失败计数或立即降级路径为什么没生效，把结论整理成简洁的只读笔记。不改任何代码。"
	if got := goalSimilarity(a, b); got < 0.4 {
		t.Fatalf("换个说法重开的同一件活应该被判相似，got %.3f", got)
	}
	if got := goalSimilarity(a, "给群相册截图写一份说明文档并发到群里"); got >= 0.4 {
		t.Fatalf("不相干的任务不该被误判，got %.3f", got)
	}
}

func TestEnqueueTaskRejectsDuplicateChatCommission(t *testing.T) {
	st := newTestStore(t, true)
	goal := "把群相册截图整理成一份说明文档，发到养猪场"
	if _, err := st.CreateTask(&WorkTask{
		Origin: TaskOriginChat, SourceGroup: "g1", Goal: goal, Title: "说明文档", Status: TaskQueued,
	}); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st, filesEnabled: true, workRunner: &WorkRunner{}, taskCh: make(chan int64, 4)}
	_, err := w.EnqueueTask(TaskSpec{
		Origin:      TaskOriginChat,
		SourceGroup: "g1",
		Goal:        goal,
		Brief:       TaskBrief{Objective: goal},
	})
	if err == nil || !strings.Contains(err.Error(), "已经在做") {
		t.Fatalf("同群重复委托应被挡住，got err=%v", err)
	}
	// 另一个群的同样请求仍可入队：群之间互相独立。
	if _, err := w.EnqueueTask(TaskSpec{
		Origin:      TaskOriginChat,
		SourceGroup: "g2",
		Goal:        goal,
		Brief:       TaskBrief{Objective: goal},
	}); err != nil {
		t.Fatalf("不同群不该互相影响: %v", err)
	}
}

// 额度不够时任务必须留在排队里等重置，而不是落成 interrupted 永久卡住（#99）。
func TestBudgetStarvedTaskStaysQueued(t *testing.T) {
	st := newTestStore(t, true)
	id, err := st.CreateTask(&WorkTask{
		Origin: TaskOriginChat, SourceGroup: "g1", Goal: "整理链接资料", Status: TaskQueued,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RecordUsage("task", 5000); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st, dailyTokenBudget: 1000}
	w.executeTask(id)
	got, err := st.TaskByID(id)
	if err != nil || got == nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	if got.Status != TaskQueued {
		t.Fatalf("额度不够应退回排队，实际 %s", got.Status)
	}
	if !strings.Contains(got.LastError, "额度") {
		t.Fatalf("应留下额度不足的原因，实际 %q", got.LastError)
	}
}

// 单件活的预算是整件共用的：前面几段花掉的要从同一个池子里扣，
// 不能每段重新领一份（#94/#97 就是这样跑出 6 段 40 万 token）。
func TestTaskBudgetIsSharedAcrossSegments(t *testing.T) {
	st := newTestStore(t, true)
	id, err := st.CreateTask(&WorkTask{
		Origin: TaskOriginChat, SourceGroup: "g1", Goal: "只读定位",
		Status: TaskQueued, BudgetTokens: 20000, TokensUsed: 18000,
	})
	if err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}
	w.executeTask(id)
	got, err := st.TaskByID(id)
	if err != nil || got == nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	if got.Status != TaskInterrupted {
		t.Fatalf("预算用光应停下待续，实际 %s", got.Status)
	}
	if !strings.Contains(got.LastError, "预算用完") {
		t.Fatalf("应写明是单任务预算用完，实际 %q", got.LastError)
	}
	if got.Attempts != 0 {
		t.Fatalf("预算不够时不该开始新一段，attempts=%d", got.Attempts)
	}
}

// 1.5 倍余量只作用于"这一段可用额"，不能写回整件活的预算：
// 进程在 attempts++ 之前被重启时，写回会导致每次开机再放大一次。
func TestTaskBudgetNotInflatedOnRestart(t *testing.T) {
	st := newTestStore(t, true)
	id, err := st.CreateTask(&WorkTask{
		Origin: TaskOriginChat, SourceGroup: "g1", Goal: "写文件",
		Status: TaskQueued, BudgetTokens: 20000,
		Brief: `{"objective":"写文件","mode":"write","deliverable":"a.md"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st} // 没配 runner：执行器会在开跑时返回"办公未启用"
	w.executeTask(id)
	got, err := st.TaskByID(id)
	if err != nil || got == nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	if got.BudgetTokens != 20000 {
		t.Fatalf("整件活的池子不应被 1.5 倍改写，实际 %d", got.BudgetTokens)
	}
}

func TestSearchTasksByKeyword(t *testing.T) {
	st := newTestStore(t, true)
	if _, err := st.CreateTask(&WorkTask{
		Origin: TaskOriginPsyche, Goal: "把希尔薇魔改包装不上修好", Title: "修包",
		Status: TaskDone, Verdict: `{"verdict":"done","summary":"资源表改掉之后能装了"}`,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTask(&WorkTask{Origin: TaskOriginChat, Goal: "统计绘画次数", Status: TaskDone}); err != nil {
		t.Fatal(err)
	}
	list, err := st.SearchTasks("修包", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || !strings.Contains(list[0].Goal, "希尔薇") {
		t.Fatalf("应只命中修包那一条: %+v", list)
	}
	if _, err := st.SearchTasks("  ", 10); err == nil {
		t.Fatal("空关键词应拒绝")
	}
}

package psyche

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/platform"
)

// 这条测试真实调用配置里的模型，默认跳过；设置 YARAFLOW_LIVE_E2E=1 才跑。
// 它用内存库 + 临时家目录，不碰 data/yaraflow.db，也不会把任务塞进真实队列。
//
//	$env:YARAFLOW_LIVE_E2E="1"
//	go test ./internal/psyche -run TestLivePsycheOfficeChain -count=1 -v -timeout 45m
func TestLivePsycheOfficeChain(t *testing.T) {
	if os.Getenv("YARAFLOW_LIVE_E2E") != "1" {
		t.Skip("真实模型端到端测试：设置 YARAFLOW_LIVE_E2E=1 才运行")
	}

	repoRoot := findRepoRoot(t)
	appWorkDir := filepath.Dir(repoRoot) // 真实进程的工作目录（local_data 在这里）
	realHome := filepath.Join(repoRoot, "data", "agent_home")
	if _, err := os.Stat(filepath.Join(appWorkDir, "local_data", "lunar_config.json")); err != nil {
		t.Skipf("找不到真实模型配置：%v", err)
	}
	if _, err := os.Stat(realHome); err != nil {
		t.Skipf("找不到真实 agent_home：%v", err)
	}

	restoreLLM := loadRealLLMConfig(t, repoRoot, appWorkDir)
	defer restoreLLM()
	// 样本任务要在 338 行测试文件里定位并改断言，真实默认 60k（写任务 ×1.5=90k）一段只够读到一半。
	// 测试里把基础预算调到 80k（写任务实际 120k），让这条真实样本有机会跑完整条链路；
	// 它用于验证"失败也能完整回写"，正常交付由下面的自检任务验证。
	oldBudget := config.AppConfig.Psyche.OfficeTaskBudget
	config.AppConfig.Psyche.OfficeTaskBudget = 80000
	defer func() { config.AppConfig.Psyche.OfficeTaskBudget = oldBudget }()
	officeProvider := llm.NewRandomModelProvider("office")
	if officeProvider == nil || !llm.HasTaskModels("office") {
		t.Skip("配置里没有 office 模型池")
	}
	omniProvider := llm.NewRandomModelProvider("omni")

	home := t.TempDir()
	box := NewSandbox(home, 50, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	copyTree(t, filepath.Join(realHome, "life", "notes"), filepath.Join(home, "life", "notes"))
	copyTree(t, filepath.Join(realHome, "life", "projects", "情感分析Bot-6"),
		filepath.Join(home, "life", "projects", "情感分析Bot-6"))

	st := newTestStore(t, true)
	if err := st.SaveDrives(1.0, 1.0, 1.0, 0.1, 0.5, time.Now().Unix(), false, 0); err != nil {
		t.Fatal(err)
	}
	w := NewWatcher(st, config.PsycheBilibiliConfig{}, officeProvider, nil)
	w.SetWorkRunner(NewWorkRunner(officeProvider, box), box)
	w.filesEnabled = true
	w.autoIntervalSec = 1800
	// 真实配置里每日额度是 200 万；测试不加载完整 AppConfig，这里对齐，避免第二个任务被"今日额度不够"拦住。
	w.dailyTokenBudget = 2_000_000
	w.StartTaskWorker()

	var spoken, sentFiles []string
	w.SetSpeaker(func(groupID, text string) error {
		spoken = append(spoken, groupID+": "+text)
		return nil
	})
	w.SetFileSender(func(groupID, filePath, fileName string) error {
		sentFiles = append(sentFiles, groupID+": "+filePath)
		return nil
	})
	// 让 groupForTarget 有一个来源群，交付回调才会真的被调用。
	w.recordRecent(platform.Message{
		GroupID: "live_e2e_group", SenderID: "tester", SenderName: "测试", Content: "看看情感分析Bot的进度",
	})

	wishID, err := st.AddWish(Wish{
		Title:         "情感分析Bot项目（指南 + 权重原型）",
		Detail:        "把 test_whitelist_fail_demote_immediate 修到绿，并更新测试报告",
		DoneCondition: "test_whitelist_fail_demote_immediate 通过",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 样本来自心灵自己触发的最后一个任务 #68（手动触发的 #69 不算）。
	sample := TaskBrief{
		Objective:   "按 life/notes/HANDOFF-65.md 里的改写清单，对 life/projects/情感分析Bot-6/src/test_emotion_weight.js 做最小改动：只补缺失的 import 和清单里列出的那一处改写，然后运行该测试文件，目标是 test_whitelist_fail_demote_immediate 转绿。只动这一个用例相关的内容，别的失败先不管。",
		Why:         "连着两次空手失败，定位已经做完了，趁状态好直接落地转绿。",
		Deliverable: "life/projects/情感分析Bot-6/src/test_emotion_weight.js",
		Outputs:     []string{"life/projects/情感分析Bot-6/src/test_emotion_weight.js"},
		Inputs: []string{
			"life/notes/HANDOFF-65.md",
			"life/notes/HANDOFF-58.md",
			"life/projects/情感分析Bot-6/src/test_emotion_weight.js",
		},
		DoneWhen: []string{
			"test_emotion_weight.js 已按清单实际修改（import 补齐）",
			"运行测试后 test_whitelist_fail_demote_immediate 通过",
		},
		WishID: wishID,
		Mode:   TaskModeWrite,
	}

	id := runTaskViaPsyche(t, w, st, wishID, sample, false)
	task := dumpTaskTrace(t, st, id, "样本任务（心灵自主派单）")

	// 传递链：无论内容成败，任务、步骤、审计、念头、愿望写回都必须成立。
	assertChain(t, st, id, task, wishID)

	// 下一轮思考：用真实 omni 模型跑一次，记录它实际看到的 prompt。
	nextThinkPrompt := runNextThink(t, w, st, omniProvider)
	assertPromptSeesTask(t, nextThinkPrompt, task)

	// 交付自检：同一愿望项目下写一个确定能完成的小文件，验证"做完+present+发群"。
	probeWish, err := st.AddWish(Wish{
		Title:         "办公链路自检",
		Detail:        "确认心灵派单 → 办公执行 → 交付回写整条链路",
		DoneCondition: "自检记录文件存在且内容完整",
	})
	if err != nil {
		t.Fatal(err)
	}
	probe := TaskBrief{
		Objective:   "在 life/projects/情感分析Bot-6/docs/e2e_chain_probe.md 写一份链路自检记录：标题写『办公链路自检』，正文写三行，分别说明心灵派单、办公执行、结果回写。写完读回来确认，然后调用 present 登记这个文件。",
		Why:         "验证办公能正常做完并交付，而不是只读不写。",
		Deliverable: "life/projects/情感分析Bot-6/docs/e2e_chain_probe.md",
		Outputs:     []string{"life/projects/情感分析Bot-6/docs/e2e_chain_probe.md"},
		DoneWhen:    []string{"文件存在且非空", "内容包含『办公链路自检』"},
		WishID:      probeWish,
		Mode:        TaskModeWrite,
	}
	probeID := runTaskViaPsyche(t, w, st, probeWish, probe, false)
	probeTask := dumpTaskTrace(t, st, probeID, "交付自检任务")
	assertChain(t, st, probeID, probeTask, probeWish)

	if probeTask.Status != TaskDone {
		t.Fatalf("交付自检任务应做完，实际 %s：%s", probeTask.Status, probeTask.LastError)
	}
	abs, err := box.Resolve(probe.Deliverable)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(abs)
	if err != nil || !strings.Contains(string(data), "办公链路自检") {
		t.Fatalf("交付文件没有写对：err=%v content=%q", err, truncateRunes(string(data), 300))
	}
	if len(sentFiles) == 0 {
		t.Fatalf("交付自检任务没有把文件发出去（speak=%v files=%v artifacts=%v)", spoken, sentFiles, probeTask.Artifacts)
	}
	t.Logf("交付回调：spoken=%v files=%v", spoken, sentFiles)

	// 自检任务完成后的下一轮思考也要看到"弄完了"的结果。
	probePrompt := runNextThink(t, w, st, omniProvider)
	assertPromptSeesTask(t, probePrompt, probeTask)

	t.Logf("真实数据库未被使用：本次 store 是 :memory:，家目录是 %s", home)
}

// runTaskViaPsyche 从心灵侧入队入口派任务，等办公跑完，返回任务号。
// 思考里的 task 只做一次性小事、不再挂愿望；这里直接走入队入口验证完整链路。
func runTaskViaPsyche(t *testing.T, w *Watcher, st *Store, wishID int64, b TaskBrief, _ bool) int64 {
	t.Helper()
	before, _ := st.Tasks("", 200)
	beforeIDs := map[int64]bool{}
	for _, x := range before {
		beforeIDs[x.ID] = true
	}
	if _, err := w.EnqueueTask(TaskSpec{
		Origin: TaskOriginPsyche, Goal: b.Objective, Brief: b, WishID: wishID, Auto: true,
	}); err != nil {
		t.Fatalf("心灵派单失败: %v", err)
	}

	// 动作层是异步入队；等到出现新任务号。
	var id int64
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		list, _ := st.Tasks("", 200)
		for _, x := range list {
			if !beforeIDs[x.ID] {
				id = x.ID
				break
			}
		}
		if id > 0 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if id == 0 {
		t.Fatal("心灵动作没有创建任务（可能被守卫挡住，看测试日志里的 [心灵] 办公任务入队失败）")
	}

	deadline = time.Now().Add(30 * time.Minute)
	lastStep := -1
	for time.Now().Before(deadline) {
		x, err := st.TaskByID(id)
		if err != nil {
			t.Fatalf("读任务 #%d 失败: %v", id, err)
		}
		if x.StepNo != lastStep {
			lastStep = x.StepNo
			t.Logf("任务 #%d 状态=%s 步骤=%d token=%d", id, x.Status, x.StepNo, x.TokensUsed)
		}
		switch x.Status {
		case TaskDone, TaskFailed, TaskInterrupted, TaskAbandoned:
			return id
		}
		time.Sleep(2 * time.Second)
	}
	t.Fatalf("任务 #%d 超时未结束", id)
	return 0
}

func dumpTaskTrace(t *testing.T, st *Store, id int64, label string) *WorkTask {
	t.Helper()
	task, err := st.TaskByID(id)
	if err != nil || task == nil {
		t.Fatalf("%s：读任务 #%d 失败: %v", label, id, err)
	}
	t.Logf("===== %s：任务 #%d =====", label, id)
	t.Logf("origin=%s wish=%d status=%s step_no=%d tokens=%d/%d failure=%s",
		task.Origin, task.WishID, task.Status, task.StepNo, task.TokensUsed, task.BudgetTokens, task.FailureCode)
	if task.LastError != "" {
		t.Logf("last_error=%s", task.LastError)
	}
	var steps []StepRecord
	if err := json.Unmarshal([]byte(task.Steps), &steps); err != nil {
		t.Logf("steps 解析失败: %v raw=%s", err, truncateRunes(task.Steps, 300))
	}
	for _, s := range steps {
		t.Logf("  step %d %s ok=%v new=%v %s → %s", s.Index, s.Tool, s.OK, s.Progress,
			truncateRunes(s.Args, 160), truncateRunes(s.Output, 240))
	}
	var verdict ResultCard
	_ = json.Unmarshal([]byte(task.Verdict), &verdict)
	t.Logf("verdict=%+v", verdict)

	acts, _ := st.Acts(20)
	for _, a := range acts {
		if strings.Contains(a.Result, fmt.Sprintf(`"task_id":%d`, id)) || strings.Contains(a.Result, fmt.Sprintf(`"task_id": %d`, id)) {
			t.Logf("act #%d activity=%s ok=%v tokens=%d error=%s", a.ID, a.Activity, a.OK, a.Tokens, truncateRunes(a.Error, 160))
		}
	}

	thoughts, _ := st.Thoughts(30)
	for _, th := range thoughts {
		if th.Kind == "activity_done" || th.Kind == "activity_fail" || th.Kind == "activity_blocked" {
			t.Logf("thought #%d %s: %s", th.ID, th.Kind, truncateRunes(th.Content, 200))
		}
	}
	if task.WishID > 0 {
		if wish, err := st.WishByID(task.WishID); err == nil && wish != nil {
			t.Logf("wish #%d status=%s progress=%s", wish.ID, wish.Status, truncateRunes(wish.Progress, 160))
		}
	}
	t.Logf("state.last_error=%s", truncateRunes(st.Current().LastError, 200))
	return task
}

func assertChain(t *testing.T, st *Store, id int64, task *WorkTask, wishID int64) {
	t.Helper()
	if task.Origin != TaskOriginPsyche {
		t.Fatalf("任务来源应是 psyche，got %s", task.Origin)
	}
	if task.WishID != wishID {
		t.Fatalf("任务应挂到愿望 #%d，got #%d", wishID, task.WishID)
	}
	if task.StepNo <= 0 {
		t.Fatalf("任务没有任何步骤记录：%+v", task)
	}
	if task.TokensUsed <= 0 {
		t.Fatalf("任务没有 token 记账：%+v", task)
	}
	if task.Status != TaskDone && task.Status != TaskFailed && task.Status != TaskInterrupted && task.Status != TaskAbandoned {
		t.Fatalf("任务没有落到终态：%s", task.Status)
	}
	var card ResultCard
	_ = json.Unmarshal([]byte(task.Verdict), &card)
	if task.Status == TaskDone && card.Verdict != "done" {
		t.Fatalf("状态是 done，但结果卡是 %q：验收把已完成的活判成了没完成", card.Verdict)
	}
	if task.Status == TaskFailed && card.FailureCode == "" {
		t.Fatalf("失败任务没有 failure_code：%+v", card)
	}
	if task.Status == TaskDone {
		var artifacts []string
		_ = json.Unmarshal([]byte(task.Artifacts), &artifacts)
		if len(artifacts) == 0 {
			t.Fatalf("done 任务没有产物记录：%+v", task)
		}
	}

	// 审计记录必须存在，且能对应到这条任务。
	acts, _ := st.Acts(50)
	foundAct := false
	for _, a := range acts {
		if strings.Contains(a.Result, fmt.Sprintf(`"task_id":%d`, id)) ||
			strings.Contains(a.Result, fmt.Sprintf(`"task_id": %d`, id)) {
			foundAct = true
			break
		}
	}
	if !foundAct {
		t.Fatalf("任务 #%d 没有写进 psyche_acts", id)
	}

	// 结果必须写回念头：成功是 activity_done，失败是 activity_fail。
	thoughts, _ := st.Thoughts(50)
	foundThought := false
	for _, th := range thoughts {
		if th.Kind == "activity_done" || th.Kind == "activity_fail" {
			foundThought = true
			break
		}
	}
	if !foundThought {
		t.Fatal("任务结果没有写回念头（activity_done/activity_fail 都不存在）")
	}

	// 愿望进度必须被任务结果更新，而不是停留在思考时自报的进度。
	wish, err := st.WishByID(wishID)
	if err != nil || wish == nil {
		t.Fatalf("愿望 #%d 读取失败: %v", wishID, err)
	}
	if strings.TrimSpace(wish.Progress) == "" {
		t.Fatalf("愿望 #%d 没有进度写回", wishID)
	}
	if task.Status == TaskFailed && !strings.HasPrefix(wish.Progress, "卡在：") {
		t.Fatalf("失败任务应把卡点写回愿望，got %q", wish.Progress)
	}
	if task.Status == TaskDone && strings.HasPrefix(wish.Progress, "卡在：") {
		t.Fatalf("成功任务不应把愿望写成卡点，got %q", wish.Progress)
	}
}

// runNextThink 用真实 omni 模型跑一次思考，但不执行动作、不写临时库，只记录它看到的 prompt。
func runNextThink(t *testing.T, w *Watcher, st *Store, provider llm.LLMProvider) string {
	t.Helper()
	rec := &recordingProvider{inner: provider}
	th := NewThinker(rec)
	recentAll, _ := st.Thoughts(30)
	recent := mindThoughts(recentAll, 5)
	pending, _ := st.Stimuli("pending", 5)
	self, _ := st.Self()
	wishes, _ := st.ActiveWishes(5)
	now := time.Now()
	blocked := map[string]time.Duration{}
	for _, kind := range []string{"file", "bilibili", "web_search", "music"} {
		if left, ok := w.blockedByFailures(kind, now); ok {
			blocked[kind] = left
		}
	}
	res, err := th.Think(context.Background(), st.Current(), recent, pending, self, wishes,
		w.thinkCaps(), w.roomSnapshot(), now, w.moodLabel(), blocked)
	if err != nil {
		t.Fatalf("下一轮思考调用失败: %v", err)
	}
	if len(rec.last) < 2 {
		t.Fatalf("没有记录到思考 prompt，messages=%d", len(rec.last))
	}
	user := rec.last[len(rec.last)-1].Content
	t.Logf("下一轮思考 token=%d，prompt 关键片段：\n%s", res.Tokens, truncateRunes(user, 4200))
	return user
}

func assertPromptSeesTask(t *testing.T, prompt string, task *WorkTask) {
	t.Helper()
	goal := firstLine(task.Goal)
	if goal != "" && !strings.Contains(prompt, truncateRunes(goal, 40)) {
		// 任务标题/目标不一定原样进入提示，但有结果写回时至少会有完成/失败念头。
		t.Logf("提示里没有原样出现目标（%q），改为检查结果写回标记", truncateRunes(goal, 40))
	}
	if task.Status == TaskFailed {
		if !strings.Contains(prompt, "上次动手失败") {
			t.Fatalf("失败后的下一轮思考 prompt 没有『上次动手失败』：\n%s", prompt)
		}
	} else if !strings.Contains(prompt, "弄完了") && !strings.Contains(prompt, "弄明白了") &&
		!strings.Contains(prompt, "做完了") && !strings.Contains(prompt, "已写到") {
		t.Fatalf("成功后的下一轮思考 prompt 看不到任务结果：\n%s", prompt)
	}
}

// loadRealLLMConfig 在临时目录里加载真实模型配置，避免 LoadConfig 的模板同步写回真实 local_data。
func loadRealLLMConfig(t *testing.T, repoRoot, appWorkDir string) func() {
	t.Helper()
	origWD, _ := os.Getwd()
	oldLLM := llm.GlobalLLMConfig
	work := t.TempDir()
	copyTree(t, filepath.Join(appWorkDir, "local_data", "lunar_config.json"),
		filepath.Join(work, "local_data", "lunar_config.json"))
	copyTree(t, filepath.Join(repoRoot, "configs", "yara_config_template.json"),
		filepath.Join(work, "YaraFlow", "configs", "yara_config_template.json"))
	if err := os.Chdir(work); err != nil {
		t.Fatal(err)
	}
	if err := llm.LoadConfig(); err != nil {
		_ = os.Chdir(origWD)
		t.Fatalf("加载真实模型配置失败: %v", err)
	}
	return func() {
		_ = os.Chdir(origWD)
		llm.GlobalLLMConfig = oldLLM
	}
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("找不到仓库根目录（go.mod）")
		}
		dir = parent
	}
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() {
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, info.Mode().Perm()); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out := filepath.Join(dst, rel)
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		return os.WriteFile(out, data, info.Mode().Perm())
	})
	if err != nil {
		t.Fatal(err)
	}
}

type recordingProvider struct {
	inner llm.LLMProvider
	last  []llm.ChatMessage
}

func (r *recordingProvider) Chat(messages []llm.ChatMessage) (string, error) {
	r.last = append([]llm.ChatMessage(nil), messages...)
	return r.inner.Chat(messages)
}

func (r *recordingProvider) ChatEx(messages []llm.ChatMessage) (*llm.ChatResponse, error) {
	r.last = append([]llm.ChatMessage(nil), messages...)
	return r.inner.ChatEx(messages)
}

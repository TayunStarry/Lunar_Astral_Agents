package psyche

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/platform"
)

// TestGroupForTargetDoesNotPickRandomRecentGroup 防止心灵自己发起的任务被发到
// 最近随便聊过的群：没有待看来源时必须返回空，只有同一链接的待看条目才能给出群号。
func TestGroupForTargetDoesNotPickRandomRecentGroup(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{
		store:         st,
		recentByGroup: map[string]*groupChat{"g1": {Name: "最近聊过的群", LastAt: time.Now().Unix()}},
	}
	if got := w.groupForTarget(""); got != "" {
		t.Fatalf("没有目标时不应挑最近群，got %q", got)
	}
	if got := w.groupForTarget("https://example.com/a"); got != "" {
		t.Fatalf("目标不在待看里时不应挑最近群，got %q", got)
	}

	url := "https://example.com/a"
	if _, err := st.AddStimulus(Stimulus{Kind: "web_link", RefID: url, URL: url, GroupID: "g2", Context: "群里发的链接"}); err != nil {
		t.Fatal(err)
	}
	if got := w.groupForTarget(url); got != "g2" {
		t.Fatalf("同一链接应回到来源群 g2，got %q", got)
	}
}

// TestTaskSourceGroupOnlyAcceptsExplicitSource 待看链接只能说明“在哪个群看到过”，
// 不是委托人。心灵派单不能据此把任务绑到那个群，否则任务会跑错群发消息。
func TestTaskSourceGroupOnlyAcceptsExplicitSource(t *testing.T) {
	st := newTestStore(t, true)
	url := "https://b23.tv/LufiNEr"
	if _, err := st.AddStimulus(Stimulus{Kind: "web_link", RefID: url, URL: url, GroupID: "g_link", Context: "群里发的视频"}); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{
		store:         st,
		recentByGroup: map[string]*groupChat{"g_chat": {Name: "真实来源群", LastAt: time.Now().Unix()}},
	}
	if got := w.taskSourceGroup(""); got != "" {
		t.Fatalf("没有显式来源时不应绑群，got %q", got)
	}
	if got := w.taskSourceGroup("local:tester"); got != "local:tester" {
		t.Fatalf("本地会话来源应保留，got %q", got)
	}
	if got := w.taskSourceGroup("g_chat"); got != "g_chat" {
		t.Fatalf("真实群来源应保留，got %q", got)
	}
	if got := w.taskSourceGroup("g_link"); got != "" {
		t.Fatalf("只在待看里出现过的群不能当来源，got %q", got)
	}
}

// TestLocalTaskNotifyDoesNotGoToGroup 本地私聊 scope 的结果只走本地回调，不进群发送。
func TestLocalTaskNotifyDoesNotGoToGroup(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	var notified string
	w.SetLocalTaskNotifier(func(text string) { notified = text })
	var sentGroup string
	w.SetSpeaker(func(groupID, text string) error {
		sentGroup = groupID
		return nil
	})

	w.notifyTaskDone(&WorkTask{
		ID:          42,
		SourceGroup: "local:tester",
		Brief:       `{"workspace":""}`,
	}, &LifeTask{Title: "统计文件", Summary: "一共 7 个 .md", Verdict: "done",
		Artifacts: []string{"life/notes/文件统计.md"}}, nil, []string{"life/notes/文件统计.md"}, 0)

	if sentGroup != "" {
		t.Fatalf("本地任务不应发到群，got %q", sentGroup)
	}
	if !strings.Contains(notified, "办公任务做好了") || !strings.Contains(notified, "文件统计.md") {
		t.Fatalf("本地任务应回传结果和产物，got %q", notified)
	}
}

// 这条测试真实调用配置里的办公模型，默认跳过；设置 YARAFLOW_LIVE_E2E=1 才跑。
// 用安全小任务（统计 life/notes 下的 .md 文件数并写一份统计）走完整链路：
// 心灵动作 → 派单 → 办公执行 → 结果卡 → 念头/愿望 → 分享。
//
//	$env:YARAFLOW_LIVE_E2E="1"
//	go test ./internal/psyche -run TestLiveOfficeChainAudit -count=1 -v -timeout 30m
func TestLiveOfficeChainAudit(t *testing.T) {
	if os.Getenv("YARAFLOW_LIVE_E2E") != "1" {
		t.Skip("真实模型办公链路审计：设置 YARAFLOW_LIVE_E2E=1 才运行")
	}

	repoRoot := findRepoRoot(t)
	appWorkDir := filepath.Dir(repoRoot)
	if _, err := os.Stat(filepath.Join(appWorkDir, "local_data", "lunar_config.json")); err != nil {
		t.Skipf("找不到真实模型配置：%v", err)
	}
	restoreLLM := loadRealLLMConfig(t, repoRoot, appWorkDir)
	defer restoreLLM()

	oldBudget := config.AppConfig.Psyche.OfficeTaskBudget
	config.AppConfig.Psyche.OfficeTaskBudget = 30000
	defer func() { config.AppConfig.Psyche.OfficeTaskBudget = oldBudget }()

	officeProvider := llm.NewRandomModelProvider("office")
	if officeProvider == nil || !llm.HasTaskModels("office") {
		t.Skip("配置里没有 office 模型池")
	}

	home := t.TempDir()
	box := NewSandbox(home, 50, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	// 造一个可核对的小目录：7 个 .md + 2 个 .txt，答案是 7。
	mustWrite := func(rel, content string) {
		if _, _, err := box.WriteText(rel, content, false); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 7; i++ {
		mustWrite(fmt.Sprintf("life/notes/笔记-%d.md", i), fmt.Sprintf("# 笔记 %d\n\n这是一条测试笔记。\n", i))
	}
	mustWrite("life/notes/附件说明.txt", "不是 md 文件")
	mustWrite("life/notes/临时.txt", "不是 md 文件")

	st := newTestStore(t, true)
	if err := st.SaveDrives(1.0, 1.0, 1.0, 0.1, 0.5, time.Now().Unix(), false, 0); err != nil {
		t.Fatal(err)
	}
	w := NewWatcher(st, config.PsycheBilibiliConfig{}, officeProvider, nil)
	w.SetWorkRunner(NewWorkRunner(officeProvider, box), box)
	w.filesEnabled = true
	w.dailyTokenBudget = 2_000_000
	w.autoIntervalSec = 1800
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
	// 故意留一个最近活跃的群：修复前 groupForTarget 会把空 target 的任务发到这里。
	w.recordRecent(platform.Message{
		GroupID: "audit_group", SenderID: "tester", SenderName: "测试", Content: "随便聊聊",
	})

	wishID, err := st.AddWish(Wish{
		Title:         "整理自己的笔记目录",
		Detail:        "知道 life/notes 里攒了多少篇 .md，并把统计写下来",
		DoneCondition: "life/notes/文件统计.md 里的数字与目录实际一致",
	})
	if err != nil {
		t.Fatal(err)
	}

	brief := TaskBrief{
		Objective:   "统计 life/notes 目录下有多少个 .md 文件（只看这一层，不递归），把数量和文件名清单写进 life/notes/文件统计.md。",
		Why:         "想知道自己积累了多少篇笔记。",
		Deliverable: "life/notes/文件统计.md",
		Outputs:     []string{"life/notes/文件统计.md"},
		DoneWhen: []string{
			"life/notes/文件统计.md 存在且不是空文件",
			"文件里写的 .md 数量等于 7",
		},
		WishID: wishID,
		Mode:   TaskModeWrite,
	}

	// ---------- 段 1：心灵参数 ----------
	action := ThinkAction{
		Type: "task", Mode: brief.Mode, Query: brief.Objective, Why: brief.Why,
		Deliverable: brief.Deliverable, Inputs: brief.Inputs, DoneWhen: brief.DoneWhen,
	}
	actionRaw, _ := json.MarshalIndent(action, "", "  ")
	t.Logf("【段1 心灵参数】ThinkAction:\n%s", actionRaw)

	id := runTaskViaPsyche(t, w, st, wishID, brief, false)
	task := dumpTaskTrace(t, st, id, "安全小任务（心灵自主派单）")

	parsedBrief := ParseTaskBrief(task.Brief)
	t.Logf("【段2 派单落库】task_id=%d origin=%s source_group=%q wish_id=%d budget=%d status=%s",
		task.ID, task.Origin, task.SourceGroup, task.WishID, task.BudgetTokens, task.Status)
	t.Logf("  工单字段：objective=%q mode=%q workspace=%q project_dir=%q deliverable=%q outputs=%v inputs=%v done_when=%v",
		truncateRunes(parsedBrief.Objective, 80), parsedBrief.Mode, parsedBrief.Workspace,
		parsedBrief.ProjectDir, parsedBrief.Deliverable, parsedBrief.Outputs, parsedBrief.Inputs, parsedBrief.DoneWhen)

	// ---------- 段 3：办公执行 ----------
	var steps []StepRecord
	if raw := strings.TrimSpace(task.Steps); raw != "" {
		_ = json.Unmarshal([]byte(raw), &steps)
	}
	for _, s := range steps {
		t.Logf("【段3 办公执行】step=%d tool=%s ok=%v progress=%v args=%q out=%q",
			s.Index, s.Tool, s.OK, s.Progress, truncateRunes(s.Args, 100), truncateRunes(s.Output, 160))
	}

	// ---------- 段 4：返回 ----------
	card := ParseResultCard(task.Verdict)
	cardRaw, _ := json.MarshalIndent(card, "", "  ")
	t.Logf("【段4 结果卡】status=%s failure_code=%q\n%s", task.Status, task.FailureCode, cardRaw)
	t.Logf("  产物=%v 话术=%q", card.Artifacts, truncateRunes(task.Draft, 120))

	// 验收：产物真的存在、内容数字正确。
	content, err := box.ReadText("life/notes/文件统计.md", 2000)
	if err != nil {
		t.Fatalf("交付物读不到: %v", err)
	}
	if !strings.Contains(content, "7") {
		t.Fatalf("交付物里没有正确数量 7:\n%s", content)
	}
	t.Logf("【段4 验收】文件统计.md 内容：\n%s", content)

	// ---------- 段 5：心灵消化 ----------
	thoughts, _ := st.Thoughts(10)
	for _, th := range thoughts {
		t.Logf("【段5 念头】kind=%s content=%q", th.Kind, truncateRunes(th.Content, 160))
	}
	wish, _ := st.WishByID(wishID)
	if wish != nil {
		t.Logf("【段5 愿望】#%d status=%s progress=%q", wish.ID, wish.Status, wish.Progress)
	}
	room := w.roomSnapshot()
	t.Logf("【段5 下一轮思考可见】房间快照：\n%s", truncateRunes(room, 1200))

	// 真正构造下一轮 Think prompt（用假模型捕获 messages，不花真实 token），
	// 确认产物路径真的进了心灵能看到的上下文。
	rec := &thinkLLM{reply: `{"thoughts":["统计做完了，下一步可以整理清单"],"intent":""}`}
	nextThinker := NewThinker(rec)
	recentAll, _ := st.Thoughts(30)
	recentThoughts := mindThoughts(recentAll, 5)
	pending, _ := st.Stimuli("pending", 5)
	self, _ := st.Self()
	wishes, _ := st.ActiveWishes(5)
	blocked := map[string]time.Duration{}
	for _, kind := range []string{"file", "bilibili", "web_search", "music"} {
		if left, ok := w.blockedByFailures(kind, time.Now()); ok {
			blocked[kind] = left
		}
	}
	if _, err := nextThinker.Think(context.Background(), st.Current(), recentThoughts, pending, self, wishes,
		w.thinkCaps(), room, time.Now(), w.moodLabel(), blocked); err != nil {
		t.Fatalf("构造下一轮思考 prompt 失败: %v", err)
	}
	if len(rec.last) == 0 {
		t.Fatal("没有捕获到下一轮思考 prompt")
	}
	nextPrompt := rec.last[len(rec.last)-1].Content
	t.Logf("【段5 下一轮思考 prompt 片段】\n%s", truncateRunes(nextPrompt, 1600))
	if !strings.Contains(nextPrompt, "文件统计.md") {
		t.Fatalf("下一轮思考 prompt 看不到产物路径：\n%s", nextPrompt)
	}

	// 串群检查：空 target 的心灵任务不应落到最近群，也不应把文件发到那个群。
	if task.SourceGroup != "" {
		t.Fatalf("没有来源链接的心灵任务不应绑定群 scope，got %q", task.SourceGroup)
	}
	if len(spoken) > 0 || len(sentFiles) > 0 {
		t.Fatalf("没有来源群的任务不应分享到群，spoken=%v files=%v", spoken, sentFiles)
	}
	t.Logf("【段5 串群检查】spoken=%v sentFiles=%v（应为空）", spoken, sentFiles)

	// 结果必须进下一轮可见范围：愿望进度或房间快照里应出现交付物路径。
	if !strings.Contains(room, "文件统计.md") && (wish == nil || !strings.Contains(wish.Progress, "文件统计.md")) {
		t.Fatalf("下一轮思考看不到产物路径：wish.progress=%q\nroom=%s", wishProgress(wish), room)
	}

	// 审计记录必须存在。
	acts, _ := st.Acts(20)
	for _, a := range acts {
		if strings.Contains(a.Result, fmt.Sprintf(`"task_id":%d`, id)) ||
			strings.Contains(a.Result, fmt.Sprintf(`"task_id": %d`, id)) {
			t.Logf("【段4 审计】act=%s ok=%v result=%q", a.Activity, a.OK, truncateRunes(a.Result, 240))
		}
	}
}

func wishProgress(w *Wish) string {
	if w == nil {
		return ""
	}
	return w.Progress
}

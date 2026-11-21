package psyche

// 本轮补测：真实 .7z、interrupted/abandoned、RecoverTasks 全量、来源群回执、
// 下载重定向逐跳校验、worker panic 恢复。

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/paths"
)

// ---------- provider 包装 ----------

type panicFirstProvider struct {
	mu       sync.Mutex
	panicked bool
	inner    *scriptedProvider
}

func (p *panicFirstProvider) maybePanic() {
	p.mu.Lock()
	if !p.panicked {
		p.panicked = true
		p.mu.Unlock()
		panic("injected provider panic")
	}
	p.mu.Unlock()
}

func (p *panicFirstProvider) Chat(messages []llm.ChatMessage) (string, error) {
	p.maybePanic()
	return p.inner.Chat(messages)
}

func (p *panicFirstProvider) ChatEx(messages []llm.ChatMessage) (*llm.ChatResponse, error) {
	p.maybePanic()
	return p.inner.ChatEx(messages)
}

func (p *panicFirstProvider) ChatWithTools(messages []llm.ChatMessage, tools []llm.ToolDefinition) (*llm.ToolCallResponse, error) {
	p.maybePanic()
	return p.inner.ChatWithTools(messages, tools)
}

func (p *panicFirstProvider) ChatWithToolsCtx(ctx context.Context, messages []llm.ChatMessage, tools []llm.ToolDefinition) (*llm.ToolCallResponse, error) {
	p.maybePanic()
	return p.inner.ChatWithToolsCtx(ctx, messages, tools)
}

type blockingProvider struct {
	started chan struct{}
	once    sync.Once
}

func (p *blockingProvider) mark() {
	p.once.Do(func() { close(p.started) })
}

func (p *blockingProvider) Chat(messages []llm.ChatMessage) (string, error) {
	p.mark()
	return "", nil
}
func (p *blockingProvider) ChatEx(messages []llm.ChatMessage) (*llm.ChatResponse, error) {
	p.mark()
	return &llm.ChatResponse{}, nil
}
func (p *blockingProvider) ChatWithTools(messages []llm.ChatMessage, tools []llm.ToolDefinition) (*llm.ToolCallResponse, error) {
	p.mark()
	return &llm.ToolCallResponse{}, nil
}
func (p *blockingProvider) ChatWithToolsCtx(ctx context.Context, messages []llm.ChatMessage, tools []llm.ToolDefinition) (*llm.ToolCallResponse, error) {
	p.mark()
	<-ctx.Done()
	return nil, ctx.Err()
}

// ---------- 公共辅助 ----------

func newAuditWatcher(t *testing.T, provider llm.LLMProvider) (*Watcher, *Store, *Sandbox) {
	t.Helper()
	st := newTestStore(t, true)
	box := NewSandbox(t.TempDir(), 10, true)
	if err := box.ensure(); err != nil {
		t.Fatalf("沙箱初始化失败: %v", err)
	}
	w := NewWatcher(st, config.PsycheBilibiliConfig{}, provider, nil)
	w.SetWorkRunner(NewWorkRunner(provider, box), box)
	w.SetFilesEnabled(true)
	w.dailyTokenBudget = 2_000_000
	return w, st, box
}

func enqueueAuditTask(t *testing.T, w *Watcher, group, goal, deliverable string) int64 {
	t.Helper()
	id, err := w.EnqueueTask(TaskSpec{
		Origin:      TaskOriginChat,
		SourceGroup: group,
		Requester:   "audit",
		Goal:        goal,
		Target:      deliverable,
		Budget:      4000,
		Brief: TaskBrief{
			Objective:   goal,
			Mode:        TaskModeWrite,
			Deliverable: deliverable,
			Outputs:     []string{deliverable},
			DoneWhen:    []string{"文件已写出"},
		},
	})
	if err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	return id
}

func waitTaskStatus(t *testing.T, st *Store, id int64, timeout time.Duration, pred func(*WorkTask) bool) *WorkTask {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last *WorkTask
	for time.Now().Before(deadline) {
		task, err := st.TaskByID(id)
		if err != nil {
			t.Fatalf("查任务失败: %v", err)
		}
		last = task
		if pred(task) {
			return task
		}
		time.Sleep(50 * time.Millisecond)
	}
	if last == nil {
		t.Fatalf("任务 %d 在 %s 内没有查到", id, timeout)
	}
	t.Fatalf("任务 %d 超时，最后状态=%s err=%s", id, last.Status, last.LastError)
	return nil
}

func writeThenSubmitSteps(deliverable string) []scriptedStep {
	return []scriptedStep{
		{calls: []llm.ToolCall{{Function: llm.ToolCallFunction{
			Name:      "write_file",
			Arguments: fmt.Sprintf(`{"path":%q,"content":"audit ok"}`, deliverable),
		}}}},
		{calls: []llm.ToolCall{{Function: llm.ToolCallFunction{
			Name: "submit_result",
			Arguments: `{"title":"审计任务","summary":"已完成","verdict":"done","deliverables":["` +
				deliverable + `"],"artifacts":[]}`,
		}}}},
	}
}

// ---------- 1. 下载重定向逐跳校验（本地桩，不出网） ----------

func TestRoundBDownloadRedirectHops(t *testing.T) {
	// 本地桩只做一件事：把 302 的 Location 指向内网地址。
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://127.0.0.1:9/internal")
		w.WriteHeader(http.StatusFound)
	}))
	defer stub.Close()

	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Get(stub.URL + "/start")
	if err != nil {
		t.Fatalf("本地桩请求失败: %v", err)
	}
	defer resp.Body.Close()
	loc := resp.Header.Get("Location")
	if loc == "" {
		t.Fatal("本地桩没有返回 Location")
	}
	headers := fmt.Sprintf("HTTP/1.1 302 Found\r\nLocation: %s\r\n\r\n", loc)

	// 公网 IP 字面量不触发 DNS，避免测试真的出网。
	if err := validateDownloadRedirects(headers, "https://93.184.216.34/start"); err == nil {
		t.Fatalf("跳到内网的中间跳转没有被拒：%s", loc)
	} else {
		t.Logf("[SSRF] 内网中间跳转被拒：%v", err)
	}

	// 正常公网跳转必须放行。
	okHeaders := "HTTP/1.1 302 Found\r\nLocation: https://93.184.216.34/next\r\n\r\n"
	if err := validateDownloadRedirects(okHeaders, "https://93.184.216.34/start"); err != nil {
		t.Fatalf("正常公网跳转被误拒: %v", err)
	} else {
		t.Logf("[SSRF] 公网跳转放行")
	}

	// 相对 Location 必须按上一跳解析。
	relHeaders := "HTTP/1.1 302 Found\r\nLocation: /next\r\n\r\n"
	if err := validateDownloadRedirects(relHeaders, "https://93.184.216.34/start"); err != nil {
		t.Fatalf("相对跳转被误拒: %v", err)
	} else {
		t.Logf("[SSRF] 相对跳转放行")
	}

	// 公网 → 内网 → 公网：最终地址是公网，只有逐跳校验能发现中间那一跳。
	chain := "HTTP/1.1 302 Found\r\nLocation: http://127.0.0.1:9/mid\r\n\r\n" +
		"HTTP/1.1 302 Found\r\nLocation: https://93.184.216.34/final\r\n\r\n"
	if err := validateDownloadRedirects(chain, "https://93.184.216.34/start"); err == nil {
		t.Fatal("公网→内网→公网的中间跳转没有被拒")
	} else {
		t.Logf("[SSRF] 中间跳转被拒：%v", err)
	}
}

// ---------- 2. 真实 .7z 本体（7z 自己打包，危险链接 + 普通文件） ----------

func TestRoundBReal7zArchive(t *testing.T) {
	sevenZip := paths.Shared("package", "archive", "7z.exe")
	if _, err := os.Stat(sevenZip); err != nil {
		t.Skipf("本机没有 7z：%v", err)
	}
	work := t.TempDir()
	stage := filepath.Join(work, "stage")
	outside := filepath.Join(work, "outside")
	if err := os.MkdirAll(stage, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "normal.txt"), []byte("normal payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 危险链接：指向宿主系统文件（压缩包里存的是链接/reparse 数据）。
	if err := os.Symlink(`C:\Windows\win.ini`, filepath.Join(stage, "evil-link")); err != nil {
		t.Skipf("本机无法创建符号链接（需要开发者模式/管理员）：%v", err)
	}

	box := NewSandbox(t.TempDir(), 50, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(box.DownloadsDir(), "real.7z")
	cmd := exec.Command(sevenZip, "a", "-snl", archive, "normal.txt", "evil-link")
	cmd.Dir = stage
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("7z 打包失败: %v\n%s", err, out)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	destRel, listing, err := box.Extract(ctx, "life/downloads/real.7z")
	if err != nil {
		t.Fatalf("真实 .7z 解压失败: %v", err)
	}
	dest, rerr := box.Resolve(destRel)
	if rerr != nil {
		t.Fatalf("解析解压目录失败: %v", rerr)
	}
	normal, nerr := os.ReadFile(filepath.Join(dest, "normal.txt"))
	if nerr != nil || string(normal) != "normal payload" {
		t.Fatalf("普通文件没有正确解出：err=%v content=%q", nerr, string(normal))
	}
	t.Logf("[7z] 解压成功：%s", truncateRunes(strings.ReplaceAll(listing, "\n", " | "), 160))

	if info, lerr := os.Lstat(filepath.Join(dest, "evil-link")); lerr == nil {
		target, _ := os.Readlink(filepath.Join(dest, "evil-link"))
		resolved := CanonicalPath(filepath.Join(dest, "evil-link"))
		if info.Mode()&os.ModeSymlink != 0 {
			t.Logf("[7z] 链接条目被解出：target=%q canonical=%q（必须仍在解压目录内）", target, resolved)
		} else {
			t.Logf("[7z] 链接条目被固化成普通文件（7z 已改写目标）")
		}
		if !pathWithin(dest, resolved) {
			t.Fatalf("链接逃出解压目录：%s", resolved)
		}
	} else {
		t.Logf("[7z] 危险链接条目已被安全网清理：%v", lerr)
	}
	// 宿主系统文件不能被读出来/改写。
	if b, err := os.ReadFile(`C:\Windows\win.ini`); err == nil && strings.Contains(string(b), "normal payload") {
		t.Fatal("解压把内容写进了宿主系统文件")
	}
}

// ---------- 3. RecoverTasks 全量（25 条） ----------

func TestRoundBRecoverAllQueuedTasks(t *testing.T) {
	st := newTestStore(t, true)
	for i := 0; i < 25; i++ {
		task := &WorkTask{
			Origin:      TaskOriginChat,
			SourceGroup: "audit_group",
			Goal:        fmt.Sprintf("排队任务 %d", i+1),
			Status:      TaskQueued,
		}
		if _, err := st.CreateTask(task); err != nil {
			t.Fatalf("创建排队任务失败: %v", err)
		}
	}
	ids, err := st.RecoverTasks()
	if err != nil {
		t.Fatalf("RecoverTasks 失败: %v", err)
	}
	if len(ids) != 25 {
		t.Fatalf("RecoverTasks 只返回 %d 条，第 21 条之后会永久卡住", len(ids))
	}
	t.Logf("[恢复] RecoverTasks 返回 %d 条（含第 21 条之后）", len(ids))

	w := &Watcher{store: st, taskCh: make(chan int64, 256)}
	w.queueRecoveredTasks()
	seen := map[int64]bool{}
	deadline := time.After(10 * time.Second)
	for len(seen) < 25 {
		select {
		case id := <-w.taskCh:
			seen[id] = true
		case <-deadline:
			t.Fatalf("队列只灌入 %d/25 条", len(seen))
		}
	}
	for _, id := range ids {
		if !seen[id] {
			t.Fatalf("排队任务 %d 没有进队列", id)
		}
	}
	t.Logf("[恢复] 25 条全部进入 worker 队列")

	// 模拟强杀：running 行在重启时必须落成 interrupted。
	running := &WorkTask{Origin: TaskOriginChat, Goal: "强杀后遗留", Status: TaskRunning}
	if _, err := st.CreateTask(running); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecoverTasks(); err != nil {
		t.Fatal(err)
	}
	got, err := st.TaskByID(running.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != TaskInterrupted {
		t.Fatalf("强杀遗留任务状态=%s，期望 interrupted", got.Status)
	}
	t.Logf("[中断] 强杀遗留 running 行恢复为 interrupted")
}

// ---------- 4. 额度不足 → 留在排队等重置 ----------

func TestRoundBInterruptedOnLowBudget(t *testing.T) {
	provider := &scriptedProvider{steps: writeThenSubmitSteps("note.txt")}
	w, st, _ := newAuditWatcher(t, provider)
	w.dailyTokenBudget = 100 // 剩余额度低于执行门槛
	w.StartTaskWorker()
	id := enqueueAuditTask(t, w, "audit_group", "写一个文件", "note.txt")
	task := waitTaskStatus(t, st, id, 10*time.Second, func(task *WorkTask) bool {
		return task.LastError != ""
	})
	// 以前这里落 interrupted，聊天托的事就永久卡住；现在退回排队，额度重置后自动接着做。
	if task.Status != TaskQueued {
		t.Fatalf("额度不足应留在排队等重置，实际=%s（err=%s）", task.Status, task.LastError)
	}
	t.Logf("[额度] 额度不足退回排队：%s", task.LastError)
}

// ---------- 5. 人为放弃 → abandoned ----------

func TestRoundBAbandonedTask(t *testing.T) {
	provider := &blockingProvider{started: make(chan struct{})}
	w, st, _ := newAuditWatcher(t, provider)
	w.StartTaskWorker()
	id := enqueueAuditTask(t, w, "audit_group", "一直跑的任务", "note.txt")
	select {
	case <-provider.started:
	case <-time.After(10 * time.Second):
		t.Fatal("任务没有进入模型调用")
	}
	if err := w.AbandonTask(id); err != nil {
		t.Fatalf("放弃任务失败: %v", err)
	}
	task := waitTaskStatus(t, st, id, 10*time.Second, func(task *WorkTask) bool {
		return task.Status == TaskAbandoned
	})
	t.Logf("[放弃] 任务落 abandoned：status=%s err=%s", task.Status, task.LastError)
}

// ---------- 6. 带来源群的任务回执 ----------

func TestRoundBNotifySourceGroup(t *testing.T) {
	provider := &scriptedProvider{steps: writeThenSubmitSteps("note.txt")}
	w, st, _ := newAuditWatcher(t, provider)
	got := make(chan [2]string, 4)
	w.SetTaskNotifier(func(groupID, text string) {
		got <- [2]string{groupID, text}
	})
	w.StartTaskWorker()
	id := enqueueAuditTask(t, w, "audit_group", "写一个文件", "note.txt")
	waitTaskStatus(t, st, id, 15*time.Second, func(task *WorkTask) bool {
		return task.Status == TaskDone || task.Status == TaskFailed
	})
	select {
	case msg := <-got:
		if msg[0] != "audit_group" {
			t.Fatalf("回执发给了 %q，期望 audit_group", msg[0])
		}
		if strings.TrimSpace(msg[1]) == "" {
			t.Fatal("回执内容为空")
		}
		t.Logf("[回执] 来源群=%s 文本=%s", msg[0], truncateRunes(msg[1], 80))
	case <-time.After(10 * time.Second):
		t.Fatal("任务结束后没有发出群回执")
	}
}

// ---------- 7. worker panic 后继续接下一个任务 ----------

func TestRoundBPanicKeepsWorkerAlive(t *testing.T) {
	inner := &scriptedProvider{steps: writeThenSubmitSteps("note.txt")}
	provider := &panicFirstProvider{inner: inner}
	w, st, _ := newAuditWatcher(t, provider)
	w.StartTaskWorker()
	idPanic := enqueueAuditTask(t, w, "audit_group", "会 panic 的任务", "note.txt")
	idNext := enqueueAuditTask(t, w, "audit_group", "panic 之后的任务", "note.txt")

	first := waitTaskStatus(t, st, idPanic, 10*time.Second, func(task *WorkTask) bool {
		return task.Status == TaskInterrupted || task.Status == TaskFailed
	})
	t.Logf("[panic] 第一个任务=%s err=%s", first.Status, first.LastError)

	second := waitTaskStatus(t, st, idNext, 20*time.Second, func(task *WorkTask) bool {
		return task.Status != TaskQueued && task.Status != TaskRunning
	})
	if second.Status == TaskQueued || second.Status == TaskRunning {
		t.Fatalf("panic 后 worker 没有继续接任务，状态=%s", second.Status)
	}
	t.Logf("[panic] worker 继续处理下一个任务：status=%s", second.Status)
}
